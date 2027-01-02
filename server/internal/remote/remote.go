// Package remote speaks with a Git repo on another server, such as GitHub or Gitea, over HTTP.
// It knows only the repo's branch main, and never moves it with force.
//
// As in the server's own side of the protocol (server/git.go), the few messages are written here:
// https://git-scm.com/docs/http-protocol and https://git-scm.com/docs/pack-protocol, in version 0.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"

	"github.com/ainvil/hyperspanner/server/internal/repo"
)

const mainRef = "refs/heads/main"

const (
	lookTimeout = 20 * time.Second
	packTimeout = 5 * time.Minute
	maxRefs     = 64 << 20 // of the list of all references, which has those of pull requests too
	maxReport   = 1 << 20
	maxText     = 300 // of what the other server says
)

// Error says what is wrong with the remote, for the person. It never has the password.
type Error struct {
	Text string
	// Away: the remote could not be reached or has a fault, so the same can work soon.
	Away bool
}

func (e *Error) Error() string { return e.Text }

// Remote is a repo on another server, with the login for it.
type Remote struct {
	Address        string // without a / at its end
	User, Password string
}

// A redirect could take the login to somebody else, so none is followed.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Main returns the commit of the branch main, or zero if there is none. Then others are the other branches.
func (r *Remote) Main(ctx context.Context) (main repo.Hash, others []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	body, err := r.ask(ctx, "GET", "/info/refs?service=git-upload-pack", "application/x-git-upload-pack-advertisement", nil)
	if err != nil {
		return main, nil, err
	}
	defer body.Close()
	in := io.LimitedReader{R: bufio.NewReader(body), N: maxRefs}
	lines, ends := pktline.NewScanner(&in), 0 // the list ends with the second flush
	for ends < 2 && lines.Scan() {
		line, _, _ := strings.Cut(strings.TrimSuffix(string(lines.Bytes()), "\n"), "\x00")
		if line == "" {
			ends++
			continue
		}
		if strings.HasPrefix(line, "# ") {
			continue
		}
		hash, ref, _ := strings.Cut(line, " ")
		if !plumbing.IsHash(hash) {
			return main, nil, &Error{Text: "The remote answers in a way that the server does not understand. A repo with SHA-256 does not work."}
		}
		if ref == mainRef {
			main = plumbing.NewHash(hash)
		} else if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			others = append(others, name)
		}
	}
	if err := r.cut(ctx, lines.Err()); err != nil {
		return main, nil, err
	}
	if ends < 2 {
		return main, nil, errCut
	}
	return main, others, nil
}

// Fetch returns a pack with what the commit needs, without what the commits in haves need if the remote knows them.
func (r *Remote) Fetch(ctx context.Context, commit repo.Hash, haves []repo.Hash) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, packTimeout)
	defer cancel()
	var q bytes.Buffer
	e := pktline.NewEncoder(&q)
	e.EncodeString("want " + commit.String() + " ofs-delta agent=hyperspanner\n") // a write to a buffer does not fail
	e.Flush()
	for _, have := range haves {
		e.EncodeString("have " + have.String() + "\n")
	}
	e.EncodeString("done\n")
	body, err := r.ask(ctx, "POST", "/git-upload-pack", "application/x-git-upload-pack-result", q.Bytes())
	if err != nil {
		return nil, err
	}
	defer body.Close()
	in := bufio.NewReader(body)
	lines := pktline.NewScanner(in)
	for { // which of the haves the remote knows too, and then the pack
		if begin, err := in.Peek(4); err != nil {
			return nil, r.cut(ctx, err)
		} else if string(begin) == "PACK" {
			break
		}
		if !lines.Scan() {
			return nil, r.cut(ctx, orCut(lines.Err()))
		}
	}
	pack, err := io.ReadAll(io.LimitReader(in, repo.MaxBytes+1))
	if err != nil {
		return nil, r.cut(ctx, err)
	}
	if len(pack) > repo.MaxBytes {
		return nil, repo.ErrTooLarge
	}
	return pack, nil
}

