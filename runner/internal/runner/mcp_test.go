package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// agent is an MCP client that runs the tools of a session, as pi does.
type agent struct {
	s       *service
	session *mcp.ClientSession
	// progress gets the text of each progress notification, if it is set.
	progress func(string)
}

func (s *service) agent(session, stateDir string) *agent {
	s.t.Helper()
	cmd := exec.Command(program, "mcp", "--session", session, "--state-dir", stateDir)
	cmd.Stderr = os.Stderr
	a := &agent{s: s}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) { a.progress(r.Params.Message) },
	})
	cs, err := client.Connect(s.t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { cs.Close() })
	a.session = cs
	return a
}

type args = map[string]any

// call returns the text of a tool's answer, and whether it is an error.
func (a *agent) call(tool string, in args) (string, bool) {
	a.s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	params := &mcp.CallToolParams{Name: tool, Arguments: in}
	if a.progress != nil {
		params.SetProgressToken("token")
	}
	res, err := a.session.CallTool(ctx, params)
	if err != nil {
		a.s.t.Fatalf("%s: %v", tool, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func (a *agent) must(tool string, in args) string {
	a.s.t.Helper()
	text, failed := a.call(tool, in)
	if failed {
		a.s.t.Fatalf("%s %v: %s", tool, in, text)
	}
	return text
}

func (a *agent) refused(want, tool string, in args) {
	a.s.t.Helper()
	if text, failed := a.call(tool, in); !failed || !strings.Contains(text, want) {
		a.s.t.Errorf("%s %v: %q (an error: %v), want the error %q", tool, in, text, failed, want)
	}
}

func (a *agent) start(in args) (id string) {
	a.s.t.Helper()
	text := a.must("start_session", in)
	var answer struct{ Session, Note string }
	if err := json.Unmarshal([]byte(text), &answer); err != nil || answer.Session == "" || answer.Note == "" {
		a.s.t.Fatalf("start_session answered %q", text)
	}
	return answer.Session
}

// messages returns the messages that pi of a session got and that hold a text.
func (s *service) messages(session, text string) (n int) {
	for _, m := range s.userTexts(session) {
		n += strings.Count(m, text)
	}
	return n
}

func TestTools(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("me", "person")
	me := s.agent("me", s.StateDir)

	list, err := me.session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names, readOnly []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
			readOnly = append(readOnly, tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"archive_session", "close_session", "create_machine", "create_worktree", "delete_machine", "get_machine", "link_plugin", "list_machines", "list_plugins", "list_projects", "list_sessions", "place_project", "read_project_output", "read_session", "send_message", "start_machine", "start_session", "stop_machine", "stop_run", "update_project"}; !slices.Equal(names, want) {
		t.Errorf("the tools are %q", names)
	}
	slices.Sort(readOnly)
	if want := []string{"get_machine", "list_machines", "list_plugins", "list_projects", "list_sessions", "read_project_output", "read_session"}; !slices.Equal(readOnly, want) {
		t.Errorf("the tools that only read are %q", readOnly)
	}

	if text := me.must("list_machines", nil); strings.Count(text, "\n") != 0 || !strings.Contains(text, `"you":true`) {
		t.Errorf("list_machines answered %q", text)
	}

	folder := s.folder("project")
	id := me.start(args{"folder": folder, "message": "work", "title": "Fix the parser", "model": "local/tiny"})
	s.reported("me", id, "has finished")
	var listed struct {
		Session, Title, Folder, State, StartedBy string
		You                                      bool
	}
	lines := strings.Split(me.must("list_sessions", nil), "\n")
	if err := json.Unmarshal([]byte(lines[0]), &listed); err != nil || len(lines) != 3 {
		t.Fatalf("list_sessions answered %q: %v", lines, err)
	}
	if listed.Session != id || listed.Title != "Fix the parser" || listed.Folder != folder || listed.State != "idle" || listed.StartedBy != "me" || listed.You {
		t.Errorf("the new session is listed as %+v", listed)
	}
	if !strings.Contains(lines[2], `"you":true`) || !strings.Contains(lines[2], `"startedBy":"the person"`) {
		t.Errorf("the agent's own session is listed as %s", lines[2])
	}
	text := me.must("read_session", args{"session": id})
	if !strings.Contains(text, "State: idle.") || !strings.Contains(text, "Session me (") || !strings.Contains(text, "Tool call (done): $ true") || !strings.HasSuffix(text, "The agent:\nWorked.") {
		t.Errorf("read_session answered %q", text)
	}

	// The agent works: one message comes at its next step, and one after the run.
	me.must("send_message", args{"session": id, "message": "long", "report": false})
	s.eventually("the session works", func() bool { return s.phase(id) == "working" })
	if text := me.must("send_message", args{"session": id, "message": "later", "after_run": true}); !strings.Contains(text, "after its run") {
		t.Errorf("send_message answered %q", text)
	}
	if n := s.messages(id, "later"); n != 0 {
		t.Error("the message for after the run came before its end")
	}
	me.must("stop_run", args{"session": id})
	s.eventually("the run has stopped", func() bool { return s.phase(id) == "idle" })

	me.must("send_message", args{"session": "person", "message": "ask"})
	s.eventually("the question is open", func() bool { h, _ := s.readHost("person"); return h.Asks })
	if text := me.must("read_session", args{"session": "person"}); !strings.Contains(text, "It asks the person: Delete it?") {
		t.Errorf("read_session of a session with a question answered %q", text)
	}

	me.refused("the person started this session", "stop_run", args{"session": "person"})
	me.refused("the person started this session", "close_session", args{"session": "person"})
	for _, tool := range []string{"stop_run", "close_session"} {
		me.refused("your own session", tool, args{"session": "me"})
		me.refused("not in the list", tool, args{"session": "none"})
	}
	me.refused("your own session", "send_message", args{"session": "me", "message": "x"})
	me.refused("not in the list", "read_session", args{"session": "none"})

	me.must("close_session", args{"session": id})
	if e := a.listNow()[id]; e.ID != id || e.Open {
		t.Errorf("after close_session: %+v", e)
	}
	me.refused("this session is closed", "read_session", args{"session": id})
	me.refused("this session is closed", "send_message", args{"session": id, "message": "x"})
	me.refused("this session is closed", "stop_run", args{"session": id})

	// A start that fails leaves no session, so that it does not count for the limit.
	before := len(a.list())
	me.refused("local/tiny", "start_session", args{"folder": folder, "message": "work", "model": "local/none"})
	me.refused("does not exist", "start_session", args{"folder": filepath.Join(s.home, "none"), "message": "work"})
	me.refused("/compact", "start_session", args{"folder": folder, "message": "/compact"})
	s.eventually("no session is left of the failed starts", func() bool { return len(a.list()) == before })
}

func TestToolsWithoutRunner(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("me", "b")
	me := s.agent("me", s.StateDir)
	s.stop()
	for tool, in := range map[string]args{
		"list_machines": nil, "list_sessions": nil, "read_session": {"session": "b"},
		"start_session": {"folder": s.folder("project"), "message": "hi"}, "send_message": {"session": "b", "message": "hi"},
		"stop_run": {"session": "b"}, "close_session": {"session": "b"},
		"create_machine": {"name": "box"}, "delete_machine": {"machine": "m"},
	} {
		me.refused("could not reach the runner", tool, in)
	}
	// The next runner has many closed sessions, which do not push out the open ones.
	for i := range 300 {
		b, _ := json.Marshal(session{ID: fmt.Sprintf("closed%d", i), Folder: s.home, Created: time.Now().Add(time.Duration(i) * time.Second)})
		write(t, s.sessionPath(fmt.Sprintf("closed%d", i)), string(b))
	}
	s.start()
	text := me.must("list_sessions", nil)
	if len(text) > 20*1024 || !strings.HasPrefix(text, `{"session":"b"`) || !strings.Contains(text, `"closed299"`) || !strings.HasSuffix(text, "older closed sessions are left out.") {
		t.Errorf("list_sessions with many sessions answered %d bytes: %s", len(text), text)
	}
	me.must("send_message", args{"session": "b", "message": "hi"})
	s.eventually("b has the message", func() bool { return s.messages("b", "\nhi\n") == 1 })
}

// cutter passes records between the tools and the runner, and can cut a connection before the answer to an operation.
type cutter struct {
	stateDir string
	op       atomic.Value // the operation, or empty
	answered bool         // whether the runner has answered before the cut
}

func (s *service) cutter(answered bool) *cutter {
	s.t.Helper()
	dir, err := os.MkdirTemp("", "hs-")
	if err != nil {
		s.t.Fatal(err)
	}
	c := &cutter{stateDir: dir, answered: answered}
	c.op.Store("")
	if err := os.Mkdir(filepath.Join(dir, "sockets"), 0o700); err != nil {
		s.t.Fatal(err)
	}
	l, err := net.Listen("unix", socketPath(dir))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { l.Close(); os.RemoveAll(dir) })
	go func() {
		for {
			tools, err := l.Accept()
			if err != nil {
				return
			}
			runner, err := net.Dial("unix", socketPath(s.StateDir))
			if err != nil {
				tools.Close()
				continue
			}
			go c.pass(tools, runner)
		}
	}()
	return c
}

func (c *cutter) pass(tools, runner net.Conn) {
	var cut atomic.Bool
	go func() {
		defer tools.Close()
		defer runner.Close()
		for in := bufio.NewReader(runner); ; {
			line, err := in.ReadBytes('\n')
			if err != nil || cut.Load() && strings.Contains(string(line), `"t":"res"`) {
				return
			}
			tools.Write(line)
		}
	}()
	for in := bufio.NewReader(tools); ; {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return
		}
		if op := c.op.Load().(string); op != "" && strings.Contains(string(line), `"op":"`+op+`"`) {
			c.op.Store("")
			cut.Store(true)
			if !c.answered {
				defer tools.Close() // while the runner still works on it
				runner.Write(line)
				return
			}
		}
		runner.Write(line)
	}
}

// Whatever the connection's end cuts off, the same call again completes it, and nothing happens twice.
func TestRepeatedCalls(t *testing.T) {
	for _, answered := range []bool{true, false} {
		t.Run(fmt.Sprintf("the runner has answered: %v", answered), func(t *testing.T) { repeatCalls(t, answered) })
	}
}

func repeatCalls(t *testing.T, answered bool) {
	s := newReportService(t)
	a := s.connect()
	a.start("me", "b")
	folder := s.folder("project")
	c := s.cutter(answered)
	me := s.agent("me", c.stateDir)
	for _, op := range []string{"start", "attach", "set_model", "set_name", "send_message"} {
		message := "do " + op
		before := len(a.listNow())
		in := args{"folder": folder, "message": message, "title": "T", "model": "local/tiny"}
		c.op.Store(op)
		me.refused("nothing is done twice", "start_session", in)
		id := me.start(in)
		s.reported("me", id, "has finished")
		if n := len(a.listNow()) - before; n != 1 {
			t.Errorf("a start that was cut off at %s made %d sessions", op, n)
		}
		if n := s.messages(id, message); n != 1 {
			t.Errorf("a start that was cut off at %s sent its message %d times", op, n)
		}
		// The same call is a new one once the last has its answer.
		if op == "start" {
			other := me.start(in)
			if other == id {
				t.Error("a second start with the same arguments made no session")
			}
			me.must("close_session", args{"session": other})
		}
		me.must("close_session", args{"session": id})
	}
	message := "tell"
	in := args{"session": "b", "message": message}
	c.op.Store("send_message")
	me.refused("nothing is done twice", "send_message", in)
	if text := me.must("send_message", in); !strings.Contains(text, "not done twice") {
		t.Errorf("the repeat answered %q", text)
	}
	s.settled()
	if n := s.messages("b", message); n != 1 {
		t.Errorf("a message that was cut off came %d times", n)
	}
	me.must("send_message", in)
	s.settled()
	if n := s.messages("b", message); n != 2 {
		t.Errorf("a second message with the same text made %d", n)
	}
}

func TestReadLongSession(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("me")
	me := s.agent("me", s.StateDir)
	folder := s.folder("project")
	// More items than a snapshot holds, and one that is longer than an answer.
	var texts []string
	for i := range 700 {
		text := fmt.Sprintf("text %d.", i)
		if i == 650 {
			text = strings.Repeat("größer ", 8000)
		}
		texts = append(texts, strings.TrimSpace(text))
	}
	file := s.savedSession("long", folder, texts...)
	if _, err := a.request(args{"op": "start", "session": "long", "folder": folder, "file": file}); err != "" {
		t.Fatal(err)
	}
	earlier := regexp.MustCompile("with `before` \"([^\"]+)\"")
	all := ""
	goesOn := true // the text so far begins in the middle of a message
	in := args{"session": "long"}
	for pages := 0; ; pages++ {
		if pages > 50 {
			t.Fatal("read_session does not come to the start")
		}
		text := me.must("read_session", in)
		if len(text) > 20*1024 || !utf8.ValidString(text) {
			t.Fatalf("an answer has %d bytes", len(text))
		}
		header, body, _ := strings.Cut(text, "\n\n")
		if !goesOn {
			all = "\n\n" + all
		}
		body, goesOn = strings.CutPrefix(body, "…")
		all = body + all
		m := earlier.FindStringSubmatch(header)
		if m == nil {
			break
		}
		in = args{"session": "long", "before": m[1]}
	}
	at := 0
	for i, text := range texts {
		n := strings.Index(all[at:], text)
		if n < 0 {
			t.Fatalf("text %d is missing or not in its place", i)
		}
		at += n + len(text)
	}

	// Short messages take many items, and the question is still in the answer.
	texts = slices.Repeat([]string{"short"}, 300)
	file = s.savedSession("asks", folder, texts...)
	if _, err := a.request(args{"op": "start", "session": "asks", "folder": folder, "file": file}); err != "" {
		t.Fatal(err)
	}
	me.must("send_message", args{"session": "asks", "message": "ask"})
	s.eventually("the question is open", func() bool { h, _ := s.readHost("asks"); return h.Asks })
	if text := me.must("read_session", args{"session": "asks"}); !strings.Contains(text, "It asks the person: Delete it?") || strings.Count(text, "short") != 300 {
		t.Errorf("read_session answered %q", text)
	}

	me.refused("as the last answer", "read_session", args{"session": "long", "before": "7"})
	me.refused("does not have this place", "read_session", args{"session": "long", "before": "1-0-x"})
}

// The pages of any timeline put together are its whole text.
func TestTranscript(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		var items []item
		var blocks []string
		for i := range random.IntN(12) {
			kind := []string{"user", "assistant", "tool", "notice", "thinking"}[random.IntN(5)]
			it := item{ID: fmt.Sprintf("i%d", i), Kind: kind, Status: "done"}
			var b strings.Builder
			for range random.IntN(200) {
				b.WriteString([]string{"a", "ß", "語", "🙂", "\n"}[random.IntN(5)])
			}
			it.Text, it.Title = b.String(), b.String()
			items = append(items, it)
			if b := it.block(); b != "" {
				blocks = append(blocks, b)
			}
		}
		limit := 10 + random.IntN(600)
		loaded := random.IntN(len(items) + 1) // the caller loads more items if these do not reach back far enough
		got, goesOn := "", true
		var before *place
		for {
			text, earlier, ok := transcript(items[loaded:], before, limit)
			if !ok && loaded > 0 {
				loaded = random.IntN(loaded)
				continue
			}
			if len(text) > limit || !utf8.ValidString(text) {
				t.Fatalf("a page has %d bytes, and the limit is %d: %q", len(text), limit, text)
			}
			if !goesOn {
				got = "\n\n" + got
			}
			text, goesOn = strings.CutPrefix(text, "…")
			got = text + got
			if earlier == nil {
				break
			}
			if before != nil && *earlier == *before {
				t.Fatal("a page ends where it began")
			}
			before = earlier
		}
		if want := strings.Join(blocks, "\n\n"); got != want {
			t.Fatalf("limit %d: the pages are\n%q, want\n%q", limit, got, want)
		}
	}
}

