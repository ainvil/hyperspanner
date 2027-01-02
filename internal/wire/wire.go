// Package wire is what the server and the runner share: the WebSockets between them, and which addresses are safe.
package wire

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const pingEvery = 5 * time.Second

const pieceBytes = 32 << 10

// CloseRefused is the close code for a token or a key that does not work any more. The reason is the refusal's code.
const CloseRefused = 4001

// Conn is a WebSocket of the server, on either end.
// It carries either JSON records, one in each message, or a stream, of which a message holds any part.
type Conn struct {
	ws   *websocket.Conn
	net  *netConn
	rest io.Reader // of the message that Read is in
	some bool      // that message had something

	// TakesEnd has Read return io.EOF after the other end's EndWriting. Otherwise, a message without anything in it means nothing.
	TakesEnd bool
	ended    bool // by EndWriting
}

// Accept makes a WebSocket of a request, or answers it with an error.
func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	h := &hijacker{ResponseWriter: w}
	ws, err := websocket.Accept(h, r, nil)
	if err != nil {
		return nil, err
	}
	return &Conn{ws: ws, net: h.conn}, nil
}

// hijacker gives the WebSocket library a netConn in place of the request's connection.
type hijacker struct {
	http.ResponseWriter
	conn *netConn
}

func (h *hijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffered, err := http.NewResponseController(h.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	h.conn = newNetConn(conn)
	return h.conn, bufio.NewReadWriter(buffered.Reader, bufio.NewWriter(h.conn)), nil
}

// Refusal is the server's answer to a request that it does not serve.
type Refusal struct {
	Code string `json:"code"`
	Text string `json:"error"`
}

func (r *Refusal) Error() string { return r.Text }

// Dial opens a WebSocket to the server with the secret in its header.
// The error is a *Refusal if the server refuses.
func Dial(ctx context.Context, address, secret string) (*Conn, error) {
	var conn *netConn
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				c, err := new(net.Dialer).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				conn = newNetConn(c)
				return conn, nil
			},
		},
		CheckRedirect: NoRedirect,
	}
	ws, res, err := websocket.Dial(ctx, address, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}},
	})
	if err != nil {
		if res != nil && res.StatusCode != http.StatusSwitchingProtocols {
			return nil, ReadRefusal(res)
		}
		return nil, err
	}
	return &Conn{ws: ws, net: conn}, nil
}

// NoRedirect keeps a secret from following a redirect to another address.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// ReadRefusal reads an answer that is not the one asked for.
// It comes from the server as a *Refusal, or from something in front of it.
func ReadRefusal(res *http.Response) error {
	var why Refusal
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&why); err != nil || why.Code == "" {
		return fmt.Errorf("the address answers with %s", res.Status)
	}
	// The text goes to a log and a terminal, and a wrong address could send anything.
	why.Text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) && !(r == '\n' && why.Code == BadSource) { // the lines of that one show where the mistake is
			return ' '
		}
		return r
	}, why.Text)
	return &why
}

// WriteRecord does not wait for the other end. ReadRecord takes at most 32 KiB, as every build of the runner does.
func (c *Conn) WriteRecord(record any) error {
	return wsjson.Write(context.Background(), c.ws, record)
}

// WriteLongRecord writes a record of any length, as fast as the other end reads. Only an app takes more than 32 KiB.
// Until then, other records wait, but pings and pongs do not.
func (c *Conn) WriteLongRecord(record any) error {
	rest, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return c.WriteLongJSON(rest)
}

// WriteLongJSON does the same for a record that is JSON already.
func (c *Conn) WriteLongJSON(rest []byte) error {
	w, err := c.ws.Writer(context.Background(), websocket.MessageText)
	if err != nil {
		return err
	}
	for len(rest) > 0 {
		if err := c.net.waitForRoom(); err != nil {
			return err
		}
		n, err := w.Write(rest[:min(len(rest), pieceBytes)])
		if err != nil {
			return err
		}
		rest = rest[n:]
	}
	return w.Close()
}