// Push moves the branch main from the commit old, which can be zero, to another one. If the branch has moved meanwhile, the remote refuses.
// The caller makes sure that the new commit comes after the old one.
func (r *Remote) Push(ctx context.Context, old, commit repo.Hash, pack []byte) error {
	ctx, cancel := context.WithTimeout(ctx, packTimeout)
	defer cancel()
	var q bytes.Buffer
	e := pktline.NewEncoder(&q)
	e.EncodeString(old.String() + " " + commit.String() + " " + mainRef + "\x00 report-status agent=hyperspanner")
	e.Flush()
	q.Write(pack)
	body, err := r.ask(ctx, "POST", "/git-receive-pack", "application/x-git-receive-pack-result", q.Bytes())
	if err != nil {
		return err
	}
	defer body.Close()
	lines := pktline.NewScanner(io.LimitReader(body, maxReport))
	for lines.Scan() {
		line := strings.TrimSpace(string(lines.Bytes()))
		if line == "ok "+mainRef {
			return nil
		}
		why, refused := strings.CutPrefix(line, "ng "+mainRef)
		if !refused {
			why, refused = strings.CutPrefix(line, "unpack ")
			refused = refused && why != "ok"
		}
		if refused {
			return r.says("The remote does not take the branch main", why)
		}
	}
	return r.cut(ctx, orCut(lines.Err()))
}

// orCut is for lines that have ended too early, also without an error.
func orCut(err error) error {
	if err == nil {
		return io.ErrUnexpectedEOF
	}
	return err
}

// ask sends a request, and returns the body of the answer if that is of this type.
func (r *Remote) ask(ctx context.Context, method, path, kind string, body []byte) (io.ReadCloser, error) {
	q, err := http.NewRequestWithContext(ctx, method, r.Address+path, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Text: "The address of the remote is not valid."}
	}
	q.SetBasicAuth(r.User, r.Password)
	q.Header.Set("User-Agent", "git/hyperspanner") // some servers show others than git a page
	if method == "POST" {
		q.Header.Set("Content-Type", strings.TrimSuffix(kind, "-result")+"-request")
		q.Header.Set("Accept", kind)
	}
	a, err := client.Do(q)
	if err != nil {
		return nil, r.cut(ctx, err)
	}
	if a.StatusCode == http.StatusOK && a.Header.Get("Content-Type") == kind {
		return a.Body, nil
	}
	a.Body.Close()
	switch code := a.StatusCode; {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return nil, &Error{Text: "The remote refuses the login that the server has for it, or the login may not do this there."}
	case code == http.StatusNotFound:
		return nil, &Error{Text: "The remote has no repo at this address, or the login cannot see it."}
	case code >= 300 && code < 400:
		return nil, &Error{Text: "The remote says that the repo has another address now. Set that one."}
	case code >= 500 || code == http.StatusTooManyRequests:
		return nil, &Error{Text: fmt.Sprintf("The remote has a problem. It answers with the status %d.", code), Away: true}
	case code == http.StatusOK:
		return nil, &Error{Text: "There is no Git repo at the address of the remote."}
	default:
		return nil, &Error{Text: fmt.Sprintf("The remote refuses this with the status %d.", code)}
	}
}

var errCut = &Error{Text: "The remote did not send its whole answer.", Away: true}

// cut is for an answer that did not come, or not whole.
func (r *Remote) cut(ctx context.Context, err error) error {
	var line *pktline.ErrorLine
	var failed *url.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &line):
		return r.says("The remote refuses this", line.Text)
	case ctx.Err() != nil:
		return &Error{Text: "The remote did not answer in time.", Away: true}
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return errCut
	case errors.Is(err, pktline.ErrInvalidPktLen):
		return &Error{Text: "The remote answers in a way that the server does not understand."}
	case errors.As(err, &failed):
		err = failed.Err // the rest is the address
	}
	e := r.says("The server cannot reach the remote", err.Error())
	e.Away = true
	return e
}

// says adds a text that comes from elsewhere, in one line and without the login, which the other server could send back.
func (r *Remote) says(what, text string) *Error {
	secrets := []string{r.Password, url.QueryEscape(r.Password), url.PathEscape(r.Password), base64.StdEncoding.EncodeToString([]byte(r.User + ":" + r.Password))}
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "…")
		}
	}
	text = strings.Join(strings.FieldsFunc(text, func(c rune) bool { return unicode.IsSpace(c) || !unicode.IsPrint(c) }), " ")
	if letters := []rune(text); len(letters) > maxText {
		text = string(letters[:maxText]) + "…"
	}
	return &Error{Text: what + ": " + strings.TrimSuffix(text, ".") + "."}
}
