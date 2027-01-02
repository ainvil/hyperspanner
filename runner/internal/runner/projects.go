package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The server says which projects are on this machine. The runner fetches the person's repo, which has their scripts,
// runs personal/setup, and then clones the repos of each project and runs its setup.
// Later it updates them, and takes off a project that is to leave, as leaving.go shows (runner/docs/projects.md).

// setupMinute is the unit of the time limits of these scripts. The tests build the runner with a shorter one.
var setupMinute = "1m"

// setupMinutes is the limit for a script without one of its own.
const setupMinutes = 60

// projectsScope stands for a session's ID in the name of the scope in which these scripts and clones run, one at a time.
// No ID has a dot.
const projectsScope = "projects.setup"

// setupNeed keeps the machine awake.
var setupNeed = need{Kind: "script"}

// personal is the folder of the person's repo whose scripts run on every machine.
const personal = "personal"

func projectPath(name string) string { return "projects/" + name }

// day is the pause before the next automatic run after one that has failed, and the unit of the time between updates.
const day = 24 * time.Hour

// projects is what the connection to the server and the scripts tell each other.
type projects struct {
	changed chan struct{} // has a value after a new list

	mu      sync.Mutex // guards what follows
	server  savedServer
	list    wire.MachineProjects    // the last one of that server
	lists   int                     // counts the lists
	stop    context.CancelCauseFunc // ends what runs, or nil
	running string                  // the project that it is for, or empty
	leaving string                  // the step of its leaving that runs, as leavingKey names it
	due     bool                    // something is to run, so the machine stays awake
	state   wire.Setups             // how far the machine is
	of      savedServer             // the server whose list the state is for
	version int                     // counts the changes of state and the lists
}

var errNotHere = errors.New("the project is not on this machine any more")

// leavingKey differs for each step that a project takes on its way off the machine, and is empty if it does not leave now.
func leavingKey(l *wire.Leaving) string {
	if !l.Active() {
		return ""
	}
	return l.ID + " " + l.Step
}

// want takes up the list of a server. It ends what runs for a project that leaves, or that stays after all.
func (p *projects) want(s savedServer, list wire.MachineProjects) {
	p.mu.Lock()
	p.server, p.list = s, list
	p.lists++
	p.version++
	goesOn := slices.ContainsFunc(list.Projects, func(l wire.MachineProject) bool {
		return l.Name == p.running && leavingKey(l.Leaving) == p.leaving
	})
	if p.stop != nil && p.running != "" && !goesOn {
		p.stop(errNotHere)
	}
	p.mu.Unlock()
	signal(p.changed)
}

// begins says whether something can begin for a project. It cannot after a newer list than this one, which comes first.
func (p *projects) begins(project string, leaving *wire.Leaving, list int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lists != list {
		return false
	}
	p.running, p.leaving = project, leavingKey(leaving)
	return true
}

// report says how far the projects of the newest list are. The caller holds p.mu.
func (p *projects) report() wire.Setups {
	setups := wire.Setups{Machine: p.state.Machine, Projects: map[string]wire.Setup{}}
	for _, project := range p.list.Projects {
		state, ok := p.state.Projects[project.Name]
		if !ok {
			state.State = wire.SetupWaits
		}
		setups.Projects[project.Name] = state
	}
	return setups
}

// end ends what runs. It begins anew once it can.
func (p *projects) end(why error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		p.stop(why)
	}
}

// keepSetUp runs the scripts of the machine and its projects once they are due.
// It goes on without the connection to the server.
func (r *Runner) keepSetUp() {
	logError(r.stopScope(projectsScope)) // an earlier runner can have left it behind
	s := &setup{r: r, left: map[string]*wire.Left{}}
	s.load()
	look := time.NewTicker(time.Second) // not a timer for the next run, which would stand still while the machine is suspended
	for {
		select {
		case <-r.projects.changed:
		case <-look.C:
		}
		for s.runNext() {
		}
	}
}

// setup is how far this machine is set up. Only keepSetUp uses it.
type setup struct {
	r      *Runner
	server savedServer
	list   wire.MachineProjects
	lists  int // the number of this list

	path string     // the folder in the person's repo for which something runs, or empty
	now  wire.Setup // what runs there

	// The last fetch has failed with this error. Further tries do not keep the machine awake, since they can go on for good.
	unfetched error
	wait      time.Duration // the pause after the next failure
	again     time.Time     // when it tries again

	// Both are by the paths of the folders in the person's repo.
	kept map[string]*keptSetup // a folder for which nothing has run yet has none
	left map[string]*wire.Left // how the last step on a project's way off the machine has ended
}