// JSONWith returns the record, which has to be an object, with one more field whose value is JSON already, or nil for none.
// The value stays as it is: Go's own encoder writes some characters as escapes, and a value could then pass its limit.
func JSONWith(record any, field string, value json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(record)
	if err != nil || value == nil {
		return b, err
	}
	b = b[:len(b)-1]
	if len(b) > 1 {
		b = append(b, ',')
	}
	b = append(fmt.Appendf(b, "%q:", field), value...)
	return append(b, '}'), nil
}

func (c *Conn) ReadRecord(ctx context.Context, record any) error {
	return wsjson.Read(ctx, c.ws, record)
}

// Read reads the stream. Its end is io.EOF only if the other end closed it in the normal way.
func (c *Conn) Read(p []byte) (int, error) {
	for {
		if c.ended {
			return 0, io.EOF
		}
		if c.rest == nil {
			c.ws.SetReadLimit(-1) // nobody holds a whole message
			_, message, err := c.ws.Reader(context.Background())
			if code := websocket.CloseStatus(err); code == websocket.StatusNormalClosure || code == websocket.StatusGoingAway {
				return 0, io.EOF
			}
			if err != nil {
				return 0, err
			}
			c.rest, c.some = message, false
		}
		n, err := c.rest.Read(p)
		c.some = c.some || n > 0
		if err == io.EOF {
			c.rest, err = nil, nil
			c.ended = c.TakesEnd && !c.some
		}
		if n > 0 || err != nil {
			return n, err
		}
	}
}

// Write writes to the stream, as fast as the other end reads.
func (c *Conn) Write(p []byte) (written int, err error) {
	for len(p) > 0 {
		piece := p[:min(len(p), pieceBytes)]
		if err := c.net.waitForRoom(); err != nil {
			return written, err
		}
		if err := c.ws.Write(context.Background(), websocket.MessageBinary, piece); err != nil {
			return written, err
		}
		written += len(piece)
		p = p[len(piece):]
	}
	return written, nil
}

// EndWriting says that nothing more comes, to an end that TakesEnd. That end can read the rest at its own pace, and then ends the connection.
// Closing the connection instead would cut off what it has not read after half a second.
func (c *Conn) EndWriting() error {
	if err := c.net.waitForRoom(); err != nil {
		return err
	}
	return c.ws.Write(context.Background(), websocket.MessageBinary, nil)
}

// KeepPinging sends a ping every five seconds, until ctx or the connection ends.
// The pings also show the other end that this one is there, if it is too busy to read and to answer.
func (c *Conn) KeepPinging(ctx context.Context) error {
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		// A missing answer does not matter here: Read gives up if nothing comes.
		if err := c.Ping(ctx, pingEvery); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

// Ping waits for the answer to a ping. Somebody has to read meanwhile.
func (c *Conn) Ping(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return c.ws.Ping(ctx)
}

// End ends the connection within half a second.
// If why is a websocket.CloseError, the other end gets its code and its reason.
func (c *Conn) End(why error) {
	own, ok := why.(websocket.CloseError)
	if !ok {
		c.ws.CloseNow()
		return
	}
	// The library waits longer for the other end, and without any limit for the rest of a message that it has begun.
	late := time.AfterFunc(closeTimeout, c.net.cut)
	defer late.Stop()
	c.ws.Close(own.Code, own.Reason)
}

// Close is the normal end of a stream.
func (c *Conn) Close() error {
	c.End(websocket.CloseError{Code: websocket.StatusNormalClosure})
	return nil
}

var repoFolder = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidRepoFolder says whether the folder of a plugin or a project in the person's repo can have this name, which is a plugin's ID.
// The name is also a part of addresses, and has to differ from the others on a Mac too.
func ValidRepoFolder(name string) bool { return repoFolder.MatchString(name) }

// ValidName refuses what could make a name look like another one, such as marks that turn the direction of text.
func ValidName(name string) bool {
	return validText(name, 100)
}

// ValidFolder is the same for the path of a folder, which the app shows in its questions.
func ValidFolder(folder string) bool {
	return validText(folder, 1000)
}

// ValidAudience is the same for the receiver of a token, which the server writes to its log.
func ValidAudience(audience string) bool {
	return validText(audience, 1000)
}

func validText(text string, most int) bool {
	return text != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= most &&
		!strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) })
}

