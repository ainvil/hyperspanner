package proxmox

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const joinToken = "the-one-time-token"

func TestMain(m *testing.M) {
	poll = 0
	os.Exit(m.Run())
}

// world is a fake Proxmox with machines that nobody may change, and the program that talks to it.
type world struct {
	t      *testing.T
	fake   *fakeProxmox
	others map[int]fakeMachine
}

func newWorld(t *testing.T) *world {
	f := newFake()
	f.machines[101] = &fakeMachine{pool: "test", name: "without-label", running: true, disk: 8}
	f.machines[102] = &fakeMachine{pool: "other", name: "other-pool", description: label + "one", disk: 8}
	f.machines[103] = &fakeMachine{pool: "test", name: "a-template", template: true, description: label + "one", disk: 8}
	f.machines[104] = &fakeMachine{pool: "test", name: "hyperspanner-one", description: "mentions " + label + "one", disk: 8}
	w := &world{t: t, fake: f, others: map[int]fakeMachine{}}
	for id, m := range f.machines {
		w.others[id] = *m
	}
	return w
}

// RoundTrip gives the program's requests to the fake without a network, since the tests make a great many.
func (f *fakeProxmox) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	defer func() {
		if recover() != nil {
			resp, err = nil, io.ErrUnexpectedEOF
		}
	}()
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w.Result(), nil
}

func requestFor(action, id, token string) string {
	if action != "create" {
		return fmt.Sprintf(`{"version":1,"action":%q,"id":%q}`, action, id)
	}
	return fmt.Sprintf(`{"version":1,"action":"create","id":%q,"server":"https://hyperspanner.example.com","token":%q,`+
		`"size":{"cpus":4,"memoryMiB":8192,"diskGiB":40}}`, id, token)
}

// run is one run of the program, which ends early if the fake kills it.
func (w *world) run(input string) answer {
	w.t.Helper()
	ctx, cancel := context.WithCancel(w.t.Context())
	defer cancel()
	if plan := w.fake.fault; plan != nil {
		w.fake.fault = func(call int) fault {
			f := plan(call)
			if f == killed {
				cancel()
			}
			return f
		}
		defer func() { w.fake.fault = plan }()
	}
	var out, log strings.Builder
	c := config{
		url: "https://proxmox.example.com/api2/json", token: apiToken, client: &http.Client{Transport: w.fake},
		node: "node1", pool: "test", storage: "disks", template: templateID,
	}
	ok := c.run(ctx, nil, strings.NewReader(input), &out, &log)
	return w.read(ok, out.String(), log.String())
}

// read checks what the program has written, and returns its answer.
func (w *world) read(ok bool, out, log string) answer {
	w.t.Helper()
	_, secret, _ := strings.Cut(apiToken, "=")
	for _, secret := range []string{secret, joinToken} {
		if strings.Contains(out+log, secret) {
			w.t.Errorf("a token is in the answer or the log:\n%s%s", out, log)
		}
	}
	var a answer
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		w.t.Fatalf("%v: %s", err, out)
	}
	if a.Version != 1 || ok != (a.Error == "") {
		w.t.Errorf("the program returns %v with the answer %s", ok, out)
	}
	return a
}

func (w *world) must(input string) answer {
	w.t.Helper()
	a := w.run(input)
	if a.Error != "" {
		w.t.Fatalf("%s: %s", input, a.Error)
	}
	return a
}