// keptSetup is what the runner remembers about the scripts of a folder.
type keptSetup struct {
	// Folder and Shared are the hashes in Git with which setup has worked last.
	// They are empty from its start until its end, since one that was cut off can have changed anything, and after teardown.
	Folder string `json:"folder,omitempty"`
	Shared string `json:"shared,omitempty"`

	Ran      time.Time  `json:"ran,omitzero"`       // the end of the last setup or update that worked
	Failed   *failedRun `json:"failed,omitempty"`   // the last run, if it has failed
	Asked    string     `json:"asked,omitempty"`    // the last request of the person's that is done
	Waits    time.Time  `json:"waits,omitzero"`     // since when an automatic run waits for the agents
	TornDown bool       `json:"tornDown,omitempty"` // teardown has worked, and setup has not run since
}

type failedRun struct {
	Attempt string     `json:"attempt"` // what it depended on
	At      time.Time  `json:"at"`
	Setup   wire.Setup `json:"setup"`
}

func (s *setup) keptPath() string { return filepath.Join(s.r.StateDir, "setups", "kept.json") }

func (s *setup) load() {
	b, err := os.ReadFile(s.keptPath())
	if err == nil {
		err = json.Unmarshal(b, &s.kept)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("could not read what is set up, and does it again: %v", err)
		s.kept = nil
	}
	maps.DeleteFunc(s.kept, func(_ string, k *keptSetup) bool { return k == nil })
	if s.kept == nil {
		s.kept = map[string]*keptSetup{}
	}
	for _, k := range s.kept {
		// A clone can have failed without a fault in the person's repo, as without the internet, so that no change would follow.
		if k.Failed != nil && k.Failed.Setup.Step == wire.StepClone {
			k.Failed = nil
		}
	}
}