var plainHost = regexp.MustCompile(`^[A-Za-z0-9._:\[\]-]+$`)

// ParseAddress takes only an address to which a secret can go: https://, or http:// on this computer.
func ParseAddress(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, errors.New("it has to be an https:// address, or an http:// one of this computer")
	}
	// The address stands in commands for a shell, and a URL could have characters there that a shell acts on.
	if !plainHost.MatchString(u.Host) {
		return nil, errors.New("its host can only have letters, digits, dots, - and _")
	}
	return u, nil
}

func isLoopback(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.IsLoopback()
}

// MaxErrorBytes is for the text that says why a plugin's folder gives no new version.
const MaxErrorBytes = 8 << 10

// ErrorText returns such a text for an error.
func ErrorText(err error) string {
	text := strings.ReplaceAll(err.Error(), "\x00", "")
	return strings.ToValidUTF8(text[:min(len(text), MaxErrorBytes)], "")
}

// UploadTimeout is for a plugin's source or a list of sessions on its way from the runner to the server.
const UploadTimeout = 5 * time.Minute

// BadSource is the code of the refusal of a plugin's source that the server cannot build. Its text says why.
const BadSource = "bad_source"

// MaxListBytes is for the list of a machine's sessions. An archived session has about half a KiB.
const MaxListBytes = 8 << 20

// LinkedPlugin is a plugin whose folder is linked on a machine, as the server tells the machine's runner.
type LinkedPlugin struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	Source string `json:"source"` // the hash of the source that the server has, or empty
	Error  string `json:"error"`  // what the runner said last about files that give no new version, or empty
}

// MachineProjects are the projects on a machine, as the server tells the machine's runner.
type MachineProjects struct {
	Main     string           `json:"main"`     // the commit of the branch main that the projects are of, or empty if there is none yet
	Shared   string           `json:"shared"`   // changes with the folders of the repo that projects can share
	Personal ScriptFolder     `json:"personal"` // the folder with the scripts for every machine
	Projects []MachineProject `json:"projects"`
}

// ScriptFolder says when the scripts of a folder in the person's repo run.
type ScriptFolder struct {
	Folder string `json:"folder"` // its hash in Git, or empty if there is no such folder
	Every  int    `json:"every"`  // the days between two automatic updates, or 0 if nothing runs by itself
	Asked  string `json:"asked"`  // another one each time the person asks for an update, or empty before that
}

// MachineProject is what the runner needs to know of a project.
type MachineProject struct {
	Name    string   `json:"name"`
	Repos   []string `json:"repos"`
	Timeout int      `json:"timeout"` // in minutes, for each script, or 0 if project.json has none
	ScriptFolder
	Leaving *Leaving `json:"leaving,omitempty"` // nil unless the project is to leave the machine
}

// Leaving is how far a project is on its way off a machine.
type Leaving struct {
	ID   string `json:"id"` // a new one for each request of the person's
	Step string `json:"step"`
	Skip bool   `json:"skip,omitempty"` // the person wants the project gone without its teardown
}

// The steps of a Leaving. In the last two, the server waits for the person.
const (
	LeavingLooks    = "looking"  // the runner looks for what would be lost
	LeavingTeardown = "teardown" // it ends the project's sessions, runs the script, and looks again
	LeavingDeletes  = "deleting" // it deletes the project's folder
	LeavingAsks     = "asking"   // something would be lost
	LeavingFailed   = "failed"   // the script or the deletion
)

