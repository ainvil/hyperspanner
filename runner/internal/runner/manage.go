package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The tools with which an agent manages the person's machines, and what the runner asks the server for them (server/docs/protocol.md, "Requests of agents").

// manageTimeout is for an answer of the server. To stop a machine, it waits up to half a minute for that machine's runner.
const manageTimeout = time.Minute

// manageMachine passes what an agent here asks for on to the server, which checks that the person allows it. It returns the server's answer.
func (r *Runner) manageMachine(q request) (json.RawMessage, error) {
	by, err := r.caller(q.By)
	if err != nil {
		return nil, err
	}
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	method, path := http.MethodPost, "/api/runner/machines"
	if q.Op != "create_machine" {
		path += "/" + url.PathEscape(q.Machine)
	}
	h, _ := r.readHost(by)
	body := map[string]any{"by": map[string]any{"session": by, "title": h.Title}}
	switch q.Op {
	case "create_machine":
		body["attempt"], body["name"], body["size"] = q.Attempt, q.Name, q.Size
	case "get_machine":
		method, body = http.MethodGet, nil
	case "start_machine":
		path += "/start"
	case "stop_machine":
		path += "/stop"
	case "delete_machine":
		path += "/deletion"
	}
	return askServer(at, method, path, body)
}

// askServer sends what an agent asks for to the server, and returns its answer. The body can be nil.
func askServer(at *onServer, method, path string, body map[string]any) (json.RawMessage, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(at.ctx, manageTimeout)
	defer cancel()
	res, err := ask(ctx, at.server, method, path, "application/json", b)
	if err != nil {
		return nil, unsure{fmt.Errorf("the server did not answer, so this may be done or not: %w", err)}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err := wire.ReadRefusal(res)
		if code := refusedWith(err); code == "" || code == "failed" {
			return nil, unsure{err}
		}
		return nil, err
	}
	var answer json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		return nil, unsure{err}
	}
	return answer, nil
}

type createMachineArgs struct {
	Name      string `json:"name" jsonschema:"what the person sees in their list of machines"`
	CPUs      int32  `json:"cpus,omitempty" jsonschema:"the number of processors. By default, it is 4"`
	MemoryMiB int32  `json:"memory_mib,omitempty" jsonschema:"the memory in MiB. By default, it is 8192"`
	DiskGiB   int32  `json:"disk_gib,omitempty" jsonschema:"the disk in GiB. By default, it is 40"`
}

type oneMachineArgs struct {
	Machine string `json:"machine" jsonschema:"the machine's ID, as in list_machines"`
}

// machineSize is the size as the server takes it, and as it answers with it.
type machineSize struct {
	CPUs      int32 `json:"cpus"`
	MemoryMiB int32 `json:"memoryMiB"`
	DiskGiB   int32 `json:"diskGiB"`
}

func (t *tools) addMachineTools(s *mcp.Server, reads, adds *mcp.ToolAnnotations) {
	const (
		aboutPermission = "It works only if the person lets your machine reach their other machines, and says so if they do not. "
		aboutJoined     = "It works only for a machine that the person's server has created. "
	)
	add(s, "create_machine", adds, t.createMachine,
		"Has the person's server create a new machine, and returns at once with its ID. "+
			"It takes minutes until the machine is ready: get_machine says how far it is. Once it is `ready`, call start_session with its ID. "+
			"The new machine has nothing of yours: no repos, no files and no credentials of the person. "+
			"The server makes only a limited number of machines, and only the person can have one deleted, so create one only if the task needs it. "+aboutPermission)
	add(s, "get_machine", reads, t.getMachine,
		"Says how a machine is. The `state` is how far it is, and `ready` is there once you can start sessions on it. "+
			"The `needs` are what keeps it awake, and the `error` is why the last action failed, which the server tries again by itself. "+
			"The `deletion` says what has become of a request to delete it. If there is no such machine any more, it was deleted. "+aboutPermission)
	add(s, "start_machine", adds, t.startMachine,
		"Starts a machine that is asleep, and returns at once. The tools for sessions start it by themselves too. "+aboutJoined+aboutPermission)
	add(s, "stop_machine", nil, t.stopMachine,
		"Puts a machine to sleep, which frees its memory. Its disk and its sessions stay, and it starts again once something needs it. "+
			"If something needs the machine now, such as an agent that works, the tool refuses and names it. "+
			"Nobody has to do this: a machine that nothing needs goes to sleep by itself after a while. "+aboutJoined+aboutPermission)
	add(s, "delete_machine", nil, t.deleteMachine,
		"Asks the person whether to delete a machine with its disk, and returns at once. Nothing is deleted before they say yes. "+
			"They see the request with your session and with what would be lost, in their app's panel “Machines and apps” or on their server's pages. Tell them that it is there. "+
			"The tool get_machine says later what they have answered. "+
			"A second request does not ask them again while the first one waits. If they have said no, do not ask again unless they tell you to. "+aboutJoined+aboutPermission)
}

