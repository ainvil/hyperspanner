package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// label stands before the machine's ID, on a line of its own in the description.
	// The description is the only label that a clone can get in the call that makes it: a tag would need a second call,
	// and a program that is cut off between the two would leave a machine without a label.
	label = "hyperspanner-machine: "
	// joinFile is where the template waits for the server's address and the token.
	// The guest agent makes files that everybody can read, so the template lets only root into the folder.
	joinFile = "/var/lib/hyperspanner/join"
	// disk is the one that the template starts from.
	disk = "scsi0"
	// stopLimit is how long a machine has to shut down before its power is cut, in seconds.
	stopLimit = "120"
)

type backend struct {
	config
	log *slog.Logger
}

// machine is one that this program has made.
type machine struct {
	ID    string `json:"id"`
	State string `json:"state"` // running or stopped
	path  string // in the API
	node  string
	vmid  int
	size  size
}

// has returns whether the machine has the size, or a larger disk.
func (m *machine) has(want size) bool {
	return m.size.CPUs == want.CPUs && m.size.MemoryMiB == want.MemoryMiB && m.size.DiskGiB >= want.DiskGiB
}

// list returns the machines in the pool that have the label.
func (b *backend) list(ctx context.Context) ([]machine, error) {
	machines, err := b.look(ctx)
	// Another run can delete a machine between two of the calls. Proxmox then answers the second one with an error,
	// which can also be that the token may not see the machine, since that is no longer in the pool.
	no := (*apiError)(nil)
	for try := 0; try < 5 && errors.As(err, &no); try++ {
		if err := b.pause(ctx); err != nil {
			return nil, err
		}
		machines, err = b.look(ctx)
	}
	return machines, err
}

// look fails if it cannot read one of the machines, since one that is left out would count as gone.
func (b *backend) look(ctx context.Context) ([]machine, error) {
	// Without a permission, this call or the next one fails. The call that lists all machines of Proxmox
	// would leave out those that the token may not see.
	var pools []struct {
		Members []struct {
			Node string
			VMID int
		}
	}
	if err := b.call(ctx, http.MethodGet, "/pools", url.Values{"poolid": {b.pool}, "type": {"qemu"}}, &pools); err != nil {
		return nil, err
	}
	if len(pools) != 1 {
		return nil, fmt.Errorf("Proxmox answers with %d pools in place of %s", len(pools), b.pool)
	}
	machines := []machine{}
	for _, vm := range pools[0].Members {
		m := machine{node: vm.Node, vmid: vm.VMID, path: fmt.Sprintf("/nodes/%s/qemu/%d", vm.Node, vm.VMID)}
		var config struct {
			Description string
			Template    int
			Cores       int
			Memory      json.Number
			SCSI0       string // the disk
		}
		if err := b.call(ctx, http.MethodGet, m.path+"/config", url.Values{"current": {"1"}}, &config); err != nil {
			return nil, err
		}
		for line := range strings.Lines(config.Description) {
			if id, ok := strings.CutPrefix(strings.TrimSpace(line), label); ok {
				m.ID = id
			}
		}
		if m.ID == "" || config.Template == 1 {
			continue
		}
		memory, _ := strconv.Atoi(config.Memory.String())
		m.size = size{CPUs: config.Cores, MemoryMiB: memory, DiskGiB: diskGiB(config.SCSI0)}
		// The state in the list above can be some seconds old.
		var now struct{ Status string }
		if err := b.call(ctx, http.MethodGet, m.path+"/status/current", nil, &now); err != nil {
			return nil, err
		}
		m.State = now.Status
		machines = append(machines, m)
	}
	return machines, nil
}

var diskSize = regexp.MustCompile(`(?:^|,)size=(\d+)([GT])(?:,|$)`)

// diskGiB reads the size from a disk's configuration, and returns 0 for one that is not in whole GiB.
func diskGiB(disk string) int {
	match := diskSize.FindStringSubmatch(disk)
	if match == nil {
		return 0
	}
	gib, _ := strconv.Atoi(match[1])
	if match[2] == "T" {
		gib *= 1024
	}
	return gib
}

// named returns the machine with this ID, or nil if there is none.
func (b *backend) named(ctx context.Context, id string) (*machine, error) {
	machines, err := b.list(ctx)
	if err != nil {
		return nil, err
	}
	var found *machine
	for i, m := range machines {
		if m.ID != id {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the machines %d and %d both have the label of this one. "+
				"Remove the line %q from the description of the one that is a copy", found.vmid, m.vmid, label+id)
		}
		found = &machines[i]
	}
	return found, nil
}

// find is named, but first waits for the tasks that an earlier run has begun on the machine.
func (b *backend) find(ctx context.Context, id string) (*machine, error) {
	m, err := b.named(ctx, id)
	if m == nil || err != nil {
		return nil, err
	}
	if err := b.settle(ctx, m.node, m.vmid, ""); err != nil {
		return nil, err
	}
	return b.named(ctx, id)
}