func TestCreateWorktreeTool(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	s.connect().must("start", "me", repo)
	me := s.agent("me", s.StateDir)

	s.script(s.home, `echo "no compiler" >&2; exit 3`)
	in := args{"repo": repo, "branch": "b1"}
	me.refused("no compiler", "create_worktree", in)
	me.refused("not a git repository", "create_worktree", args{"repo": s.home, "branch": "b1"})

	// It says that it still works, so that the client does not give up.
	s.script(s.home, "sleep 7; echo installed")
	texts := make(chan string, 10)
	me.progress = func(text string) { texts <- text }
	var answer struct{ Path, Note, Setup string }
	if err := json.Unmarshal([]byte(me.must("create_worktree", in)), &answer); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(s.home, "projects/.sessions/me/worktrees/x"); answer.Path != want || !strings.Contains(answer.Note, repo) || answer.Setup != "installed" {
		t.Errorf("the answer is %+v, and the worktree is %s", answer, want)
	}
	select {
	case text := <-texts:
		if !strings.Contains(text, "still work") {
			t.Errorf("the progress is %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Error("the client got no progress")
	}
}

// realPi starts a runner whose hosts run the real pi with the scripted model of the host's tests.
func realPi(t *testing.T) *service {
	t.Helper()
	pi := os.Getenv("PI_BIN")
	if pi == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("PI_BIN does not name the real pi")
		}
		t.Skip("PI_BIN does not name the real pi")
	}
	s := newService(t)
	s.stop()
	model, err := filepath.Abs("../../../host/tests/real-pi/scripted-model.ts")
	if err != nil {
		t.Fatal(err)
	}
	s.Pi = filepath.Join(s.home, "pi.sh")
	write(t, s.Pi, fmt.Sprintf("#!/bin/sh\nexport PI_OFFLINE=1\nexec '%s' \"$@\" -e '%s' --provider fake --model scripted --thinking off\n", pi, model))
	if err := os.Chmod(s.Pi, 0o700); err != nil {
		t.Fatal(err)
	}
	s.start()
	return s
}

