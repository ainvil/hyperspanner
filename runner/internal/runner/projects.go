package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The server says which projects are on this machine. The runner fetches the person's repo, which has their scripts,
// runs personal/setup, and then clones the repos of each project and runs its setup (runner/docs/projects.md).

// setupMinute is the unit of the time limits of these scripts. The tests build the runner with a shorter one.
var setupMinute = "1m"

// setupMinutes is the limit for a script without one of its own.
const setupMinutes = 60

// projectsScope stands for a session's ID in the name of the scope in which these scripts and clones run, one at a time.
// No ID has a dot.
const projectsScope = "projects.setup"

// setupNeed keeps the machine awake.
var setupNeed = need{Kind: "script"}

// personal is the folder of the person's repo whose setup runs on every machine.
const personal = "personal"

func projectPath(name string) string { return "projects/" + name }

// projects is what the connection to the server and the setup tell each other.
type projects struct {
	changed chan struct{} // has a value after a new list

	mu      sync.Mutex // guards what follows
	server  savedServer
	list    wire.MachineProjects    // the last one of that server
	stop    context.CancelCauseFunc // ends the setup that runs, or nil
	state   wire.Setups             // how far the setup is
	of      savedServer             // the server whose list the state is for
	version int                     // counts the changes of state
}

// want takes up the list of a server.
func (p *projects) want(s savedServer, list wire.MachineProjects) {
	p.mu.Lock()
	p.server, p.list = s, list
	p.mu.Unlock()
	signal(p.changed)
}

// end ends the setup that runs. It begins anew once it can.
func (p *projects) end(why error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		p.stop(why)
	}
}

// keepSetUp sets up this machine after each new list of the server.
// A setup goes on without the connection to the server, and tries again what could not begin.
func (r *Runner) keepSetUp() {
	p := &r.projects
	logError(r.stopScope(projectsScope)) // an earlier runner can have left it behind
	s := &setup{r: r, done: map[string]string{}, failed: map[string]failedSetup{}}
	if b, err := os.ReadFile(s.donePath()); err == nil {
		err = json.Unmarshal(b, &s.done)
		logError(err)
	} else if !errors.Is(err, fs.ErrNotExist) {
		log.Printf("could not read what is set up, and does it again: %v", err)
	}
	wait := retryFirst
	var again <-chan time.Time
	for {
		select {
		case <-p.changed:
		case <-again:
		}
		again = nil
		ctx, stop := context.WithCancelCause(context.Background())
		p.mu.Lock()
		s.server, s.list, p.stop = p.server, p.list, stop
		p.mu.Unlock()
		if s.list.Main == "" {
			continue // the person has no repo yet
		}
		done, err := r.begin(setupNeed)
		if err == nil {
			err = s.run(ctx)
			done()
		}
		stop(nil)
		if err == nil {
			wait = retryFirst
			continue
		}
		again = time.After(wait)
		wait = min(2*wait, time.Minute)
	}
}

// setup is how far this machine is set up. Only keepSetUp uses it.
type setup struct {
	r      *Runner
	server savedServer
	list   wire.MachineProjects
	state  wire.Setups
	// By the path of a folder in the person's repo: its hash in Git when its setup worked last.
	// It is missing from the start of a setup until that has worked, since one that was cut off can have changed anything.
	done map[string]string
	// The setups that have failed since the runner's start. Each is tried again only once something has changed.
	failed map[string]failedSetup
}

type failedSetup struct {
	attempt string // what it depended on
	setup   wire.Setup
}

func (s *setup) donePath() string { return filepath.Join(s.r.StateDir, "setups", "done.json") }

func (s *setup) saveDone() error {
	b, err := json.Marshal(s.done)
	if err != nil {
		return err
	}
	return writeFile(s.donePath(), append(b, '\n'))
}