// findOrClone is find for a machine that can also be a clone which Proxmox still makes.
// Until that is done, Proxmox shows neither its description nor its pool.
func (b *backend) findOrClone(ctx context.Context, id string) (*machine, error) {
	m, err := b.find(ctx, id)
	if m != nil || err != nil {
		return m, err
	}
	if err := b.settle(ctx, b.node, b.template, "qmclone"); err != nil {
		return nil, err
	}
	return b.find(ctx, id)
}

func (b *backend) create(ctx context.Context, r request) error {
	m, err := b.findOrMake(ctx, r.ID)
	// A create of another machine has taken the number in the meantime.
	for try := 0; try < 10 && numberTaken(err); try++ {
		if err := b.pause(ctx); err != nil {
			return err
		}
		m, err = b.findOrMake(ctx, r.ID)
	}
	if err != nil {
		return err
	}
	if m.State == "running" && !m.has(r.Size) {
		// Somebody has started the machine after a create that did not get as far as the size.
		if err := b.shutDown(ctx, m); err != nil {
			return err
		}
		m.State = "stopped"
	}
	if m.State != "running" {
		b.log.Info("sets the size", "vmid", m.vmid, "cpus", r.Size.CPUs, "memoryMiB", r.Size.MemoryMiB, "diskGiB", r.Size.DiskGiB)
		err := b.retryWhileLocked(ctx, func() error {
			return b.call(ctx, http.MethodPut, m.path+"/config", url.Values{
				"sockets": {"1"},
				"cores":   {strconv.Itoa(r.Size.CPUs)},
				"memory":  {strconv.Itoa(r.Size.MemoryMiB)},
			}, nil)
		})
		if err != nil {
			return fmt.Errorf("could not set the processors and the memory: %w", err)
		}
		// This also succeeds if the disk has that size already.
		err = b.do(ctx, http.MethodPut, m.path+"/resize", url.Values{"disk": {disk}, "size": {fmt.Sprintf("%dG", r.Size.DiskGiB)}})
		if err != nil {
			return fmt.Errorf("could not set the disk to %d GiB, with the template's size as the smallest: %w", r.Size.DiskGiB, err)
		}
		if err := b.powerOn(ctx, m); err != nil {
			return err
		}
	}
	return b.writeJoinFile(ctx, m, r.Server+"\n"+r.Token+"\n")
}

func numberTaken(err error) bool {
	var no *apiError
	return errors.As(err, &no) && strings.Contains(no.text, "already exists")
}

// findOrMake returns the machine with this ID, and clones the template if there is none.
func (b *backend) findOrMake(ctx context.Context, id string) (*machine, error) {
	// This comes before the search. If the clone call of an earlier run is still on its way, the search may not find
	// that clone. But then that clone takes this same number, and Proxmox refuses the second one.
	// That fails only if a lower number has become free since the earlier run asked for one.
	var next json.Number
	if err := b.call(ctx, http.MethodGet, "/cluster/nextid", nil, &next); err != nil {
		return nil, err
	}
	m, err := b.findOrClone(ctx, id)
	if m != nil || err != nil {
		return m, err
	}
	b.log.Info("clones the template", "vmid", next)
	err = b.do(ctx, http.MethodPost, fmt.Sprintf("/nodes/%s/qemu/%d/clone", b.node, b.template), url.Values{
		"newid":       {next.String()},
		"full":        {"1"}, // Proxmox does not delete a template that has linked clones
		"pool":        {b.pool},
		"storage":     {b.storage},
		"name":        {"hyperspanner-" + id},
		"description": {"Hyperspanner made this machine, and finds it by the next line.\n\n" + label + id},
	})
	if err != nil {
		return nil, fmt.Errorf("could not clone the template: %w", err)
	}
	if m, err = b.find(ctx, id); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("Proxmox has cloned the template, but the pool does not show the new machine")
	}
	return m, nil
}

// writeJoinFile waits for the guest agent, since Proxmox answers with an error until that runs.
func (b *backend) writeJoinFile(ctx context.Context, m *machine, content string) error {
	b.log.Info("waits for the guest agent, to write the server's address and the token", "vmid", m.vmid)
	for end := time.Now().Add(agentLimit); ; {
		err := b.call(ctx, http.MethodPost, m.path+"/agent/file-write", url.Values{"file": {joinFile}, "content": {content}}, nil)
		var no *apiError
		if err == nil || !errors.As(err, &no) || no.status < 500 {
			return err
		}
		if time.Now().After(end) {
			return fmt.Errorf("the guest agent did not take the token within %s: %w", agentLimit, err)
		}
		if err := b.pause(ctx); err != nil {
			return err
		}
	}
}

func (b *backend) start(ctx context.Context, id string) error {
	m, err := b.find(ctx, id)
	if err != nil {
		return err
	}
	if m == nil {
		return errNoMachine
	}
	if m.State == "running" {
		return nil
	}
	return b.powerOn(ctx, m)
}