func (s *setup) save() error {
	b, err := json.MarshalIndent(s.kept, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(s.keptPath(), append(b, '\n'))
}

// of returns what the runner remembers about a folder. Without anything, all of it is empty.
func (s *setup) of(path string) keptSetup {
	if k := s.kept[path]; k != nil {
		return *k
	}
	return keptSetup{}
}

// change changes that, and writes it down.
func (s *setup) change(path string, f func(*keptSetup)) error {
	if s.kept[path] == nil {
		s.kept[path] = &keptSetup{}
	}
	f(s.kept[path])
	return s.save()
}

// job is something that the runner can do for a folder in the person's repo.
type job struct {
	path string
	wire.ScriptFolder
	project *wire.MachineProject // nil for personal/
	attempt string               // what a run depends on. After a change of it, one that has failed is tried again
}

func (s *setup) jobOf(p *wire.MachineProject) job {
	if p == nil {
		return job{personal, s.list.Personal, nil, s.list.Personal.Folder}
	}
	// A change in personal/ can have brought what the project lacked, once it has reached the machine.
	return job{projectPath(p.Name), p.ScriptFolder, p, p.Folder + " " + s.of(personal).Folder}
}

// leaves says whether the job is a step on the project's way off the machine.
func (j job) leaves() bool { return j.project != nil && j.project.Leaving.Active() }

// tearsDown says whether the script teardown still has to run. It has nothing to take back if no script has run for the project.
func (s *setup) tearsDown(j job) bool {
	l := j.project.Leaving
	k := s.kept[j.path]
	return l.Step == wire.LeavingTeardown && !l.Skip && k != nil && !k.TornDown
}

// When a run is due.
const (
	notDue    = iota
	dueByPlan // once no agent on the machine works
	dueNow
)

// dueAt says whether setup or update has to run for a folder.
func (k keptSetup) dueAt(now time.Time, j job) int {
	switch {
	case j.Folder == "": // the person has no personal/
		return notDue
	case k.Folder == "" && k.Failed == nil: // the first one on this machine, or one that was cut off
		return dueNow
	case j.Asked != "" && j.Asked != k.Asked:
		return dueNow
	case j.Every == 0:
		return notDue
	case k.Failed != nil:
		if k.Failed.Attempt != j.attempt || !now.Before(k.Failed.At.Add(day)) {
			return dueByPlan
		}
	case k.Folder != j.Folder || !now.Before(k.Ran.Add(time.Duration(j.Every)*day)):
		return dueByPlan
	}
	return notDue
}

// next returns what the runner can do now, or nil. It is due also if there is something that waits for the agents or for the server.
func (s *setup) next(now time.Time, agentsWork func() bool) (next *job, due bool) {
	agentsWork = sync.OnceValue(agentsWork) // it reads files
	canFetch := s.unfetched == nil || !now.Before(s.again)
	fetches, changed := false, false
	offer := func(j job, needsRepo bool) {
		fetches = fetches || needsRepo
		if needsRepo && !canFetch {
			return
		}
		if !needsRepo || s.unfetched == nil {
			due = true
		}
		if next == nil {
			next = &j
		}
	}
	for i := range s.list.Projects {
		if j := s.jobOf(&s.list.Projects[i]); j.leaves() {
			if left := s.left[j.path]; left != nil && left.ID == j.project.Leaving.ID && left.Step == j.project.Leaving.Step {
				due = true // the server has yet to say how it goes on
				continue
			}
			offer(j, s.tearsDown(j))
		}
	}
	scripts := func(j job, can bool) {
		k, when := s.of(j.path), notDue
		if can {
			when = k.dueAt(now, j)
		}
		waits := when == dueByPlan && agentsWork()
		if waits {
			due = true
		} else if when != notDue {
			offer(j, true)
		}
		if waits == k.Waits.IsZero() {
			since := time.Time{}
			if waits {
				since = now
			}
			s.kept[j.path].Waits, changed = since, true // nothing is due by plan before the first run
		}
	}
	scripts(s.jobOf(nil), true)
	ready := s.list.Personal.Folder == "" || s.of(personal).Folder != ""
	for i := range s.list.Projects {
		j := s.jobOf(&s.list.Projects[i])
		l := j.project.Leaving
		// While the server asks the person, the project goes on. After teardown, it is set up again only if it stays.
		scripts(j, ready && (l == nil || l.Step == wire.LeavingAsks && s.of(j.path).Folder != ""))
	}
	if !fetches {
		s.unfetched = nil
	}
	if changed {
		logError(s.save())
	}
	return next, due
}

// agentsWork says whether an agent on this machine works, by what the hosts have written down.
func (r *Runner) agentsWork() bool {
	return slices.ContainsFunc(r.allSessions(), func(s session) bool {
		if s.archived() {
			return false
		}
		h, running := r.readHost(s.ID)
		// The host of an old runner does not say it.
		return running && (h.Works == nil || *h.Works || h.Subagents > 0)
	})
}

// runNext does what is next. It returns false if there is nothing to do for now.
func (s *setup) runNext() bool {
	p := &s.r.projects
	p.mu.Lock()
	isNew := s.lists != p.lists
	s.server, s.list, s.lists = p.server, p.list, p.lists
	if s.list.Main == "" { // the server has not said anything yet, or the person has no repo
		p.due = false
		p.mu.Unlock()
		return false
	}
	p.mu.Unlock()
	if isNew {
		s.unfetched = nil
		s.forgetOthers()
		s.makeFolders()
	}
	j, due := s.next(time.Now(), s.r.agentsWork)
	p.mu.Lock()
	p.due = due
	p.mu.Unlock()
	s.publish()
	if j == nil {
		return false
	}
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	p.mu.Lock()
	p.stop, p.running, p.leaving = stop, "", ""
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.stop = nil
		p.mu.Unlock()
		s.path = ""
	}()

	var done func()
	var err error
	if s.unfetched == nil {
		if done, err = s.r.begin(setupNeed); err != nil {
			return false
		}
		defer done()
	}
	if !j.leaves() || s.tearsDown(*j) {
		if err = s.fetch(ctx); ctx.Err() != nil {
			return true
		}
		if err != nil && j.leaves() {
			s.leftWith(*j, nil, fmt.Errorf("could not fetch your repo, which has the script teardown: %w", err))
			return true
		}
		if err != nil {
			if s.unfetched == nil {
				s.wait = retryFirst
				log.Printf("could not fetch the person's repo, and tries again: %v", err)
			}
			s.unfetched, s.again = err, time.Now().Add(s.wait)
			s.wait = min(2*s.wait, time.Minute)
			return true
		}
		if s.unfetched != nil {
			if done, err = s.r.begin(setupNeed); err != nil {
				return false
			}
			defer done()
			s.unfetched = nil
		}
	}
	if j.project != nil && !p.begins(j.project.Name, j.project.Leaving, s.lists) {
		return true
	}
	if j.leaves() {
		s.leave(ctx, *j)
	} else {
		s.runScripts(ctx, *j)
	}
	return true
}

