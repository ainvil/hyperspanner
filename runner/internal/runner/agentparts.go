package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// What plugins bring for the agents (server/docs/protocol.md, "Parts for the agent").
// The chat host asks for the folders each time it starts pi, and the session's MCP server asks for the tools (plugintools.go).

// agentPartsTimeout is for all parts of one start. Pi then starts with what the session had before.
const agentPartsTimeout = 20 * time.Second

// agentPartsFolder has a folder for each plugin, which is the same one at each start of pi. The path goes on from the state folder.
func agentPartsFolder(session string) string { return filepath.Join("agents", session) }

// agentPart is the folder of a plugin that pi loads.
type agentPart struct {
	Plugin string `json:"plugin"`
	Folder string `json:"folder"`
}

// agentParts returns the folders for a pi that is about to start. The pi before has ended, so nobody uses the old ones.
func (c *client) agentParts(id string) (any, error) {
	if !c.local {
		return nil, errors.New("only the chat host of this session can ask for the parts of plugins for its agent")
	}
	ctx, cancel := c.whileThere("the chat host does not wait for it any more")
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, agentPartsTimeout)
	defer stop()
	defer c.r.lock(id + "/agent")()
	if _, ok := c.r.get(id); !ok {
		return nil, errNoSession
	}
	folder := filepath.Join(c.r.StateDir, agentPartsFolder(id))
	problem := ""
	if err := c.r.replaceAgentParts(ctx, folder); err != nil {
		problem = err.Error()
	}
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	parts := []agentPart{}
	for _, e := range entries {
		parts = append(parts, agentPart{e.Name(), filepath.Join(folder, e.Name())})
	}
	return map[string]any{"parts": parts, "error": problem}, nil
}

// replaceAgentParts replaces the folder's content with what the server has. After an error, the folder stays as it was.
func (r *Runner) replaceAgentParts(ctx context.Context, folder string) error {
	s, err := readServer(r.serverPath())
	if errors.Is(err, os.ErrNotExist) {
		return os.RemoveAll(folder)
	}
	if err != nil {
		return err
	}
	next := folder + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	defer os.RemoveAll(next)
	if err := os.MkdirAll(next, 0o700); err != nil {
		return err
	}
	had, err := listParts(ctx, s, "/api/runner/agent-parts")
	if err != nil {
		return err
	}
	for len(had) > 0 {
		for _, part := range had {
			if err = saveAgentPart(ctx, s, part, filepath.Join(next, part.ID)); err != nil {
				break
			}
		}
		if err == nil {
			break
		}
		// A plugin can have changed since the list. Then there is another list.
		now, listErr := listParts(ctx, s, "/api/runner/agent-parts")
		if listErr != nil || slices.Equal(now, had) {
			return err
		}
		if err := clearFolder(next); err != nil {
			return err
		}
		had = now
	}
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	return os.Rename(next, folder)
}

func clearFolder(folder string) error {
	return errors.Join(os.RemoveAll(folder), os.Mkdir(folder, 0o700))
}

func saveAgentPart(ctx context.Context, s savedServer, part wire.Part, folder string) error {
	archive, err := fetch(ctx, s, http.MethodGet, "/api/runner/agent-parts/"+url.PathEscape(part.ID)+"/"+url.PathEscape(part.Hash), nil)
	if err != nil {
		return err
	}
	files, err := bundle.Files(archive)
	if err != nil {
		return fmt.Errorf("the plugin %s: %w", part.ID, err)
	}
	for name, text := range files {
		file := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, text, 0o600); err != nil {
			return err
		}
	}
	return nil
}