// check compares Proxmox with the states that the machines should have, by ID.
func (w *world) check(want map[string]string) {
	w.t.Helper()
	for _, task := range w.fake.tasks {
		for task.left > 0 {
			w.fake.step(1)
		}
	}
	got := map[string]string{}
	for vmid, m := range w.fake.machines {
		if other, ok := w.others[vmid]; ok {
			if !reflect.DeepEqual(*m, other) {
				w.t.Errorf("machine %d has changed from %+v to %+v", vmid, other, *m)
			}
			continue
		}
		_, id, _ := strings.Cut(strings.TrimSpace(m.description), label)
		if got[id] != "" {
			w.t.Errorf("two machines have the ID %q", id)
		}
		got[id] = "stopped"
		if m.running {
			got[id] = "running"
		}
		if m.pool != "test" || m.cores != 4 || m.memory != 8192 || m.disk != 40 || m.name != "hyperspanner-"+id ||
			m.file != "https://hyperspanner.example.com\n"+joinToken+"\n" {
			w.t.Errorf("the machine %q is %+v", id, *m)
		}
	}
	for vmid := range w.others {
		if w.fake.machines[vmid] == nil {
			w.t.Errorf("machine %d is gone", vmid)
		}
	}
	if !maps.Equal(got, want) {
		w.t.Errorf("the machines are %v, and not %v", got, want)
	}
	if w.fake.wrong != nil {
		w.t.Errorf("the program did %q", w.fake.wrong)
	}
	listed := map[string]string{}
	for _, m := range w.must(`{"version":1,"action":"list"}`).Machines {
		listed[m.ID] = m.State
	}
	if !maps.Equal(listed, want) {
		w.t.Errorf("the list is %v, and not %v", listed, want)
	}
}

// state brings the machine "one" into a state, without a fault.
func (w *world) state(state string) {
	if state != "" {
		w.must(requestFor("create", "one", joinToken))
	}
	if state == "stopped" {
		w.must(requestFor("stop", "one", ""))
	}
}

var after = map[string]string{"create": "running", "start": "running", "stop": "stopped", "delete": ""}

// Each action goes wrong at each of its calls, in each way, and is then repeated.
func TestRepeatAfterAFault(t *testing.T) {
	for _, c := range []struct{ action, state string }{
		{"create", ""}, {"create", "stopped"}, {"create", "running"}, {"start", "stopped"}, {"start", "running"},
		{"stop", "running"}, {"stop", "stopped"}, {"delete", "running"}, {"delete", "stopped"}, {"delete", ""},
		{"list", "running"}, {"list", ""},
	} {
		for f := refused; f < faults; f++ {
			t.Run(fmt.Sprintf("%s-%s/%d", c.action, c.state, f), func(t *testing.T) {
				t.Parallel()
				for at, reached := 0, true; reached; at++ {
					w := newWorld(t)
					w.state(c.state)
					begin := len(w.fake.calls)
					reached = false
					w.fake.fault = func(call int) fault {
						if call-begin == at {
							reached = true
							return f
						}
						return none
					}
					request := requestFor(c.action, "one", joinToken)
					a := w.run(request)
					if c.action == "list" && a.Error == "" && (len(a.Machines) == 1) != (c.state != "") {
						t.Errorf("a faulted list leaves out a machine: %v", a.Machines)
					}
					w.fake.fault = nil
					w.must(request)
					want := map[string]string{}
					state := after[c.action]
					if c.action == "list" {
						state = c.state
					}
					if state != "" {
						want["one"] = state
					}
					w.check(want)
					if t.Failed() {
						t.Fatalf("after a fault at call %d: %q", at, w.fake.calls[begin:])
					}
				}
			})
		}
	}
}

// What was cut off need not be what comes next: a create can be followed by a delete.
func TestRandomActionsAndFaults(t *testing.T) {
	for seed := range uint64(100) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(seed, 79))
			w := newWorld(t)
			w.fake.fault = func(int) fault {
				if random.IntN(40) > 0 {
					return none
				}
				return fault(1 + random.IntN(int(faults)-1))
			}
			want := map[string]string{}
			created := map[string]bool{} // whether a create has worked since the last delete. If not, a start or a stop can fail
			for range 12 {
				id := []string{"one", "two", "three"}[random.IntN(3)]
				run := func() (string, answer) {
					action := []string{"create", "delete", "start", "stop"}[random.IntN(4)]
					if !created[id] && (action == "start" || action == "stop") {
						action = "create"
					}
					a := w.run(requestFor(action, id, joinToken))
					if action == "delete" || action == "create" && a.Error == "" {
						created[id] = action == "create"
					}
					return action, a
				}
				// First come runs that nobody repeats, whatever they did. Then comes one that is repeated until it works.
				for range random.IntN(3) {
					run()
				}
				action, a := run()
				for try := 0; a.Error != ""; try++ {
					if try == 100 {
						t.Fatalf("%s does not work: %s", action, a.Error)
					}
					a = w.run(requestFor(action, id, joinToken))
				}
				created[id] = action != "delete"
				if want[id] = after[action]; want[id] == "" {
					delete(want, id)
				}
			}
			w.fake.fault = nil
			w.check(want)
		})
	}
}