// forgetOthers forgets the projects that are not on this machine any more, so that one that comes back is set up again.
func (s *setup) forgetOthers() {
	stay := map[string]bool{personal: s.list.Personal.Folder != ""}
	for _, p := range s.list.Projects {
		stay[projectPath(p.Name)] = true
	}
	maps.DeleteFunc(s.left, func(path string, _ *wire.Left) bool { return !stay[path] })
	count := len(s.kept)
	maps.DeleteFunc(s.kept, func(path string, _ *keptSetup) bool { return !stay[path] })
	if len(s.kept) != count {
		logError(s.save())
	}
}

// state is how a folder stands.
func (s *setup) state(j job) wire.Setup {
	k := s.of(j.path)
	now := wire.Setup{State: wire.SetupWaits}
	switch {
	case s.path == j.path:
		now = s.now
	case j.project == nil && s.unfetched != nil:
		now = failedStep(wire.StepFetch, s.unfetched)
	case k.Failed != nil:
		now = k.Failed.Setup
	case k.Folder != "" || j.Folder == "":
		now.State = wire.SetupDone
	}
	now.Folder, now.Shared, now.Asked = k.Folder, k.Shared, &k.Asked
	if !k.Ran.IsZero() {
		now.Ran = &k.Ran
	}
	if !k.Waits.IsZero() {
		now.WaitsSince = &k.Waits
	}
	if j.leaves() {
		now.Left = s.left[j.path]
	}
	return now
}

func failedStep(step string, err error) wire.Setup {
	return wire.Setup{State: wire.SetupFailed, Step: step, Error: wire.ErrorText(err)}
}

// publish has the server told how everything stands, if that has changed.
func (s *setup) publish() {
	now := wire.Setups{Machine: s.state(s.jobOf(nil)), Projects: map[string]wire.Setup{}}
	for i, project := range s.list.Projects {
		now.Projects[project.Name] = s.state(s.jobOf(&s.list.Projects[i]))
	}
	p := &s.r.projects
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.of != s.server || !reflect.DeepEqual(p.state, now) {
		p.state, p.of = now, s.server
		p.version++
	}
}

// runs tells the server which step runs for a folder.
func (s *setup) runs(path, step string) {
	s.path, s.now = path, wire.Setup{State: wire.SetupRuns, Step: step}
	s.publish()
}

type step struct {
	name string
	do   func() error
}

// runScripts runs setup for a folder, or update if nothing has changed since setup has worked last.
func (s *setup) runScripts(ctx context.Context, j job) {
	script := func(name string) step {
		return step{name, func() error { return s.script(ctx, j, name) }}
	}
	k := s.of(j.path)
	steps := []step{script(wire.StepUpdate)}
	updates := k.Folder == j.Folder && k.Shared == s.list.Shared && s.hasScript(j.path, wire.StepUpdate)
	if !updates {
		steps = []step{script(wire.StepSetup)}
		if j.project != nil {
			steps = []step{{wire.StepClone, func() error { return s.clone(ctx, *j.project) }}, steps[0]}
		}
	}
	// A request that was cut off is not done.
	err := s.change(j.path, func(k *keptSetup) {
		k.Waits = time.Time{}
		if !updates {
			*k = keptSetup{Ran: k.Ran, Asked: k.Asked}
		}
	})
	at := steps[0].name
	for _, step := range steps {
		if err != nil {
			break
		}
		at = step.name
		s.runs(j.path, at)
		err = step.do()
		if ctx.Err() != nil {
			return
		}
	}
	if err == nil {
		err = s.change(j.path, func(k *keptSetup) {
			*k = keptSetup{Folder: j.Folder, Shared: s.list.Shared, Ran: time.Now().UTC(), Asked: j.Asked}
		})
	}
	if err != nil {
		log.Printf("%s: its %s has failed", j.path, at) // without the output, which can have a secret
		logError(s.change(j.path, func(k *keptSetup) {
			if !updates {
				k.Folder, k.Shared = "", ""
			}
			k.Asked, k.Failed = j.Asked, &failedRun{j.attempt, time.Now().UTC(), failedStep(at, err)}
		}))
		return
	}
	log.Printf("%s: its %s has worked", j.path, at)
}