func (t *tools) createMachine(ctx context.Context, in createMachineArgs) (string, error) {
	// A repeat has the same attempt, so that the server does not create a second machine.
	return t.once("create_machine", in, func(a *attempt) (string, error) {
		return t.manage(ctx, map[string]any{"op": "create_machine", "attempt": a.id, "name": in.Name, "size": machineSize{in.CPUs, in.MemoryMiB, in.DiskGiB}})
	})
}

func (t *tools) getMachine(ctx context.Context, in oneMachineArgs) (string, error) {
	return t.onMachine(ctx, "get_machine", in)
}

func (t *tools) startMachine(ctx context.Context, in oneMachineArgs) (string, error) {
	return t.onMachine(ctx, "start_machine", in)
}

func (t *tools) stopMachine(ctx context.Context, in oneMachineArgs) (string, error) {
	return t.onMachine(ctx, "stop_machine", in)
}

func (t *tools) deleteMachine(ctx context.Context, in oneMachineArgs) (string, error) {
	return t.onMachine(ctx, "delete_machine", in)
}

func (t *tools) onMachine(ctx context.Context, op string, in oneMachineArgs) (string, error) {
	if in.Machine == "" {
		return "", errors.New("the ID of the machine is empty")
	}
	return t.manage(ctx, map[string]any{"op": op, "machine": in.Machine})
}

// manage has the runner ask the server, and describes the machine in the answer.
func (t *tools) manage(ctx context.Context, q map[string]any) (string, error) {
	q["by"] = t.me()
	var data struct {
		Machine serverMachine
		Kept    bool
	}
	if err := t.askRunner(ctx, q, &data); err != nil {
		return "", err
	}
	return data.Machine.describe(data.Kept)
}

// serverMachine is what the tools read of a machine (server/docs/protocol.md, "Machines").
type serverMachine struct {
	named
	Connected            bool
	Size                 *machineSize
	Wanted, State, Error string
	Needs                []need
	Deletion             *struct{ Step string }
}

func (m serverMachine) describe(kept bool) (string, error) {
	return jsonLine(struct {
		Machine  string       `json:"machine"`
		Name     string       `json:"name"`
		State    string       `json:"state"`
		Ready    bool         `json:"ready,omitempty"`
		Error    string       `json:"error,omitempty"`
		Needs    []need       `json:"needs,omitempty"`
		Size     *machineSize `json:"size,omitempty"`
		Deletion string       `json:"deletion,omitempty"`
	}{m.ID, m.Name, m.state(), m.ready(), m.Error, m.Needs, m.Size, m.deletion(kept)})
}

func (m serverMachine) deletes() bool {
	return m.Deletion != nil && m.Deletion.Step != "checking" && m.Deletion.Step != "asking"
}

func (m serverMachine) ready() bool {
	return m.Connected && m.Wanted != "stopped" && !m.deletes()
}

// state says in a few words how the machine is.
func (m serverMachine) state() string {
	switch {
	case m.State == "creating":
		return "the server creates it (step 1 of 2)"
	case m.State == "joining":
		return "it starts for the first time and installs its runner (step 2 of 2)"
	case m.State == "gone":
		return "it does not exist any more"
	case m.State == "stopped" && m.Wanted == "stopped":
		return "asleep"
	case m.Wanted == "stopped":
		return "shuts down"
	case m.Connected:
		return "connected"
	case m.State == "stopped":
		return "starts"
	}
	return "not connected"
}

func (m serverMachine) deletion(kept bool) string {
	switch {
	case m.Deletion == nil && kept:
		return "The person has said no: the machine stays."
	case m.Deletion == nil:
		return ""
	case m.Deletion.Step == "checking":
		return "The server looks for what would be lost, and then asks the person."
	case m.Deletion.Step == "asking":
		return "The person has not answered yet."
	}
	return "The person has said yes, and the server deletes the machine. It asks them again if more would be lost than they have seen."
}
