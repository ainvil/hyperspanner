package proxmox

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// fakeProxmox answers as Proxmox VE does, with machines that only exist here. TestFakeAnswersAsProxmoxDoes compares the two.
// Its tasks go on by themselves: each request lets them take a step, whoever asks.
type fakeProxmox struct {
	mu       sync.Mutex
	machines map[int]*fakeMachine
	tasks    []*fakeTask
	calls    []string // the requests so far, by method and path
	wrong    []string // what no test may do

	// fault is asked before each request, and says what goes wrong with it.
	fault func(call int) fault
}

type fault int

const (
	none    fault = iota
	refused       // Proxmox answers with an error, and does nothing
	unheard       // Proxmox does it, and the connection breaks before the answer
	failing       // the task that the request starts fails
	killed        // the program ends after Proxmox has the request, and before the answer
	faults        // how many there are
)

const (
	apiToken   = "hyperspanner@pve!test=01234567-89ab-cdef-0123-456789abcdef"
	templateID = 900
	// A task takes longer than the program needs to look at all machines, or no test would meet one that still runs.
	taskSteps = 30
	// The program waits before each look at a task, so more time has passed by then.
	lookSteps = 10
	// The cleanup holds the lock for longer than a task waits for it.
	cleanupSteps = 3 * taskSteps
)

type fakeMachine struct {
	pool, name, description string
	locked                  bool // the clone is not done
	template, running       bool
	cores, memory, disk     int
	boots                   int // requests until the guest agent runs
	file                    string
	starts                  int
	// After a machine's power is off, Proxmox cleans up, and needs the machine's lock for that.
	// If the machine has started again by then, the cleanup holds the lock until it gives up.
	cleanup  int // requests in which a start would meet the cleanup
	lockHeld int // requests until the cleanup gives up
}

type fakeTask struct {
	id, kind   string
	vmid, left int // requests until it ends
	result     string
	end        func()
	undo       func() // in place of end, if it fails
	told       bool   // the active tasks have named it once since it ended
}

func newFake() *fakeProxmox {
	return &fakeProxmox{machines: map[int]*fakeMachine{
		templateID: {template: true, name: "template", disk: 16, cores: 2, memory: 2048},
	}}
}

// step lets time pass for the tasks and the guest agents.
func (f *fakeProxmox) step(steps int) {
	for _, t := range f.tasks {
		if t.left == 0 {
			continue
		}
		if t.left = max(0, t.left-steps); t.left > 0 {
			continue
		}
		if t.result == "" {
			t.result = "OK"
			t.end()
		} else if t.undo != nil {
			t.undo()
		}
	}
	for _, m := range f.machines {
		if m.running && m.boots > 0 {
			m.boots--
		}
		m.cleanup, m.lockHeld = max(0, m.cleanup-steps), max(0, m.lockHeld-steps)
	}
}

func (f *fakeProxmox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ParseForm()
	path := strings.TrimPrefix(r.URL.Path, "/api2/json")
	wrong := none
	if f.fault != nil {
		wrong = f.fault(len(f.calls))
	}
	f.calls = append(f.calls, r.Method+" "+path)
	if strings.Contains(path, "/tasks/") {
		f.step(lookSteps)
	} else {
		f.step(1)
	}
	// What an unkind Proxmox or a proxy before it could say.
	echo := fmt.Sprintf("%s with %s and %s", path, r.Header.Get("Authorization"), r.Form)
	if r.Header.Get("Authorization") != "PVEAPIToken="+apiToken {
		f.answer(w, 401, "no such token", nil)
		return
	}
	if wrong == refused {
		f.answer(w, 500, "refused "+echo, nil)
		return
	}
	before := len(f.tasks)
	status, message, data := f.handle(r.Method, path, r.Form)
	if wrong == failing && len(f.tasks) > before {
		f.tasks[before].result = "failed"
	}
	if wrong == unheard || wrong == killed {
		panic(http.ErrAbortHandler)
	}
	if message != "" {
		message += ": " + echo
	}
	f.answer(w, status, message, data)
}

func (f *fakeProxmox) answer(w http.ResponseWriter, status int, message string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"data": data, "message": message + "\n"})
}

func (f *fakeProxmox) busy(vmid int) bool {
	return slices.ContainsFunc(f.tasks, func(t *fakeTask) bool { return t.left > 0 && t.vmid == vmid && t.kind != "qmclone" })
}

func (f *fakeProxmox) task(kind string, vmid int, end func()) (int, string, any) {
	t := &fakeTask{id: fmt.Sprintf("UPID:node1:%d:%s:%d:hyperspanner@pve!test:", len(f.tasks), kind, vmid), kind: kind, vmid: vmid, left: taskSteps, end: end}
	f.tasks = append(f.tasks, t)
	return 200, "", t.id
}