// The agent gets a worktree, and goes on in it.
// The host's tests check the rest of what its extension does (host/tests/worktrees.test.ts).
func TestWorktreeWithRealPi(t *testing.T) {
	s := realPi(t)
	repo := s.repo("projects/x")
	s.script(s.home, `echo "LIB=$HYPERSPANNER_SESSION_DIR/library" >"$HYPERSPANNER_ENV_FILE"`)
	a := s.connect()
	a.must("start", "me", repo)
	a.attach("me")
	out := filepath.Join(s.home, "out")
	const show = `echo "$PWD $LIB" >"$HOME/out"`
	step := func(tool string, in args) string {
		b, _ := json.Marshal(in)
		return tool + " " + string(b)
	}
	shows := func(what, want string) {
		t.Helper()
		s.eventually(what, func() bool {
			b, _ := os.ReadFile(out)
			return string(b) == want+"\n" && s.phase("me") == "idle"
		})
	}
	a.prompt("me", step("bash", args{"command": show}))
	shows("the command runs in the main checkout", repo+" ")

	tree := filepath.Join(s.home, "projects/.sessions/me/worktrees/x")
	library := read(t, filepath.Join(s.home, ".hyperspanner/setup"))
	s.script(s.home, `echo "no compiler" >&2; exit 3`)
	a.prompt("me", step("mcp__hyperspanner__create_worktree", args{"repo": repo, "branch": "b1"}))
	s.eventually("the agent has the output of the script", func() bool {
		h, _ := s.readHost("me")
		for line := range strings.Lines(read(t, *h.SessionFile)) {
			if strings.Contains(line, `"toolResult"`) && strings.Contains(line, "no compiler") {
				return s.phase("me") == "idle"
			}
		}
		return false
	})
	write(t, filepath.Join(s.home, ".hyperspanner/setup"), library)
	a.prompt("me", strings.Join([]string{
		step("write", args{"path": "file", "content": "refused"}),
		step("mcp__hyperspanner__create_worktree", args{"repo": repo, "branch": "b1"}),
		step("write", args{"path": filepath.Join(tree, "file"), "content": "changed"}),
		step("bash", args{"command": show}),
	}, "\nthen {}\n"))
	want := tree + " " + filepath.Join(s.home, "projects/.sessions/me/library")
	shows("the command runs in the worktree, with the variable", want)
	if read(t, filepath.Join(repo, "file")) != "first" || read(t, filepath.Join(tree, "file")) != "changed" {
		t.Error("the agent changed the main checkout, or not its worktree")
	}

	os.Remove(out)
	a.must("close", "me")
	a.must("open", "me")
	a.attach("me")
	a.prompt("me", step("bash", args{"command": show}))
	shows("a new host keeps both", want)

	// The app turns the guard off.
	a.must("close", "me")
	if _, err := a.request(args{"op": "set_guard", "session": "me", "on": false}); err != "" {
		t.Fatal(err)
	}
	a.must("open", "me")
	a.attach("me")
	a.prompt("me", step("write", args{"path": "file", "content": "allowed"}))
	s.eventually("the agent changes the main checkout", func() bool { return read(t, filepath.Join(repo, "file")) == "allowed" })
}