// run sets up what is not set up yet. It returns an error only if it has to run again without a change.
func (s *setup) run(ctx context.Context) error {
	s.forgetOthers()
	folders, err := s.fetch(ctx)
	if ctx.Err() != nil {
		s.note(personal, s.before(personal))
		return context.Cause(ctx)
	}
	if err != nil {
		if text := wire.ErrorText(err); s.state.Machine.Error != text {
			log.Printf("could not fetch the person's repo, and tries again: %v", err)
		}
		s.note(personal, failedStep(wire.StepFetch, err))
		return err
	}

	// A project whose setup has failed is also tried again after a change in personal/, which can have brought what it lacked.
	attempts := map[string]string{personal: folders[personal]}
	s.note(personal, s.known(personal, folders[personal], folders[personal]))
	for _, p := range s.list.Projects {
		path := projectPath(p.Name)
		attempts[path] = folders[path] + " " + folders[personal]
		s.note(path, s.known(path, folders[path], attempts[path]))
	}
	if s.state.Machine.State == wire.SetupWaits {
		s.setUp(ctx, personal, folders[personal], attempts[personal], []step{{wire.StepSetup, func() error {
			return s.script(ctx, personal, 0)
		}}})
	}
	if s.state.Machine.State != wire.SetupDone {
		return context.Cause(ctx)
	}
	for _, p := range s.list.Projects {
		path := projectPath(p.Name)
		if s.state.Projects[p.Name].State != wire.SetupWaits || ctx.Err() != nil {
			continue
		}
		s.setUp(ctx, path, folders[path], attempts[path], []step{
			{wire.StepClone, func() error { return s.clone(ctx, p) }},
			{wire.StepSetup, func() error {
				dir, err := projectDir(p.Name)
				if err != nil {
					return err
				}
				return s.script(ctx, path, p.Timeout, "HYPERSPANNER_PROJECT="+p.Name, "HYPERSPANNER_PROJECT_DIR="+dir)
			}},
		})
	}
	return context.Cause(ctx)
}

// forgetOthers forgets the projects that are not on this machine any more, so that one that comes back is set up again.
func (s *setup) forgetOthers() {
	stay := map[string]bool{personal: true}
	before := s.state.Projects
	s.state.Projects = map[string]wire.Setup{}
	for _, p := range s.list.Projects {
		path := projectPath(p.Name)
		stay[path] = true
		s.state.Projects[p.Name] = s.before(path)
		if known, ok := before[p.Name]; ok {
			s.state.Projects[p.Name] = known
		}
	}
	if s.state.Machine.State == "" {
		s.state.Machine = s.before(personal)
	}
	count := len(s.done)
	maps.DeleteFunc(s.done, func(path, _ string) bool { return !stay[path] })
	maps.DeleteFunc(s.failed, func(path string, _ failedSetup) bool { return !stay[path] })
	if len(s.done) != count {
		logError(s.saveDone())
	}
	s.publish()
}

// before is how a setup stands as long as nobody has looked for changes.
func (s *setup) before(path string) wire.Setup {
	if s.done[path] != "" {
		return wire.Setup{State: wire.SetupDone}
	}
	return wire.Setup{State: wire.SetupWaits}
}

// known is how the setup of a folder with this hash stands. The hash is empty if there is no such folder.
func (s *setup) known(path, hash, attempt string) wire.Setup {
	if hash == "" || s.done[path] == hash {
		return wire.Setup{State: wire.SetupDone}
	}
	if f, ok := s.failed[path]; ok && f.attempt == attempt {
		return f.setup
	}
	return wire.Setup{State: wire.SetupWaits}
}

func failedStep(step string, err error) wire.Setup {
	return wire.Setup{State: wire.SetupFailed, Step: step, Error: wire.ErrorText(err)}
}

// note tells the server how the setup of a folder stands.
func (s *setup) note(path string, now wire.Setup) {
	if path == personal {
		s.state.Machine = now
	} else {
		s.state.Projects[strings.TrimPrefix(path, projectPath(""))] = now
	}
	s.publish()
}

func (s *setup) publish() {
	p := &s.r.projects
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state, p.of = wire.Setups{Machine: s.state.Machine, Projects: maps.Clone(s.state.Projects)}, s.server
	p.version++
}

type step struct {
	name string
	do   func() error
}

// setUp takes the steps, and ends with the first one that fails.
func (s *setup) setUp(ctx context.Context, path, hash, attempt string, steps []step) {
	delete(s.done, path)
	delete(s.failed, path)
	for _, step := range steps {
		s.note(path, wire.Setup{State: wire.SetupRuns, Step: step.name})
		err := s.saveDone()
		if err == nil {
			err = step.do()
		}
		if ctx.Err() != nil {
			s.note(path, s.before(path))
			return
		}
		if err != nil {
			s.fails(path, attempt, step.name, err)
			return
		}
	}
	s.done[path] = hash
	if err := s.saveDone(); err != nil {
		delete(s.done, path)
		s.fails(path, attempt, wire.StepSetup, err)
		return
	}
	log.Printf("%s is set up", path)
	s.note(path, wire.Setup{State: wire.SetupDone})
}

