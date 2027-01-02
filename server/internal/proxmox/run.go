// Package proxmox creates and controls machines on Proxmox VE.
package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// version is the one of the requests and answers, which server/docs/backend.md describes.
const version = 1

type request struct {
	Version int
	Action  string
	ID      string // of the machine on the server
	Size    size
	Server  string // the address that the machine joins
	Token   string // with which it joins
}

type size struct{ CPUs, MemoryMiB, DiskGiB int }

type answer struct {
	Version  int       `json:"version"`
	Error    string    `json:"error,omitempty"`
	Machines []machine `json:"machines,omitzero"`
}

var (
	// The ID becomes a part of the machine's host name.
	validID    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$`)
	validToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// poll is the time between two looks at something that takes time.
var poll = time.Second

// agentLimit is how long the guest agent of a machine that has just started may take.
var agentLimit = 10 * time.Minute

// lockLimit is how long something else may hold the lock of a machine.
const lockLimit = time.Minute

// Run answers the request on in, and returns false if the action failed.
func Run(ctx context.Context, getenv func(string) string, in io.Reader, out, log io.Writer) bool {
	c, err := readConfig(getenv)
	return c.run(ctx, err, in, out, log)
}

// run does not act if the configuration has an error.
func (c config) run(ctx context.Context, wrong error, in io.Reader, out, log io.Writer) bool {
	_, secret, _ := strings.Cut(c.token, "=")
	secrets := &redactor{out: log}
	secrets.add(secret)
	a, err := answer{Version: version}, wrong
	var r request
	if err == nil {
		if err = json.NewDecoder(in).Decode(&r); err != nil {
			err = fmt.Errorf("the request is not valid: %w", err)
		}
	}
	secrets.add(r.Token)
	if err == nil {
		b := &backend{config: c, log: slog.New(slog.NewTextHandler(secrets, nil))}
		a.Machines, err = b.act(ctx, r)
	}
	if err != nil {
		a.Error = secrets.redact(err.Error())
	}
	if err := json.NewEncoder(out).Encode(a); err != nil {
		fmt.Fprintln(secrets, err)
		return false
	}
	return err == nil
}

func (b *backend) act(ctx context.Context, r request) ([]machine, error) {
	if r.Version != version {
		return nil, fmt.Errorf("the request has version %d, and this program knows version %d", r.Version, version)
	}
	if r.Action == "list" {
		return b.list(ctx)
	}
	if !validID.MatchString(r.ID) {
		return nil, fmt.Errorf("%q cannot be the ID of a machine", r.ID)
	}
	b.log = b.log.With("machine", r.ID)
	switch r.Action {
	case "create":
		if r.Size.CPUs < 1 || r.Size.MemoryMiB < 1 || r.Size.DiskGiB < 1 {
			return nil, errors.New("the size needs processors, memory and disk")
		}
		// A shell on the machine gets the address, and ParseAddress only looks at the host.
		if u, err := wire.ParseAddress(r.Server); err != nil {
			return nil, fmt.Errorf("the server's address: %w", err)
		} else if u.Path != "" {
			return nil, errors.New("the server's address cannot have a path")
		}
		if !validToken.MatchString(r.Token) {
			return nil, errors.New("the machine's token is not valid")
		}
		return nil, b.create(ctx, r)
	case "start":
		return nil, b.start(ctx, r.ID)
	case "stop":
		return nil, b.stop(ctx, r.ID)
	case "delete":
		return nil, b.delete(ctx, r.ID)
	}
	return nil, fmt.Errorf("there is no action %q", r.Action)
}

// redactor takes the secrets out of what the program says, whoever put them there: Proxmox can repeat what it was sent.
type redactor struct {
	out     io.Writer
	secrets []string
}

func (r *redactor) add(secret string) {
	if secret != "" {
		r.secrets = append(r.secrets, secret)
	}
}

func (r *redactor) redact(text string) string {
	for _, secret := range r.secrets {
		text = strings.ReplaceAll(text, secret, "[removed]")
	}
	return text
}

// Write gets whole lines from slog.
func (r *redactor) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.out, r.redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
