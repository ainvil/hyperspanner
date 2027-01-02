package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// startScope stands for the session's ID in the name of the scope of its script start.
// The script start can run beside another script of the session, such as a setup that goes on while pi starts again.
func startScope(id string) string { return id + ".start" }

// startFile returns the path of the file in which the script start writes its variables.
// They can be secrets, so the file is in a folder that systemd keeps in memory, and not in the state folder.
func (r *Runner) startFile(id string) string {
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), r.unitPrefix()+"-"+id+".start.env")
}

// runStart runs the script start for a chat host that is about to start pi, and returns the variables that it sets.
// The script ends if the host no longer waits for it.
func (c *client) runStart(id string) (any, error) {
	if !c.local {
		return nil, errors.New("only the chat host of this session can run its script start")
	}
	ctx, cancel := c.whileThere("the chat host does not wait for it any more")
	defer cancel()
	defer c.r.lock(id + "/start")()
	s, ok := c.r.get(id)
	if !ok {
		return nil, errNoSession
	}
	// A request of a host that has ended meanwhile must not start the script after stopStart.
	if _, running := c.r.readHost(id); !running {
		return nil, errNoHost
	}
	variables, err := c.r.startVariables(ctx, s)
	if err != nil {
		return nil, err
	}
	return map[string]any{"variables": variables}, nil
}

// whileThere returns a context that ends with the client's connection, for the reason why.
func (c *client) whileThere(why string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-c.gone:
			cancel(errors.New(why))
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(nil) }
}

// startVariables runs the script start, if there is one. The caller holds its lock.
func (r *Runner) startVariables(ctx context.Context, s session) (map[string]string, error) {
	path, err := findScript(s.Folder, "start")
	if err != nil || path == "" {
		return map[string]string{}, err
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		return nil, fmt.Errorf("the script %s did not run, since the runner has no XDG_RUNTIME_DIR for its variables", path)
	}
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	file := r.startFile(s.ID)
	env = append(env, "HYPERSPANNER_SESSION_ID="+s.ID, "HYPERSPANNER_ENV_FILE="+file)
	if s.Dir != "" {
		env = append(env, "HYPERSPANNER_SESSION_DIR="+s.Dir)
	}
	return readVariables(path, file, func() error {
		return r.runInLimit(ctx, startScope(s.ID), r.startTimeout, r.scriptOutput(s.ID, path), s.Folder, env, "the script "+path, path)
	})
}

// stopStart ends the script start of a session whose host has ended, also one that an earlier runner left behind.
func (r *Runner) stopStart(id string) error {
	defer r.lock(id + "/start")()
	err := r.stopScope(startScope(id))
	if removeErr := os.Remove(r.startFile(id)); !errors.Is(removeErr, os.ErrNotExist) {
		err = errors.Join(err, removeErr)
	}
	return err
}