func (s *setup) fails(path, attempt, step string, err error) {
	log.Printf("%s is not set up: its %s has failed", path, step) // without the output, which can have a secret
	s.failed[path] = failedSetup{attempt, failedStep(step, err)}
	s.note(path, s.failed[path].setup)
}

// repoDir is the runner's own clone of the person's repo. It is at the commit of main that the setup is for.
func (r *Runner) repoDir() string { return filepath.Join(r.StateDir, "repo") }

// fetch brings the clone to main, and returns the hashes of personal/ and of the folders of the projects by their paths.
func (s *setup) fetch(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, gitTimeout, errGitTimeout)
	defer cancel()
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	dir := s.r.repoDir()
	// With these, git never takes a repo above the folder for it, such as one of the home folder.
	g := gitIn{ctx, append(env, "GIT_DIR="+filepath.Join(dir, ".git"), "GIT_WORK_TREE="+dir), dir}
	if err = s.toMain(g); err != nil && ctx.Err() == nil {
		// A power cut can have damaged it, and it has nothing that the server lacks.
		if err = removeAll(dir); err == nil {
			err = s.toMain(g)
		}
	}
	if err != nil {
		return nil, err
	}
	list, err := g.run("ls-tree", "-d", "-z", s.list.Main, personal, projectPath(""))
	folders := map[string]string{}
	for line := range strings.SplitSeq(list, "\x00") {
		about, path, _ := strings.Cut(line, "\t")
		if fields := strings.Fields(about); len(fields) == 3 {
			folders[path] = fields[2]
		}
	}
	return folders, err
}

func (s *setup) toMain(g gitIn) error {
	if err := os.MkdirAll(g.folder, 0o700); err != nil {
		return err
	}
	if head, err := g.run("rev-parse", "HEAD"); err != nil || strings.TrimSpace(head) != s.list.Main {
		if s.state.Machine.Step != wire.StepFetch { // else it tries again, and the person can read why it has failed
			s.note(personal, wire.Setup{State: wire.SetupRuns, Step: wire.StepFetch})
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

// script runs the script setup of a folder in the person's repo, if it has one.
func (s *setup) script(ctx context.Context, path string, minutes int, variables ...string) error {
	folder := filepath.Join(s.r.repoDir(), filepath.FromSlash(path))
	script := filepath.Join(folder, "setup")
	info, err := os.Stat(script)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s/setup in your repo is not a program: make it executable with git update-index --chmod=+x %s/setup", path, path)
	}
	// Anew for each script, since personal/setup can have changed it.
	env, err := loginEnv()
	if err != nil {
		return err
	}
	return s.command(ctx, path, "setup", minutes, folder, append(env, variables...), "the script "+path+"/setup", script)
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
	out := filepath.Join(s.r.StateDir, "setups", filepath.FromSlash(path)+"."+step+".out")
	return s.r.runInLimit(ctx, projectsScope, time.Duration(minutes)*minute, out, folder, env, what, command...)
}

// projectDir is the folder that holds the clones of a project's repos.
func projectDir(name string) (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "projects", name), err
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
		return path == repo || strings.HasPrefix(path, filepath.Join(home, "projects", cloning))
	}
}

// sendSetups tells the server how far the setup is, now and after each change, until ctx ends.
func (r *Runner) sendSetups(ctx context.Context, s savedServer) {
	sent, wait, problem := 0, listInterval, ""
	for {
		r.projects.mu.Lock()
		version, state, of := r.projects.version, r.projects.state, r.projects.of
		r.projects.mu.Unlock()
		if version != sent && of == s {
			err := putSetups(ctx, s, state)
			switch {
			case ctx.Err() != nil:
				return
			case err == nil:
				sent, wait, problem = version, listInterval, ""
			default:
				wait = min(2*wait, retryMost)
				if text := err.Error(); text != problem {
					log.Printf("could not tell the server how far the setup is, and tries again: %s", text)
					problem = text
				}
			}
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

func putSetups(ctx context.Context, s savedServer, state wire.Setups) error {
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	// Longer than the server takes for it, so that this request never ends after the next one.
	ctx, cancel := context.WithTimeout(ctx, wire.UploadTimeout+30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, "/api/runner/setups", "application/json", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	return nil
}