// repoDir is the runner's own clone of the person's repo. It is at the commit of main that the setup is for.
func (r *Runner) repoDir() string { return filepath.Join(r.StateDir, "repo") }

// fetch brings the clone to main.
func (s *setup) fetch(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, gitTimeout, errGitTimeout)
	defer cancel()
	env, err := loginEnv()
	if err != nil {
		return err
	}
	dir := s.r.repoDir()
	// With these, git never takes a repo above the folder for it, such as one of the home folder.
	in := func(dir string) gitIn {
		return gitIn{ctx, append(slices.Clone(env), "GIT_DIR="+filepath.Join(dir, ".git"), "GIT_WORK_TREE="+dir), dir}
	}
	g := in(dir)
	if err = s.toMain(g); err != nil && ctx.Err() == nil {
		// A power cut can have damaged it, or the server cannot be reached. So the clone stays until there is a new one.
		if err = s.fetchAnew(in(dir+newClone), dir); err == nil {
			log.Print("made the clone of the person's repo again")
		}
	}
	return err
}

// newClone is at the end of the name of a clone that is to replace the other one.
const newClone = ".new"

func (s *setup) fetchAnew(g gitIn, dir string) error {
	defer removeAll(g.folder)
	if err := removeAll(g.folder); err != nil { // of a runner that was cut off
		return err
	}
	if err := s.toMain(g); err != nil {
		return err
	}
	if err := removeAll(dir); err != nil {
		return err
	}
	return os.Rename(g.folder, dir)
}

func (s *setup) toMain(g gitIn) error {
	if err := os.MkdirAll(g.folder, 0o700); err != nil {
		return err
	}
	if head, err := g.run("rev-parse", "HEAD"); err != nil || strings.TrimSpace(head) != s.list.Main {
		if s.unfetched == nil { // else it tries again, and the person can read why it has failed
			s.runs(personal, wire.StepFetch)
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if _, err := g.run("init", "--quiet"); err != nil {
			return err
		}
		helper := "!" + shellQuote(self) + " credential --state-dir " + shellQuote(s.r.StateDir)
		// The list can name an older commit than the server has by now, which the newer one then contains.
		if _, err := g.run("-c", "credential.helper=", "-c", "credential.helper="+helper,
			"fetch", "--quiet", "--no-tags", s.server.Address+"/repo.git", "refs/heads/main"); err != nil {
			return err
		}
	}
	// Also if it is there already: a script can have changed a file.
	_, err := g.run("checkout", "--quiet", "--force", "--detach", s.list.Main)
	return err
}

func shellQuote(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// hasScript says whether a folder in the person's repo has a script with this name, also if that cannot run.
func (s *setup) hasScript(path, name string) bool {
	_, err := os.Lstat(filepath.Join(s.r.repoDir(), filepath.FromSlash(path), name))
	return err == nil
}

// script runs a script of a folder in the person's repo, if it has one.
func (s *setup) script(ctx context.Context, j job, name string) error {
	if !s.hasScript(j.path, name) {
		return nil
	}
	in := j.path + "/" + name
	folder := filepath.Join(s.r.repoDir(), filepath.FromSlash(j.path))
	script := filepath.Join(folder, name)
	info, err := os.Stat(script)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s in your repo is a link to a file that does not exist", in)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s in your repo is not a program: make it executable with git update-index --chmod=+x %s", in, in)
	}
	// Anew for each script, since personal/setup can have changed it.
	env, err := loginEnv()
	if err != nil {
		return err
	}
	minutes := 0
	if p := j.project; p != nil {
		dir, err := projectDir(p.Name)
		if err != nil {
			return err
		}
		minutes, env = p.Timeout, append(env, "HYPERSPANNER_PROJECT="+p.Name, "HYPERSPANNER_PROJECT_DIR="+dir)
	}
	return s.command(ctx, j.path, name, minutes, folder, env, "the script "+in, script)
}

// command runs a script or a clone. Its output goes to a file for this step.
func (s *setup) command(ctx context.Context, path, step string, minutes int, folder string, env []string, what string, command ...string) error {
	minute, err := time.ParseDuration(setupMinute)
	if err != nil {
		panic(err) // a wrong build
	}
	if minutes == 0 {
		minutes = setupMinutes
	}
	return s.r.runInLimit(ctx, projectsScope, time.Duration(minutes)*minute, s.r.setupOutput(path, step), folder, env, what, command...)
}