// A create that is cut off, and a delete in its place.
func TestDeleteAfterACutCreate(t *testing.T) {
	for at := range 40 {
		w := newWorld(t)
		w.fake.fault = func(call int) fault {
			if call == at {
				return killed
			}
			return none
		}
		w.run(requestFor("create", "one", joinToken))
		w.fake.fault = nil
		w.must(requestFor("delete", "one", ""))
		w.check(map[string]string{})
	}
}

// A start does not finish a create that was cut off, but the next create does.
func TestStartAfterACutCreate(t *testing.T) {
	for at := range 60 {
		w := newWorld(t)
		w.fake.fault = func(call int) fault {
			if call == at {
				return killed
			}
			return none
		}
		w.run(requestFor("create", "one", joinToken))
		w.fake.fault = nil
		w.run(requestFor("start", "one", ""))
		w.must(requestFor("create", "one", joinToken))
		w.check(map[string]string{"one": "running"})
	}
}

func TestCreatesAndDeletesAtOnce(t *testing.T) {
	for range 20 {
		w := newWorld(t)
		want := map[string]string{}
		for _, id := range []string{"old-1", "old-2"} {
			w.must(requestFor("create", id, joinToken))
		}
		var all sync.WaitGroup
		for _, id := range []string{"old-1", "old-2"} {
			all.Go(func() { w.must(requestFor("delete", id, "")) })
		}
		for _, id := range []string{"one", "two", "three", "four"} {
			want[id] = "running"
			all.Go(func() { w.must(requestFor("create", id, joinToken)) })
		}
		all.Wait()
		w.check(want)
	}
}

// A machine that is started soon after it was stopped is locked for a while, and each action waits for that.
func TestActionsAfterAStopAndAStart(t *testing.T) {
	for _, action := range []string{"stop", "delete", "create"} {
		w := newWorld(t)
		w.state("stopped")
		w.must(requestFor("start", "one", ""))
		request := requestFor(action, "one", joinToken)
		if action == "create" {
			request = strings.Replace(request, `"cpus":4`, `"cpus":2`, 1) // so that it has to stop the machine
			w.must(request)
			request = requestFor(action, "one", joinToken)
		}
		w.must(request)
		want := map[string]string{}
		if after[action] != "" {
			want["one"] = after[action]
		}
		w.check(want)
	}
}

func TestDiskSize(t *testing.T) {
	for disk, want := range map[string]int{
		"local:100/vm-100-disk-0.qcow2,discard=on,size=40G": 40, "pool:vm-100-disk-0,size=2T,ssd=1": 2048, "pool:x,size=3584M": 0, "": 0,
	} {
		if got := diskGiB(disk); got != want {
			t.Errorf("%q has %d GiB, and not %d", disk, got, want)
		}
	}
}

func TestARepeatedCreateWritesTheNewToken(t *testing.T) {
	w := newWorld(t)
	w.must(requestFor("create", "one", "an-old-token"))
	w.must(requestFor("create", "one", joinToken))
	w.check(map[string]string{"one": "running"})
}

func TestTwoMachinesWithOneLabel(t *testing.T) {
	w := newWorld(t)
	w.state("running")
	copied := *w.fake.machines[100]
	w.fake.machines[200] = &copied
	for action := range after {
		before := len(w.fake.tasks)
		if a := w.run(requestFor(action, "one", joinToken)); !strings.Contains(a.Error, "the machines 100 and 200 both have the label") {
			t.Errorf("%s: %q", action, a.Error)
		}
		if len(w.fake.tasks) > before {
			t.Errorf("%s has started a task", action)
		}
	}
}

