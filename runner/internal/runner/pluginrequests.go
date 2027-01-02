package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ainvil/hyperspanner/internal/bundle"
)

// The tools with which an agent sees the person's plugins and asks for changes to them (server/docs/protocol.md, "Requests for plugins").
// None of them needs the permission to reach the other machines, since nothing runs before the person's yes.

// listPlugins returns the server's answer, with the command that clones the person's repo.
func (r *Runner) listPlugins() (any, error) {
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	answer, err := askServer(at, http.MethodGet, "/api/runner/all-plugins", nil)
	if err != nil {
		return nil, err
	}
	clone, err := cloneCommand(at.server.Address, r.StateDir)
	return struct {
		Clone string          `json:"clone"`
		List  json.RawMessage `json:"list"`
	}{clone, answer}, err
}

// linkPlugin asks for a link of a folder, and returns its full path, which the person sees.
func (r *Runner) linkPlugin(q request) (any, error) {
	by, err := r.caller(q.By)
	if err != nil {
		return nil, err
	}
	folder, err := findFolder(q.Folder)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(folder, bundle.ManifestFile)); err != nil {
		return nil, fmt.Errorf("the folder of a plugin needs a %s: %w", bundle.ManifestFile, err)
	}
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	h, _ := r.readHost(by)
	answer, err := askServer(at, http.MethodPost, "/api/runner/link-requests", map[string]any{"by": map[string]any{"session": by, "title": h.Title}, "folder": folder})
	if err != nil {
		return nil, err
	}
	var got struct{ Linked bool }
	err = json.Unmarshal(answer, &got)
	return map[string]any{"folder": folder, "linked": got.Linked}, err
}

// cloneCommand is a command for a shell. Git gets the key from this program each time, and no other helper of the person sees it.
func cloneCommand(address, stateDir string) (string, error) {
	program, err := lastingProgram()
	if err != nil {
		return "", err
	}
	stateDir, err = filepath.Abs(stateDir)
	helper := "!" + shellWord(program) + " credential --state-dir " + shellWord(stateDir)
	return "git clone --config credential.helper= --config " + shellWord("credential.helper="+helper) + " " + shellWord(address+"/repo.git"), err
}

// lastingProgram returns the path of this program. If it is installed, that is the link that also leads to each later version.
func lastingProgram() (string, error) {
	_, dir, err := installedIn()
	if err != nil {
		return "", err
	}
	if dir == "" {
		return os.Executable()
	}
	home, err := os.UserHomeDir()
	return installedLink(home), err
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,-]+$`)

// shellWord quotes a text if a shell would not take it as one word.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type linkPluginArgs struct {
	Folder string `json:"folder" jsonschema:"the plugin's folder on your machine, with its plugin.json: a full path, or one that starts with ~/. The folder's name is the plugin's ID"`
}

func (t *tools) addPluginTools(s *mcp.Server, reads, adds *mcp.ToolAnnotations) {
	const aboutNo = "If they have said no, do not ask again unless they tell you to. "
	add(s, "list_plugins", reads, t.listPlugins,
		"Lists the plugins that extend the person's Hyperspanner app, what waits for the person's answer, and their last answers. "+
			"Call it before you write or change a plugin, and to learn what the person has answered. "+
			"The person's Git repo holds the plugins, each in a folder below plugins/ with its ID as the name: the `clone` is the command that clones the repo, and it needs no login. "+
			"The branch main is what runs, and nobody can push it. To change a plugin for good, commit on a new branch and push that: the person then sees the whole difference in their app, and nothing of it runs before they say yes. "+
			"Each later push to the branch replaces the request, and deleting the branch on the server takes it back. "+aboutNo+
			"A request with the state `behind` lacks commits of main, so the person cannot say yes: merge origin/main into the branch, and push it again. "+
			"The branch remote/main has what others have pushed to the remote of the repo, such as on GitHub, and nobody can push it: if it is `behind`, merge it and origin/main into a new branch, and push that one. "+
			"A plugin that is `linked` runs from a folder in place of what main has, so a change of main shows only once the person ends that link.")
	add(s, "link_plugin", adds, t.linkPlugin,
		"Asks the person whether the app may run a plugin from its folder on your machine, and returns at once. "+
			"After their yes, each saved change of the folder's files runs in the person's apps by itself, so use it to try a plugin while you write it. "+
			"They see the request with the folder and your session in their app. Tell them that it is there. The tool list_plugins says later what they have answered. "+aboutNo+
			"A link is not for good: to have a plugin stay, push a branch, as list_plugins says.")
}

func (t *tools) listPlugins(ctx context.Context, _ noArgs) (string, error) {
	var data struct {
		Clone string
		List  struct{ Plugins, Requests, Answers []json.RawMessage }
	}
	if err := t.askRunner(ctx, map[string]any{"op": "list_plugins"}, &data); err != nil {
		return "", err
	}
	return jsonLine(struct {
		Clone    string            `json:"clone"`
		Plugins  []json.RawMessage `json:"plugins"`
		Requests []json.RawMessage `json:"waitingForThePerson"`
		Answers  []json.RawMessage `json:"lastAnswers"` // the newest one first
	}{data.Clone, data.List.Plugins, data.List.Requests, data.List.Answers})
}

func (t *tools) linkPlugin(ctx context.Context, in linkPluginArgs) (string, error) {
	if strings.TrimSpace(in.Folder) == "" {
		return "", errors.New("the folder is empty")
	}
	var data struct {
		Folder string
		Linked bool
	}
	if err := t.askRunner(ctx, map[string]any{"op": "link_plugin", "folder": in.Folder, "by": t.me()}, &data); err != nil {
		return "", err
	}
	if data.Linked {
		return "The folder " + data.Folder + " is linked already. If its plugin has an error, list_plugins says so.", nil
	}
	return "The person's app now asks them whether to link " + data.Folder + ". Nothing of it runs before they say yes. The tool list_plugins says later what they have answered.", nil
}

// askRunner asks the own runner, and reads the data of its answer.
func (t *tools) askRunner(ctx context.Context, q map[string]any, data any) error {
	c, err := t.reach(ctx)
	if err != nil {
		return err
	}
	defer c.close()
	b, err := c.ask(q)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, data)
}
