package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The tools with which an agent sees the person's projects, asks for a machine for one, and runs and reads their scripts (server/docs/protocol.md, "Projects for agents").
// The server checks what the agents of this machine may do.

var projectOps = []string{"list_projects", "place_project", "update_project", "read_project_output"}

func (r *Runner) doWithProjects(q request) (any, error) {
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	if q.Op == "list_projects" {
		answer, err := askServer(at, http.MethodGet, "/api/runner/all-projects", nil)
		if err != nil {
			return nil, err
		}
		clone, err := cloneCommand(at.server.Address, r.StateDir)
		return map[string]any{"clone": clone, "list": answer}, err
	}
	by, err := r.caller(q.By)
	if err != nil {
		return nil, err
	}
	h, _ := r.readHost(by)
	body := map[string]any{"by": map[string]any{"session": by, "title": h.Title}}
	if q.Op == "place_project" {
		body["project"], body["machine"] = q.Project, q.Machine
		return askServer(at, http.MethodPost, "/api/runner/project-requests", body)
	}
	path := "/api/runner/projects/" + url.PathEscape(q.Project)
	if q.Project == "" {
		machine := q.Machine
		if machine == "" {
			r.mu.Lock()
			machine = r.server.Machine
			r.mu.Unlock()
		}
		path = "/api/runner/machines/" + url.PathEscape(machine) + "/personal"
	}
	if q.Op == "update_project" {
		return askServer(at, http.MethodPost, path+"/update", body)
	}
	return askServer(at, http.MethodGet, path+"/output", nil)
}

type placeProjectArgs struct {
	Project string `json:"project" jsonschema:"the name of the project, as in list_projects"`
	Machine string `json:"machine,omitempty" jsonschema:"the ID of the machine, as in list_machines. By default, it is yours"`
}

type scriptsArgs struct {
	Project string `json:"project,omitempty" jsonschema:"the name of the project, as in list_projects. Without it, the tool is about the scripts in the folder personal/ of the person's repo"`
	Machine string `json:"machine,omitempty" jsonschema:"only without a project: the ID of the machine whose personal/ you mean. By default, it is yours"`
}

func (t *tools) addProjectTools(s *mcp.Server, reads, adds *mcp.ToolAnnotations) {
	const aboutOthers = "For a project on another machine than yours, it works only if the person lets your machine reach their others. "
	add(s, "list_projects", reads, t.listProjects,
		"Lists the person's projects, with what each is for, its repos, its machine and how far its setup is there. "+
			"It also lists how far the scripts in personal/ are on each machine, what waits for the person's answer, and their last answers. "+
			"Call it before you add or change a project, and to learn what the person has answered. "+
			"The person's Git repo holds the projects, each in a folder below projects/ with its name: the `clone` is the command that clones the repo, and it needs no login. "+
			"The branch main is what runs, and nobody can push it. To add or change a project, commit on a new branch from main and push that: the person then sees the whole difference in their app, and nothing of it runs before they say yes. "+
			"If they have said no, do not ask again unless they tell you to. "+
			"A request with the state `behind` lacks commits of main, so the person cannot say yes: merge origin/main into the branch, and push it again. "+
			"A setup is `waiting` for a step before it, `running`, `failed` or `done`, and it is `outOfDate` once main has changed since. read_project_output says why one has failed.")
	add(s, "place_project", adds, t.placeProject,
		"Asks the person whether to put a project on a machine, and returns at once. The project has to be on the branch main, and on no other machine. "+
			"After their yes, the machine clones the project's repos into ~/projects/<name>/ and runs its script setup. "+
			"They always have to say yes, since the machine can then read the secrets of this project. "+
			"They see the request with your session in their app. Tell them that it is there. The tool list_projects says later what they have answered. "+
			"If they have said no, do not ask again unless they tell you to.")
	add(s, "update_project", nil, t.updateProject,
		"Runs the scripts of a project on its machine now, and returns at once: `setup` if the last one has failed or the project has changed since, and else `update`. "+
			"It runs only what is on the branch main, so it needs no yes, and it starts a machine that is asleep. It does not wait for agents that work there. "+
			"Wait a few seconds, then see with read_project_output how it goes. "+aboutOthers)
	add(s, "read_project_output", reads, t.readProjectOutput,
		"Says how far the setup of a project is, why it has failed, and what its last script has printed, also while that runs. "+
			"The state is `waiting` as long as a run that you have asked for has not begun. "+
			"You get the last 20 KB. It does not start a machine that is asleep. "+aboutOthers)
}