// setupOutput is the file with the output of a step's last run for a folder in the person's repo.
func (r *Runner) setupOutput(path, step string) string {
	return filepath.Join(r.StateDir, "setups", filepath.FromSlash(path)+"."+step+".out")
}

// sendOutput sends the end of the output that the server has asked for with this ID: that of the step that has begun last
// for a project, or for personal/ if there is no name of one.
func (r *Runner) sendOutput(ctx context.Context, s savedServer, id, project string) {
	path := personal
	if project != "" {
		path = projectPath(project)
	}
	last, began := "", time.Time{}
	if r.projects.has(project) {
		for _, step := range []string{wire.StepClone, wire.StepSetup, wire.StepUpdate, wire.StepTeardown} {
			if info, err := os.Stat(r.setupOutput(path, step)); err == nil && !info.ModTime().Before(began) {
				last, began = step, info.ModTime()
			}
		}
	}
	var text []byte
	if last != "" {
		text = fileEnd(r.setupOutput(path, last), wire.MaxLogBytes)
	}
	putText(ctx, s, "/api/runner/logs/"+url.PathEscape(id)+"?step="+last, text)
}

// has says whether the project is on this machine. An empty name stands for personal/.
func (p *projects) has(project string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return project == "" || slices.ContainsFunc(p.list.Projects, func(l wire.MachineProject) bool { return l.Name == project })
}

// makeFolders makes the folder of each project, so that a session can start there although a step before the clones has failed.
func (s *setup) makeFolders() {
	for _, p := range s.list.Projects {
		if p.Leaving != nil {
			continue
		}
		dir, err := projectDir(p.Name)
		if err == nil {
			err = os.MkdirAll(dir, 0o755)
		}
		logError(err)
	}
}

// projectDir is the folder that holds the clones of a project's repos.
func projectDir(name string) (string, error) {
	dir, err := projectsDir()
	return filepath.Join(dir, name), err
}

// projectsDir is the folder ~/projects, which holds those of the projects.
func projectsDir() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "projects"), err
}

// A clone gets its name only once it is complete. No project has a name that begins with a dot.
const cloning = ".cloning-"

// clone clones the repos of a project that have no folder yet. It never changes a folder that is there.
func (s *setup) clone(ctx context.Context, p wire.MachineProject) error {
	dir, err := projectDir(p.Name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return fmt.Errorf("the folder %s is a repo itself, but the project needs it for the clones of its repos: move it away", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, address := range p.Repos {
		name, err := wire.RepoFolder(address)
		if err != nil {
			return fmt.Errorf("an address in project.json %w", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := s.cloneOne(ctx, p, address, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (s *setup) cloneOne(ctx context.Context, p wire.MachineProject, address, to string) error {
	env, err := loginEnv()
	if err != nil {
		return err
	}
	dir := filepath.Dir(to)
	part := filepath.Join(filepath.Dir(dir), cloning+p.Name)
	if err := removeAll(part); err != nil { // of a runner that was cut off
		return err
	}
	defer removeAll(part)
	err = s.command(ctx, projectPath(p.Name), "clone", p.Timeout, dir, append(env, "GIT_TERMINAL_PROMPT=0"),
		"the clone of "+address, "env", "git", "clone", "--", address, part)
	if err != nil {
		return fmt.Errorf("%w\nIf the repo is private, %s/setup has to give Git on this machine a login for it", err, personal)
	}
	return os.Rename(part, to)
}

// ownClone returns a function that says whether a folder is a clone of the runner's own, which has nothing to lose.
// The home folder has no symbolic links in its path.
func (r *Runner) ownClone(home string) func(path string) bool {
	repo := r.repoDir()
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	return func(path string) bool {
		return path == repo || path == repo+newClone || strings.HasPrefix(path, filepath.Join(home, "projects", cloning))
	}
}

// sendSetups tells the server how far the setup is, now and after each change, until ctx ends.
func (r *Runner) sendSetups(ctx context.Context, s savedServer) {
	p := &r.projects
	keepSending(ctx, "how far the setup is", func(sent int) (int, error) {
		p.mu.Lock()
		version, setups, of := p.version, p.report(), p.of
		p.mu.Unlock()
		if version == sent || of != s {
			return sent, nil
		}
		body, err := json.Marshal(setups)
		if err != nil {
			return version, err
		}
		return version, putBody(ctx, s, "/api/runner/setups", body)
	})
}