// The real pi gets the tools from the host's extension, and the scripted model of the host's tests calls them.
func TestToolsWithRealPi(t *testing.T) {
	s := realPi(t)
	a := s.connect()
	a.start("me")
	a.attach("me")
	use := func(tool string, in args) {
		b, _ := json.Marshal(in)
		a.prompt("me", fmt.Sprintf("mcp__hyperspanner__%s %s", tool, b))
	}
	use("start_session", args{"folder": s.folder("project"), "message": "What is the answer?", "title": "The question", "model": "fake/plain"})
	var id string
	s.eventually("the agent has started a session", func() bool {
		for _, e := range a.list() {
			if e.StartedBy != nil && *e.StartedBy == (ref{Session: "me"}) && e.Title != nil && *e.Title == "The question" {
				id = e.ID
			}
		}
		return id != ""
	})
	s.reported("me", id, "has finished")
	s.eventually("the agent has answered the report", func() bool { return s.phase("me") == "idle" })
	use("read_session", args{"session": id})
	s.eventually("the agent has read the result", func() bool {
		h, _ := s.readHost("me")
		b, _ := os.ReadFile(*h.SessionFile)
		for line := range strings.Lines(string(b)) {
			// The scripted model answers with the messages that it got.
			if strings.Contains(line, `"toolResult"`) && strings.Contains(line, "State: idle.") && strings.Contains(line, "The agent:") && strings.Contains(line, "Sent by another agent session") {
				return true
			}
		}
		return false
	})
}