func (t *tools) listProjects(ctx context.Context, _ noArgs) (string, error) {
	var data struct {
		Clone string
		List  struct{ Projects, Machines, Requests, Answers []json.RawMessage }
	}
	if err := t.askRunner(ctx, map[string]any{"op": "list_projects"}, &data); err != nil {
		return "", err
	}
	return jsonLine(struct {
		Clone    string            `json:"clone"`
		Projects []json.RawMessage `json:"projects"`
		Personal []json.RawMessage `json:"personal"`
		Requests []json.RawMessage `json:"waitingForThePerson"`
		Answers  []json.RawMessage `json:"lastAnswers"` // the newest one first
	}{data.Clone, data.List.Projects, data.List.Machines, data.List.Requests, data.List.Answers})
}

func (t *tools) placeProject(ctx context.Context, in placeProjectArgs) (string, error) {
	if in.Project == "" {
		return "", errors.New("the name of the project is empty")
	}
	var data struct {
		Placed      bool
		MachineName string
	}
	if err := t.askRunner(ctx, map[string]any{"op": "place_project", "project": in.Project, "machine": in.Machine, "by": t.me()}, &data); err != nil {
		return "", err
	}
	if data.Placed {
		return "The project " + in.Project + " is on the machine “" + data.MachineName + "” already. The tool list_projects says how far its setup is.", nil
	}
	return "The person's app now asks them whether to put the project " + in.Project + " on the machine “" + data.MachineName + "”. Nothing of it runs there before they say yes. The tool list_projects says later what they have answered.", nil
}

var errProjectOrMachine = errors.New("the server knows the machine of a project, so give either a project or a machine")

// askScripts asks for something about the scripts of a project, or of personal/ on a machine.
func (t *tools) askScripts(ctx context.Context, op string, in scriptsArgs, data any) error {
	if in.Project != "" && in.Machine != "" {
		return errProjectOrMachine
	}
	return t.askRunner(ctx, map[string]any{"op": op, "project": in.Project, "machine": in.Machine, "by": t.me()}, data)
}

func (t *tools) updateProject(ctx context.Context, in scriptsArgs) (string, error) {
	var data struct{}
	if err := t.askScripts(ctx, "update_project", in, &data); err != nil {
		return "", err
	}
	return "The machine runs the script as soon as it can. Wait a few seconds, or a minute if the machine was asleep, and then call read_project_output.", nil
}

func (t *tools) readProjectOutput(ctx context.Context, in scriptsArgs) (string, error) {
	var data struct {
		Setup        *wire.Setup
		Pending      bool // the run that somebody has asked for has not begun
		Step, Output string
	}
	if err := t.askScripts(ctx, "read_project_output", in, &data); err != nil {
		return "", err
	}
	setup := data.Setup
	if setup == nil {
		setup = &wire.Setup{State: "unknown"} // the runner there has not said it yet
	}
	begin := "The script " + data.Step
	if data.Pending {
		setup = &wire.Setup{State: wire.SetupWaits}
		begin = "The run that was asked for has not begun yet. In the run before it, the script " + data.Step
	}
	why := setup.Error
	if data.Output != "" && data.Step == setup.Step {
		why, _, _ = strings.Cut(why, "\n") // the rest is the end of the output
	}
	line, err := jsonLine(struct {
		State string `json:"state"`
		Step  string `json:"step,omitempty"`
		Error string `json:"error,omitempty"`
	}{setup.State, setup.Step, why})
	switch {
	case err != nil:
		return "", err
	case data.Step == "":
		return line + "\nNo script has run yet.", nil
	case data.Output == "":
		return line + "\n" + begin + " has printed nothing.", nil
	}
	return line + "\n" + begin + " has printed:\n" + lastBytes(data.Output, maxTranscript-len(line)-maxHeader), nil
}

// lastBytes returns the end of a text, with a mark if something is missing.
func lastBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := len(s) - limit + len("…")
	for !utf8.RuneStart(s[cut]) {
		cut++
	}
	return "…" + s[cut:]
}
