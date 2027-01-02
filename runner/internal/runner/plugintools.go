package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The tools of plugins, which an agent has beside those of the runner itself.
// The server knows which ones an agent here can use, and has the plugin's server part or machine part answer (server/docs/protocol.md, "Parts for the agent").

// pluginTools returns the server's list.
func (c *client) pluginTools() (any, error) {
	if !c.local {
		return nil, errOnlyHere
	}
	s, err := readServer(c.r.serverPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"tools": []wire.Tool{}}, nil
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := c.whileThere("the agent does not wait for it any more")
	defer cancel()
	b, err := fetchWithin(ctx, listToolsTimeout, s, http.MethodGet, "/api/runner/tools", nil)
	return json.RawMessage(b), err
}

// callPluginTool returns the answer of the plugin: a value, or the error of the tool.
func (c *client) callPluginTool(q request) (any, error) {
	if !c.local {
		return nil, errOnlyHere
	}
	by, err := c.r.caller(q.By)
	if err != nil {
		return nil, err
	}
	s, err := readServer(c.r.serverPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNotOnServer
	}
	if err != nil {
		return nil, err
	}
	body, err := wire.JSONWith(map[string]string{"session": by}, "arguments", q.Arguments)
	if err != nil {
		return nil, err
	}
	ctx, cancel := c.whileThere("the agent does not wait for it any more")
	defer cancel()
	b, err := fetchWithin(ctx, wire.CallTimeout+10*time.Second, s, http.MethodPost,
		"/api/runner/tools/"+url.PathEscape(q.Plugin)+"/"+url.PathEscape(q.Tool), body)
	if code := refusedWith(err); err != nil && (code == "" || code == "failed" || code == "call_timeout") {
		return nil, unsure{fmt.Errorf("this may be done or not: %w", err)}
	}
	return json.RawMessage(b), err
}

const (
	listToolsTimeout = 5 * time.Second
	// listToolsAgain is how long the agent's MCP server waits before it asks again for a list that it did not get.
	listToolsAgain = 10 * time.Second
)

// addToolsOfPlugins gives the agent the tools that there are now. They stay the same until pi starts again.
// If the runner or the server does not answer, the agent gets them later, while it works.
func (t *tools) addToolsOfPlugins(ctx context.Context, s *mcp.Server) {
	err := t.listToolsOfPlugins(ctx, s)
	if err == nil {
		return
	}
	log.Printf("could not get the tools of plugins yet: %v", err)
	go func() {
		for err != nil {
			select {
			case <-time.After(listToolsAgain):
			case <-ctx.Done():
				return
			}
			err = t.listToolsOfPlugins(ctx, s)
		}
	}()
}

func (t *tools) listToolsOfPlugins(ctx context.Context, s *mcp.Server) error {
	ctx, cancel := context.WithTimeout(ctx, listToolsTimeout+time.Second)
	defer cancel()
	c, err := t.reach(ctx)
	if err != nil {
		return err
	}
	defer c.close()
	b, err := c.ask(map[string]any{"op": "list_tools"})
	if err != nil {
		return err
	}
	var list struct{ Tools []wire.Tool }
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	for _, tool := range list.Tools {
		// The name of a tool has no two underscores, so this name says which plugin it is of.
		s.AddTool(&mcp.Tool{Name: tool.Plugin + "__" + tool.Name, Description: tool.Description, InputSchema: tool.Arguments},
			func(ctx context.Context, call *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				text, err := t.callPluginTool(ctx, tool, call.Params.Arguments)
				if err != nil {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
			})
	}
	return nil
}

// callPluginTool returns what the agent reads: a text as it is, and any other value as JSON.
func (t *tools) callPluginTool(ctx context.Context, tool wire.Tool, arguments json.RawMessage) (string, error) {
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}
	c, err := t.reach(ctx)
	if err != nil {
		return "", err
	}
	defer c.close()
	b, err := c.ask(map[string]any{"op": "call_tool", "by": t.me(), "plugin": tool.Plugin, "tool": tool.Name, "arguments": arguments})
	if errors.Is(err, errLost) {
		return "", errors.New("the connection to the runner ended before the plugin's answer, so this may be done or not. If you call the tool again, it can be done twice")
	}
	if err != nil {
		return "", err
	}
	var answer struct {
		Value json.RawMessage
		Error string
	}
	if err := json.Unmarshal(b, &answer); err != nil {
		return "", errors.New("the server's answer is damaged")
	}
	if answer.Error != "" {
		return "", errors.New(answer.Error)
	}
	if answer.Value == nil {
		return "Done. The tool gave no answer.", nil
	}
	var text string
	if json.Unmarshal(answer.Value, &text) == nil {
		return text, nil
	}
	return string(answer.Value), nil
}