var errNoMachine = errors.New("the pool has no machine with this ID")

func (b *backend) powerOn(ctx context.Context, m *machine) error {
	b.log.Info("starts the machine", "vmid", m.vmid)
	if err := b.do(ctx, http.MethodPost, m.path+"/status/start", nil); err != nil {
		return fmt.Errorf("could not start the machine: %w", err)
	}
	return nil
}

func (b *backend) stop(ctx context.Context, id string) error {
	m, err := b.find(ctx, id)
	if err != nil {
		return err
	}
	if m == nil {
		return errNoMachine
	}
	if m.State != "running" {
		return nil
	}
	return b.shutDown(ctx, m)
}

func (b *backend) shutDown(ctx context.Context, m *machine) error {
	b.log.Info("shuts the machine down", "vmid", m.vmid)
	err := b.do(ctx, http.MethodPost, m.path+"/status/shutdown", url.Values{"timeout": {stopLimit}, "forceStop": {"1"}})
	if err != nil {
		return fmt.Errorf("could not stop the machine: %w", err)
	}
	return nil
}

func (b *backend) delete(ctx context.Context, id string) error {
	m, err := b.findOrClone(ctx, id)
	if m == nil || err != nil {
		return err
	}
	if m.State == "running" {
		b.log.Info("cuts the machine's power", "vmid", m.vmid)
		if err := b.do(ctx, http.MethodPost, m.path+"/status/stop", nil); err != nil {
			return fmt.Errorf("could not stop the machine: %w", err)
		}
	}
	b.log.Info("deletes the machine with its disk", "vmid", m.vmid)
	// With purge, Proxmox also removes the machine from the lists of what to back up.
	if err := b.do(ctx, http.MethodDelete, m.path, url.Values{"purge": {"1"}}); err != nil {
		return fmt.Errorf("could not delete the machine: %w", err)
	}
	return nil
}

// retryWhileLocked repeats a change that Proxmox refuses since something else holds the machine's lock.
// After a machine's power is off, Proxmox cleans up. If the machine has started again by then,
// the cleanup keeps the lock for 30 seconds, and no task names it.
func (b *backend) retryWhileLocked(ctx context.Context, change func() error) error {
	for end := time.Now().Add(lockLimit); ; {
		err := change()
		if err == nil || !strings.Contains(err.Error(), "can't lock file") || time.Now().After(end) {
			return err
		}
		b.log.Info("waits for the lock of the machine")
		if err := b.pause(ctx); err != nil {
			return err
		}
	}
}

// do makes a call that starts a task, and waits for the task.
func (b *backend) do(ctx context.Context, method, path string, params url.Values) error {
	return b.retryWhileLocked(ctx, func() error { return b.try(ctx, method, path, params) })
}

func (b *backend) try(ctx context.Context, method, path string, params url.Values) error {
	var task string
	if err := b.call(ctx, method, path, params, &task); err != nil {
		return err
	}
	node, _, _ := strings.Cut(strings.TrimPrefix(path, "/nodes/"), "/")
	result, err := b.wait(ctx, node, task)
	if err != nil {
		return err
	}
	if result != "OK" && !strings.HasPrefix(result, "WARNINGS") {
		return fmt.Errorf("the task on Proxmox failed: %s", result)
	}
	return nil
}

// wait returns how the task ended.
func (b *backend) wait(ctx context.Context, node, task string) (string, error) {
	for {
		var now struct{ Status, ExitStatus string }
		if err := b.call(ctx, http.MethodGet, fmt.Sprintf("/nodes/%s/tasks/%s/status", node, url.PathEscape(task)), nil, &now); err != nil {
			return "", err
		}
		if now.Status == "stopped" {
			return now.ExitStatus, nil
		}
		if err := b.pause(ctx); err != nil {
			return "", err
		}
	}
}

// An earlier run of this program can leave tasks of a machine behind. settle waits for them, however they end.
// Without the permission Sys.Audit, Proxmox shows only the tasks that the same token has started.
func (b *backend) settle(ctx context.Context, node string, vmid int, kind string) error {
	filter := url.Values{"source": {"active"}, "vmid": {strconv.Itoa(vmid)}} // active are also some that have ended
	if kind != "" {
		filter.Set("typefilter", kind)
	}
	var tasks []struct{ UPID, Status string }
	if err := b.call(ctx, http.MethodGet, fmt.Sprintf("/nodes/%s/tasks", node), filter, &tasks); err != nil {
		return err
	}
	for _, task := range tasks {
		if task.Status != "RUNNING" {
			continue
		}
		b.log.Info("waits for a task that runs already", "task", task.UPID)
		if _, err := b.wait(ctx, node, task.UPID); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) pause(ctx context.Context) error {
	select {
	case <-time.After(poll):
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