func (f *fakeProxmox) handle(method, path string, form url.Values) (status int, message string, data any) {
	part := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/pools":
		if form.Get("poolid") != "test" || form.Get("type") != "qemu" {
			return 403, "Permission check failed (/pool/" + form.Get("poolid") + ", Pool.Audit)", nil
		}
		members := []map[string]any{}
		for _, vmid := range slices.Sorted(maps.Keys(f.machines)) {
			if f.machines[vmid].pool == "test" && !f.machines[vmid].locked {
				// The state here is an old one on a real Proxmox.
				members = append(members, map[string]any{"type": "qemu", "node": "node1", "vmid": vmid, "status": "unknown"})
			}
		}
		return 200, "", []map[string]any{{"poolid": "test", "members": members}}
	case path == "/cluster/nextid":
		for id := 100; ; id++ {
			if f.machines[id] == nil {
				return 200, "", strconv.Itoa(id)
			}
		}
	case len(part) == 3 && part[2] == "tasks":
		list := []map[string]any{}
		for _, t := range f.tasks {
			if t.told || form.Get("vmid") != strconv.Itoa(t.vmid) || form.Get("typefilter") != "" && form.Get("typefilter") != t.kind {
				continue
			}
			status := "RUNNING"
			if t.left == 0 {
				status, t.told = t.result, true
			}
			list = append(list, map[string]any{"upid": t.id, "status": status})
		}
		return 200, "", list
	case len(part) == 5 && part[2] == "tasks":
		for _, t := range f.tasks {
			if t.id == part[3] && t.left > 0 {
				return 200, "", map[string]any{"status": "running"}
			} else if t.id == part[3] {
				return 200, "", map[string]any{"status": "stopped", "exitstatus": t.result}
			}
		}
		return 500, "no such task", nil
	}
	if len(part) < 4 || part[2] != "qemu" {
		return 501, "not implemented", nil
	}
	vmid, _ := strconv.Atoi(part[3])
	m := f.machines[vmid]
	if m == nil || m.locked {
		// The token may see a machine only through the pool.
		return 403, fmt.Sprintf("Permission check failed (/vms/%d, VM.Audit)", vmid), nil
	}
	call := method + " " + strings.Join(part[4:], "/")
	if method != "GET" && call != "POST clone" {
		if !strings.Contains(m.description, label) || m.pool != "test" {
			f.wrong = append(f.wrong, fmt.Sprintf("%s on machine %d", call, vmid))
		}
		if f.busy(vmid) {
			return 500, "can't lock file", nil
		}
	}
	if m.lockHeld > 0 && method != "GET" && call != "POST clone" && call != "POST agent/file-write" {
		why := fmt.Sprintf("can't lock file '/var/lock/qemu-server/lock-%d.conf' - got timeout", vmid)
		if call == "PUT config" {
			return 500, why, nil
		}
		return f.failedTask("qmlocked", vmid, why)
	}
	off := func() {
		if m.running {
			m.running, m.cleanup = false, cleanupSteps
		}
	}
	switch call {
	case "GET config":
		config := map[string]any{"name": m.name, "description": m.description,
			"cores": m.cores, "memory": strconv.Itoa(m.memory), "scsi0": fmt.Sprintf("disks:vm-%d-disk-0,discard=on,size=%dG", vmid, m.disk)}
		if m.template {
			config["template"] = 1
		}
		return 200, "", config
	case "GET status/current":
		if m.running {
			return 200, "", map[string]any{"status": "running"}
		}
		return 200, "", map[string]any{"status": "stopped"}
	case "POST clone":
		newid, _ := strconv.Atoi(form.Get("newid"))
		if f.machines[newid] != nil {
			return 500, fmt.Sprintf("unable to create VM %d: config file already exists", newid), nil
		}
		if form.Get("full") != "1" || form.Get("pool") != "test" || form.Get("storage") != "disks" {
			return 400, "Parameter verification failed.", nil
		}
		clone := *m
		clone.template, clone.locked = false, true
		clone.name, clone.description = form.Get("name"), form.Get("description")
		f.machines[newid] = &clone
		status, message, data = f.task("qmclone", vmid, func() { clone.locked, clone.pool = false, form.Get("pool") })
		f.tasks[len(f.tasks)-1].undo = func() { delete(f.machines, newid) }
		return status, message, data
	case "PUT config":
		m.cores, _ = strconv.Atoi(form.Get("cores"))
		m.memory, _ = strconv.Atoi(form.Get("memory"))
		return 200, "", nil
	case "PUT resize":
		size, _ := strconv.Atoi(strings.TrimSuffix(form.Get("size"), "G"))
		if size < m.disk {
			return f.failedTask("resize", vmid, "shrinking disks is not supported")
		}
		return f.task("resize", vmid, func() { m.disk = size })
	case "POST status/start":
		if m.running {
			return f.failedTask("qmstart", vmid, fmt.Sprintf("VM %d already running", vmid))
		}
		return f.task("qmstart", vmid, func() {
			m.running, m.boots = true, 12
			m.starts++
			if m.cleanup > 0 {
				m.cleanup, m.lockHeld = 0, cleanupSteps
			}
		})
	case "POST status/shutdown":
		if form.Get("timeout") != "120" || form.Get("forceStop") != "1" {
			f.wrong = append(f.wrong, "a shutdown without a limit")
		}
		return f.task("qmshutdown", vmid, off)
	case "POST status/stop":
		return f.task("qmstop", vmid, off)
	case "DELETE ":
		if m.running {
			return 500, fmt.Sprintf("VM %d is running - destroy failed", vmid), nil
		}
		return f.task("qmdestroy", vmid, func() { delete(f.machines, vmid) })
	case "POST agent/file-write":
		if !m.running || m.boots > 0 {
			return 500, "QEMU guest agent is not running", nil
		}
		if form.Get("file") != joinFile {
			return 500, "can't open file", nil
		}
		m.file = form.Get("content")
		return 200, "", nil
	}
	return 501, "not implemented: " + call, nil
}

func (f *fakeProxmox) failedTask(kind string, vmid int, why string) (int, string, any) {
	status, message, data := f.task(kind, vmid, func() {})
	f.tasks[len(f.tasks)-1].result = why
	return status, message, data
}