// Active says whether the runner has something to do for it.
func (l *Leaving) Active() bool {
	return l != nil && l.Step != LeavingAsks && l.Step != LeavingFailed
}

// Left is what the runner says at the end of an active step.
type Left struct {
	ID    string          `json:"id"`
	Step  string          `json:"step"`
	Loss  json.RawMessage `json:"loss,omitempty"`  // what would be lost, after the first two steps
	Error string          `json:"error,omitempty"` // why the step has failed
}

// Setups say how far a runner is with setting up its machine and the projects on it.
type Setups struct {
	Machine  Setup            `json:"machine"`  // the person's repo, and the scripts that run on every machine
	Projects map[string]Setup `json:"projects"` // by the project's name
}

// Setup is a part of that.
type Setup struct {
	State string `json:"state"`
	Step  string `json:"step,omitempty"`  // the one that runs or has failed
	Error string `json:"error,omitempty"` // why it has failed, with the end of its output

	Ran        *time.Time `json:"ran,omitempty"`        // the end of the last setup or update that worked
	WaitsSince *time.Time `json:"waitsSince,omitempty"` // since when an automatic run waits for the agents on the machine

	// For the server, which compares them with main. They are the hashes with which the last setup has worked.
	Folder string `json:"folder,omitempty"`
	Shared string `json:"shared,omitempty"`
	Left   *Left  `json:"left,omitempty"`
	// Asked is the last request for an update that is done, or empty. An older runner does not say it.
	Asked *string `json:"asked,omitempty"`
}

// The states of a Setup.
const (
	SetupWaits  = "waiting" // for a step before it
	SetupRuns   = "running"
	SetupFailed = "failed"
	SetupDone   = "done"
)

// The steps of a Setup. The first one is of the machine only, and StepClone and StepTeardown are of a project only.
const (
	StepFetch    = "fetch"    // of the person's repo
	StepClone    = "clone"    // of the project's repos
	StepSetup    = "setup"    // these three are scripts
	StepUpdate   = "update"   // in place of the two before it
	StepTeardown = "teardown" // before the project leaves
)

// Part is the server part of a plugin, as the server tells the plugin host, or the machine part, as it tells the runners.
type Part struct {
	ID   string `json:"id"`   // the plugin's
	Hash string `json:"hash"` // of the build
}

// Program is how the program of a plugin's part is.
type Program struct {
	Plugin string `json:"plugin"`
	Hash   string `json:"hash"` // of the build that it runs
	State  string `json:"state"`
	Error  string `json:"error"` // why it has failed, for the author
}

// The states of a Program.
const (
	ProgramStarts = "starting"
	ProgramRuns   = "running"
	ProgramFailed = "failed" // it starts again after a pause
)

// MaxProgramError is for the error of a Program. In JSON, a byte of it can take six, and a record has at most 32 KiB.
const MaxProgramError = 4 << 10

// MaxLogBytes is how much of a program's log the plugin host or the runner keeps.
const MaxLogBytes = 64 << 10

// CallTimeout is how long a function of a plugin's part has to answer a call.
const CallTimeout = time.Minute

// MaxCallBytes is for the arguments of a call, for its answer, and for a plugin's store.
const MaxCallBytes = 1 << 20

// Call is a call of a function of a plugin's part.
type Call struct {
	Function string
	Args     json.RawMessage // an array
	By       *Caller         `json:",omitempty"` // for a tool: the agent that calls it. Otherwise, the call comes from another part of the plugin
}

// Caller is the session of an agent.
type Caller struct {
	Machine string `json:"machine"`
	Session string `json:"session"`
}

// Tool is a tool of a plugin that an agent can use.
type Tool struct {
	Plugin      string          `json:"plugin"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Arguments   json.RawMessage `json:"arguments"` // a JSON schema for an object
}