func TestGuestAgentThatNeverComes(t *testing.T) {
	agentLimit = 50 * time.Millisecond
	defer func() { agentLimit = 10 * time.Minute }()
	w := newWorld(t)
	w.fake.fault = func(int) fault {
		for _, m := range w.fake.machines {
			if m.boots > 0 {
				m.boots = 6
			}
		}
		return none
	}
	if a := w.run(requestFor("create", "one", joinToken)); !strings.Contains(a.Error, "QEMU guest agent is not running") {
		t.Errorf("the error is %q", a.Error)
	}
}

// Over a real connection, with the configuration from the environment.
func TestConfiguration(t *testing.T) {
	w := newWorld(t)
	server := httptest.NewUnstartedServer(w.fake)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, value, want string }{
		{"HYPERSPANNER_PROXMOX_TOKEN", "", "HYPERSPANNER_PROXMOX_TOKEN is missing"},
		{"HYPERSPANNER_PROXMOX_TOKEN", "x=01234567-89ab-cdef-0123-456789abcdef", "has to look like"},
		{"HYPERSPANNER_PROXMOX_TOKEN", apiToken + "0", "no such token"},
		{"HYPERSPANNER_PROXMOX_URL", "http://proxmox.example.com", "has to look like https://"},
		{"HYPERSPANNER_PROXMOX_TEMPLATE", "ubuntu", "has to be the template's number"},
		{"HYPERSPANNER_PROXMOX_POOL", "another", "/pool/another, Pool.Audit"}, // an empty list would be wrong here
		{"HYPERSPANNER_PROXMOX_CA_FILE", "", "certificate"},
		{"HYPERSPANNER_PROXMOX_CA_FILE", "/dev/null", "does not hold a certificate"},
		{"", "", ""},
	} {
		env := map[string]string{
			"HYPERSPANNER_PROXMOX_URL": server.URL, "HYPERSPANNER_PROXMOX_CA_FILE": ca, "HYPERSPANNER_PROXMOX_TOKEN": apiToken,
			"HYPERSPANNER_PROXMOX_NODE": "node1", "HYPERSPANNER_PROXMOX_POOL": "test",
			"HYPERSPANNER_PROXMOX_STORAGE": "disks", "HYPERSPANNER_PROXMOX_TEMPLATE": fmt.Sprint(templateID),
		}
		env[c.name] = c.value
		var out, log strings.Builder
		request := strings.NewReader(requestFor("create", "one", joinToken))
		ok := Run(t.Context(), func(name string) string { return env[name] }, request, &out, &log)
		if a := w.read(ok, out.String(), log.String()); !strings.Contains(a.Error, c.want) || ok != (c.want == "") {
			t.Errorf("%s=%q: the error is %q", c.name, c.value, a.Error)
		}
	}
	w.check(map[string]string{"one": "running"})
}

func TestRefusals(t *testing.T) {
	create := requestFor("create", "one", joinToken)
	for _, c := range []struct{ request, want string }{
		{"", "the request is not valid"},
		{`{"version":2,"action":"list"}`, "version 2"},
		{`{"version":1,"action":"paint","id":"one"}`, `no action "paint"`},
		{requestFor("start", "nobody", ""), "no machine with this ID"},
		{requestFor("stop", "nobody", ""), "no machine with this ID"},
		{requestFor("delete", "", ""), "cannot be the ID"},
		{requestFor("delete", "one\ntwo", ""), "cannot be the ID"},
		{requestFor("create", "one", "a b"), "token is not valid"},
		{strings.Replace(create, `"cpus":4`, `"cpus":0`, 1), "the size needs"},
		{strings.Replace(create, `:40`, `:8`, 1), "with the template's size as the smallest"},
		{strings.Replace(create, "https://", "http://", 1), "https://"},
		{strings.Replace(create, ".com", ".com/$(id)", 1), "cannot have a path"},
	} {
		w := newWorld(t)
		if a := w.run(c.request); !strings.Contains(a.Error, c.want) {
			t.Errorf("%s: the error is %q", c.request, a.Error)
		}
	}
}
