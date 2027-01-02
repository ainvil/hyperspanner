package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// The samples of the guide for plugins, each from its own folder. The Playwright tests use their panels.

func sample(t *testing.T, name string) map[string]string {
	t.Helper()
	folder := filepath.Join("../../../app/docs/samples", name)
	entries, err := os.ReadDir(folder)
	check(t, err)
	files := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(folder, e.Name()))
		check(t, err)
		files[e.Name()] = string(b)
	}
	return files
}

// storeOf returns all that the store of a plugin has.
func (s *testServer) storeOf(plugin string) (text string) {
	s.t.Helper()
	check(s.t, s.db.QueryRow(context.Background(), `SELECT coalesce(string_agg(p::text, ' '), '') FROM plugin_store p WHERE plugin = $1`, plugin).Scan(&text))
	return text
}

// fakeNtfy is a service for messages to the phone.
type fakeNtfy struct {
	*httptest.Server
	mu   sync.Mutex
	down bool
	got  []string
}

func newFakeNtfy(t *testing.T) *fakeNtfy {
	n := &fakeNtfy{}
	n.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		var m struct{ Topic, Title, Message string }
		if n.down || r.Method != "POST" || r.URL.Path != "/" || r.Header.Get("Authorization") != "Bearer the-ntfy-token" ||
			json.NewDecoder(r.Body).Decode(&m) != nil || m.Topic != "my-agents" {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		n.got = append(n.got, m.Title+": "+m.Message)
	}))
	t.Cleanup(n.Close)
	return n
}

func (n *fakeNtfy) setDown(down bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.down = down
}

func (n *fakeNtfy) messages() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.got)
}

// answers has the person say yes to what a session asks.
func (b *box) answers(a testApp, session string) {
	b.t.Helper()
	l := a.lines(b.id)
	defer l.conn.Close()
	l.ask("attach", session, "")
	l.send(`{"session":"` + session + `","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"`+session+`"`, `"t":"snapshot"`)
	var chat struct {
		Questions []struct{ ID string }
	}
	j, err := os.ReadFile(filepath.Join(b.state, "chats", session+".json"))
	check(b.t, err)
	check(b.t, json.Unmarshal(j, &chat))
	if len(chat.Questions) != 1 {
		b.t.Fatalf("the session has %d questions", len(chat.Questions))
	}
	l.send(fmt.Sprintf(`{"session":%q,"rec":{"t":"req","id":"answer","op":"dialog_answer","dialog":%q,"confirmed":true}}`, session, chat.Questions[0].ID))
	l.until(`"session":"`+session+`"`, `"id":"answer"`, `"ok":true`)
}

// Nobody has an app open here: the tests only send requests.
func TestSampleForThePhone(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	b := app.newBox("box")
	ntfy := newFakeNtfy(t)
	host := newPluginHost(s, s.pluginHostToken("ada"), "NTFY_URL="+ntfy.URL+"/my-agents", "NTFY_TOKEN=the-ntfy-token")
	idle := func(session string) {
		t.Helper()
		eventually(t, 20*time.Second, "the run has ended", func() bool { return b.phase(session) == "idle" })
	}
	var want []string
	// gets waits for these messages, and then for one that should not come.
	gets := func(what string, messages ...string) {
		t.Helper()
		want = append(want, messages...)
		for deadline := time.Now().Add(20 * time.Second); len(ntfy.messages()) < len(want) && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(3 * time.Second)
		if got := ntfy.messages(); !slices.Equal(got, want) {
			t.Fatalf("%s: the phone has\n%q, want\n%q", what, got, want)
		}
	}
	const asks, done = "ask me asks: Delete it?", ": The agent is done."

	// What was there before the plugin is no news, apart from the question that waits.
	b.open(app, "old", "asks")
	b.says(app, "old", "an old run")
	idle("old")
	b.says(app, "asks", "ask me")
	knows := func(texts ...string) {
		t.Helper()
		eventually(t, 20*time.Second, "the server knows of it", func() bool {
			list := app.sessions(b.id).body
			return !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(list, text) })
		})
	}
	knows(`"finished":1`, `"asks":true`)
	p := app.installs(author, "/phone", sample(t, "phone"))
	gets("after the plugin was installed", asks)

	// The same question, after a restart of the plugin host.
	host.stop()
	host.start()
	gets("after a restart")
	b.answers(app, "asks")
	gets("after the answer", "ask me"+done)

	// It asks and ends while the plugin does not run.
	host.stop()
	b.open(app, "new")
	b.says(app, "new", "a short run")
	idle("new")
	b.says(app, "asks", "ask me")
	knows(`"asks":true`, `"title":"a short run"`, `"finished":1`)
	host.start()
	eventually(t, 20*time.Second, "both messages", func() bool { return len(ntfy.messages()) == 4 })
	got := ntfy.messages()[2:]
	slices.Sort(got)
	equal(t, fmt.Sprintf("%q", got), fmt.Sprintf("%q", []string{"a short run" + done, asks}))
	want = ntfy.messages()
	gets("after both")
	b.answers(app, "asks")
	gets("after the second answer", "ask me"+done)

	// The service does not work for a while. The next event has the plugin try again.
	ntfy.setDown(true)
	b.says(app, "asks", "ask me")
	eventually(t, 20*time.Second, "the message has failed", func() bool { return strings.Contains(app.serverLog(p), "ntfy refuses the message: 503") })
	ntfy.setDown(false)
	b.open(app, "another")
	gets("after the service is back", asks)

	// An archived session that comes back is not new, and neither are its runs.
	b.local(`"op":"archive","session":"old"`)
	b.local(`"op":"archive","session":"new"`)
	eventually(t, 20*time.Second, "the server knows of the archive", func() bool { return app.sessionList(b.id).find("new") == nil })
	b.local(`"op":"restore","session":"new"`)
	gets("after the archive")
	b.local(`"op":"open","session":"new"`)
	b.says(app, "new", "once more")
	gets("after a run of the restored session", "a short run"+done)

	if text := s.storeOf(p.ID) + app.serverLog(p) + host.log.String(); strings.Contains(text, "the-ntfy-token") || strings.Contains(text, "my-agents") {
		t.Errorf("the store or a log has the token or the topic:\n%s", text)
	}
}

func TestSampleForOpenBao(t *testing.T) {
	file := filepath.Join(t.TempDir(), "identity.pem")
	writeKey(t, file, 2048)
	s := newServerWith(t, "ada", map[string]string{"HYPERSPANNER_IDENTITY_KEY_FILE": file})
	bao := newOpenBao(t)
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()

	// A GitHub that only the secret opens.
	const secret = "the-secret-of-the-plugins"
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/shop/issues" || r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		w.Write([]byte(`[{"number":7,"title":"It is slow","html_url":"https://github.example.com/acme/shop/issues/7"}]`))
	}))
	defer github.Close()

	// The setup of the docs, where the address of OpenBao is also the receiver.
	setup := docBlocks(t, "sh", setsUp)
	identity := regexp.MustCompile(`the identity <code>([^<]+)</code>`).FindStringSubmatch(s.openPages("ada").open("/plugin-host").body)
	if identity == nil {
		t.Fatal("the page has no identity")
	}
	bao.sh(strings.ReplaceAll(setup[0], "https://hyperspanner.example.com", s.url))
	bao.sh(strings.NewReplacer("plugins:<ID>", identity[1], receiver, bao.url).Replace(setup[2]))
	bao.sh("bao kv put secret/plugins github=" + secret)

	host := newPluginHost(s, s.pluginHostToken("ada"), "BAO_ADDR="+bao.url+"/", "GITHUB_API_URL="+github.URL)
	list := app.followPlugins()
	p := app.installs(author, "/openbao", sample(t, "openbao"))
	serverPart(t, list, p.ID, wire.ProgramRuns)
	var answers []string
	says := func(problem string) {
		t.Helper()
		answer := app.callsPart(p, "check", "[]")
		answers = append(answers, answer)
		var got struct {
			Value struct {
				Secret  string
				Problem *string
				Checked time.Time
			}
		}
		check(t, json.Unmarshal([]byte(answer), &got))
		if got.Value.Problem == nil {
			got.Value.Problem = new(string)
		}
		equal(t, got.Value.Secret, "secret/data/plugins")
		equal(t, *got.Value.Problem, problem)
	}
	says("")

	// The sample with the issues says how to take its login from there.
	files := sample(t, "github-issues")
	files["openbao.ts"] = sample(t, "openbao")["openbao.ts"]
	line := regexp.MustCompile("`(return .*;)`").FindStringSubmatch(files["server.ts"])
	top := regexp.MustCompile("`(import .*;)`").FindStringSubmatch(files["server.ts"])
	if line == nil || top == nil || strings.Count(files["server.ts"], "return process.env.GITHUB_TOKEN;") != 1 {
		t.Fatal("the sample does not say what to write for a login from OpenBao")
	}
	files["server.ts"] = top[1] + "\n" + strings.Replace(files["server.ts"], "return process.env.GITHUB_TOKEN;", line[1], 1)
	issues := app.installs(author, "/issues", files)
	serverPart(t, list, issues.ID, wire.ProgramRuns)
	app.callsPart(issues, "save", `[{"repo":"acme/shop","machine":"m","folder":"~"}]`)
	shown := app.callsPart(issues, "show", "[]")
	if !strings.Contains(shown, `"title":"It is slow"`) {
		t.Errorf("the issues are %s", shown)
	}

	// What goes wrong shows, without what OpenBao has said.
	bao.sh("bao kv delete secret/plugins")
	says("OpenBao does not give out secret/data/plugins: 404")
	bao.sh("bao policy delete plugins")
	says("OpenBao does not give out secret/data/plugins: 403")
	bao.sh("bao delete auth/hyperspanner/role/plugins")
	says("OpenBao refuses the login: 400")
	bao.sh("bao auth disable hyperspanner")
	says("OpenBao refuses the login: 403")

	logs := s.log.String() + host.log.String() + app.serverLog(p) + app.serverLog(issues)
	for where, text := range map[string]string{"a log": logs, "the store": s.storeOf(p.ID) + s.storeOf(issues.ID), "an answer for the app": strings.Join(answers, "\n") + shown} {
		// A token of OpenBao, and one of the server.
		if strings.Contains(text, secret) || regexp.MustCompile(`\bs\.\w{20}|\bhvs\.|\beyJ`).MatchString(text) {
			t.Errorf("%s has the secret or a token:\n%s", where, text)
		}
	}
}

// oldWorktree is what the test for the cleaner has made.
type oldWorktree struct {
	path, repo, branch string
	work               bool // something would be lost
	detached           bool
	log                []string
}

// foundWorktree is one that the cleaner lists.
type foundWorktree struct {
	Path, Repo, Branch string
	Days               int
	Keep               *string
	Ignored            []string
}

type cleaner struct {
	t   *testing.T
	app testApp
	p   Plugin
	b   *box
}

func newCleaner(t *testing.T) cleaner {
	t.Helper()
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	b := app.newBox("box")
	p := app.link(author.id, "/old-worktrees")
	author.saves(p, sample(t, "old-worktrees"))
	equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)
	return cleaner{t, app, p, b}
}

// calls returns the error of a function of the machine part, and sets the value.
func (c cleaner) calls(value any, name string, args ...string) string {
	c.t.Helper()
	list, err := json.Marshal(append([]string{}, args...))
	check(c.t, err)
	var got struct {
		Value json.RawMessage
		Error string
	}
	answer := c.app.callsOn(c.p, c.b.id, name, string(list))
	if json.Unmarshal([]byte(answer), &got) != nil {
		c.t.Fatalf("the cleaner says %s", answer)
	}
	if got.Error == "" && value != nil {
		check(c.t, json.Unmarshal(got.Value, value))
	}
	return got.Error
}

func (c cleaner) finds() map[string]foundWorktree {
	c.t.Helper()
	var repos []string
	equal(c.t, c.calls(&repos, "repos"), "")
	byPath := map[string]foundWorktree{}
	for _, repo := range repos {
		var found []foundWorktree
		equal(c.t, c.calls(&found, "find", repo), "")
		for _, f := range found {
			equal(c.t, f.Repo, repo)
			byPath[f.Path] = f
		}
	}
	return byPath
}

// removes returns why the cleaner has not removed a worktree, or nothing if it has.
func (c cleaner) removes(repo, path string) string {
	c.t.Helper()
	why := c.calls(nil, "remove", repo, path)
	if gone := !exists(path); gone != (why == "") {
		c.t.Errorf("%s is gone: %v, but the cleaner says %q", path, gone, why)
	}
	return why
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// ages has a worktree look as if nobody had used it for this long.
func (c cleaner) ages(path string, age time.Duration) {
	c.t.Helper()
	own := c.b.git(path, "rev-parse", "--absolute-git-dir")
	then := time.Now().Add(-age)
	for _, file := range []string{path, own + "/HEAD", own + "/index", own + "/logs/HEAD"} {
		if exists(file) {
			check(c.t, os.Chtimes(file, then, then))
		}
	}
}

const (
	day   = 24 * time.Hour
	month = 30 * day
)

// repoIn makes a repo in ~/projects with a few files, which its remote has.
func (c cleaner) repoIn(folder string) (repo, remote string) {
	c.t.Helper()
	b := c.b
	repo = filepath.Join(filepath.Dir(b.state), "projects", folder)
	remote = filepath.Join(c.t.TempDir(), "remote.git")
	check(c.t, os.MkdirAll(repo, 0o700))
	check(c.t, os.Mkdir(remote, 0o700))
	b.git(remote, "init", "--quiet", "--bare", "--initial-branch", "main")
	b.git(repo, "init", "--quiet", "--initial-branch", "main")
	b.git(repo, "remote", "add", "origin", remote)
	for _, name := range []string{"a", "b", "c", "d"} {
		check(c.t, os.WriteFile(filepath.Join(repo, name), []byte("old\n"), 0o600))
	}
	check(c.t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored*\n"), 0o600))
	b.git(repo, "add", ".")
	b.git(repo, "commit", "--quiet", "--message", "first")
	b.git(repo, "push", "--quiet", "origin", "main")
	return repo, remote
}

// TestSampleCleaner has random things happen to worktrees, and then has the cleaner remove each of them.
func TestSampleCleaner(t *testing.T) {
	c := newCleaner(t)
	b := c.b
	write := func(path, text string) {
		t.Helper()
		check(t, os.MkdirAll(filepath.Dir(path), 0o700))
		check(t, os.WriteFile(path, []byte(text), 0o600))
	}
	seed := rand.Uint64()
	t.Logf("the seed is %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	var all []*oldWorktree
	const harmless, steps = 9, 20
	for n, folder := range []string{"one", "two", "group/three", "group/four"} {
		repo, remote := c.repoIn(folder)
		if n%2 == 1 {
			b.git(repo, "config", "status.showUntrackedFiles", "no")
		}
		stashed, first := false, len(all)
		for i := range 16 {
			w := &oldWorktree{repo: repo, path: filepath.Join(filepath.Dir(b.state), "elsewhere", fmt.Sprintf("%d-%d", n, i)), branch: fmt.Sprintf("topic/%d", i)}
			all = append(all, w)
			b.git(repo, "worktree", "add", "--quiet", "-b", w.branch, w.path, "origin/main")
			at := func(name string) string { return filepath.Join(w.path, name) }
			lost := false // the remote lacks a commit
			own := false  // it has commits beside the first one
			commit := func() {
				made := b.git(w.path, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", fmt.Sprint(r.Uint64()))
				b.git(w.path, "update-ref", "HEAD", made)
				lost, own = true, true
			}
			if len(all) > steps && r.IntN(8) == 0 {
				write(at("a"), "stashed\n")
				b.git(w.path, "stash", "push", "--quiet")
				w.work, stashed, w.log = true, true, append(w.log, "stash")
			}
			// Each step comes alone once. Of the other worktrees, half get only what does no harm.
			var todo []int
			if alone := len(all) - 1; alone < steps {
				todo = []int{alone}
			} else {
				from := []int{harmless, steps}[r.IntN(2)]
				for range r.IntN(5) {
					todo = append(todo, r.IntN(from))
				}
			}
			for _, step := range todo {
				name := ""
				switch step {
				case 0, 1:
					name = "commit and push"
					commit()
					b.git(w.path, "push", "--quiet", "--force", "origin", fmt.Sprintf("HEAD:refs/heads/%s", w.branch))
					lost = false
				case 2:
					name = "push as a pull request"
					b.git(w.path, "push", "--quiet", "--force", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", i))
					lost = false
				case 3:
					name = "ignored file"
					write(at("ignored"), "x")
				case 4:
					name, w.detached = "detach", true
					b.git(w.path, "switch", "--quiet", "--detach")
				case 5:
					name = "the remote goes on" // with a commit that this repo does not know yet
					if !lost {
						tip := b.git(w.path, "rev-parse", "HEAD")
						next := b.git(remote, "commit-tree", tip+"^{tree}", "-p", tip, "-m", "on the remote")
						b.git(remote, "update-ref", "refs/heads/"+w.branch, next)
					}
				case 6:
					name = "the same text again"
					if got, err := os.ReadFile(at("b")); err == nil && string(got) == "old\n" {
						write(at("b"), "old\n")
					}
				case 7:
					name = "a folder without files"
					check(t, os.MkdirAll(at("empty"), 0o700))
				case 8:
					name = "amend and push"
					if !w.detached {
						made := b.git(w.path, "commit-tree", "HEAD^{tree}", "-p", "origin/main", "-m", fmt.Sprint(r.Uint64()))
						b.git(w.path, "update-ref", "HEAD", made)
						b.git(w.path, "push", "--quiet", "--force", "origin", fmt.Sprintf("HEAD:refs/heads/%s", w.branch))
						lost, own = false, true
					}
				case 9:
					name = "commit"
					commit()
				case 10:
					name = "the remote loses its branches"
					for _, ref := range []string{"refs/heads/" + w.branch, fmt.Sprintf("refs/pull/%d/head", i)} {
						b.git(remote, "update-ref", "-d", ref)
					}
					lost = own
				default:
					w.work = true
					switch step {
					case 11:
						name = "edit"
						write(at("a"), "new\n")
					case 12:
						name = "new file"
						write(at("folder/new"), "new\n")
					case 13:
						name = "staged file"
						write(at("staged"), "new\n")
						b.git(w.path, "add", "staged")
					case 14:
						name = "deleted file"
						check(t, os.RemoveAll(at("c")))
					case 15:
						name = "hidden edit"
						b.git(w.path, "update-index", []string{"--assume-unchanged", "--skip-worktree"}[r.IntN(2)], "d")
						write(at("d"), "new\n")
					case 16:
						name = "repo in an ignored folder"
						check(t, os.MkdirAll(at("ignored-repo"), 0o700))
						b.git(at("ignored-repo"), "init", "--quiet")
					case 17:
						name = "bisect"
						b.git(w.path, "bisect", "start")
					case 18:
						name = "lock"
						if !slices.Contains(w.log, "lock") {
							b.git(repo, "worktree", "lock", w.path)
						}
					case 19:
						name = "commit on no branch and go back"
						before := b.git(w.path, "rev-parse", "HEAD")
						made := b.git(w.path, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", fmt.Sprint(r.Uint64()))
						b.git(w.path, "update-ref", "--no-deref", "HEAD", made)
						if w.detached {
							b.git(w.path, "update-ref", "--no-deref", "HEAD", before)
						} else {
							b.git(w.path, "symbolic-ref", "HEAD", "refs/heads/"+w.branch)
						}
					}
				}
				w.log = append(w.log, name)
			}
			w.work = w.work || lost
			c.ages(w.path, month)
		}
		for _, w := range all[first:] {
			w.work = w.work || w.detached && stashed // the stash can be from there
		}
	}

	found := c.finds()
	equal(t, len(found), len(all))
	removed := 0
	r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	for _, w := range all {
		f := found[w.path]
		if (f.Keep != nil) != w.work || f.Days != 30 || slices.Contains(f.Ignored, "ignored") != slices.Contains(w.log, "ignored file") {
			t.Errorf("after %q, the cleaner lists %+v, want to keep it: %v", w.log, f, w.work)
		}
		if why := c.removes(w.repo, w.path); (why != "") != w.work {
			t.Errorf("after %q, the cleaner says %q, want to keep it: %v", w.log, why, w.work)
		}
		if !w.work {
			removed++
		}
	}
	t.Logf("%d of %d worktrees had nothing to lose", removed, len(all))
	if removed < 8 || removed > len(all)-8 {
		t.Error("the test has checked too few of one kind")
	}
}

func TestSampleCleanerLeavesWhatIsInUse(t *testing.T) {
	c := newCleaner(t)
	b, app := c.b, c.app
	home := filepath.Dir(b.state)
	repo, remote := c.repoIn("shop")
	makes := func(name string) string {
		t.Helper()
		path := filepath.Join(home, "elsewhere", name)
		b.git(repo, "worktree", "add", "--quiet", "-b", name, path, "origin/main")
		c.ages(path, month)
		return path
	}
	keeps := func(path, why string) {
		t.Helper()
		if f := c.finds()[path]; f.Keep == nil || !strings.Contains(*f.Keep, why) {
			t.Errorf("the cleaner lists %s as %+v, want %q", path, f, why)
		}
		if got := c.removes(repo, path); !strings.Contains(got, why) {
			t.Errorf("the cleaner says %q for %s, want %q", got, path, why)
		}
	}
	goes := func(path string) {
		t.Helper()
		if f, ok := c.finds()[path]; !ok || f.Keep != nil {
			t.Errorf("the cleaner lists %s as %+v", path, f)
		}
		equal(t, c.removes(repo, path), "")
	}

	// A session works in a folder of one, and has another one of its own. It is closed.
	folder, program := makes("folder"), makes("program")
	check(t, os.Mkdir(filepath.Join(folder, "inside"), 0o700))
	c.ages(folder, month)
	b.local(fmt.Sprintf(`"op":"start","session":"one","folder":%q`, filepath.Join(folder, "inside")))
	b.local(`"op":"create_worktree","session":"one","repo":"~/projects/shop","branch":"own"`)
	own := filepath.Join(home, "projects", ".sessions", "one", "worktrees", "shop")
	c.ages(own, month)
	b.local(`"op":"close","session":"one"`)
	eventually(t, 10*time.Second, "the server has the worktree", func() bool { return strings.Contains(app.sessions(b.id).body, own) })
	keeps(folder, "” uses it")
	keeps(own, "” uses it")

	sleep := programtest.Bind(exec.Command("sleep", "300"))
	sleep.Dir = program
	check(t, sleep.Start())
	keeps(program, "A program runs in it")
	sleep.Process.Kill()
	sleep.Wait()
	goes(program)

	locked := makes("locked")
	b.git(repo, "worktree", "lock", locked)
	keeps(locked, "It is locked")
	b.git(repo, "worktree", "unlock", locked)

	// Something changes after the person has looked.
	equal(t, c.finds()[locked].Keep == nil, true)
	check(t, os.WriteFile(filepath.Join(locked, "a"), []byte("new\n"), 0o600))
	keeps(locked, "not committed: 1")
	b.git(locked, "restore", "a")
	c.ages(locked, month)

	// The look moves no ref, so a push with a lease still knows what the person has seen.
	tip := b.git(remote, "commit-tree", "main^{tree}", "-p", "main", "-m", "of a colleague")
	b.git(remote, "update-ref", "refs/heads/main", tip)
	refs := b.git(repo, "for-each-ref")
	equal(t, c.finds()[locked].Keep == nil, true)
	equal(t, b.git(repo, "for-each-ref"), refs)
	equal(t, b.git(repo, "cat-file", "-t", tip), "commit")

	// A folder that nobody may read, a repo and a worktree that are broken: the others still show.
	secret, broken, torn := filepath.Join(home, "projects", "secret"), filepath.Join(home, "projects", "broken"), makes("torn")
	check(t, os.Mkdir(secret, 0))
	check(t, os.MkdirAll(filepath.Join(broken, ".git"), 0o700))
	check(t, os.Rename(filepath.Join(torn, ".git"), torn+".git"))
	then := time.Now().Add(-month)
	check(t, os.Chtimes(torn, then, then))
	var repos []string
	equal(t, c.calls(&repos, "repos"), "")
	equal(t, slices.Contains(repos, broken), true)
	if why := c.calls(nil, "find", broken); !strings.Contains(why, "not a git repository") {
		t.Errorf("the cleaner says %q for a broken repo", why)
	}
	check(t, os.RemoveAll(broken))
	equal(t, c.finds()[locked].Keep == nil, true)
	keeps(torn, "not a git repository")
	check(t, os.Rename(torn+".git", filepath.Join(torn, ".git")))
	c.ages(torn, month)
	goes(torn)
	check(t, os.Chmod(secret, 0o700))

	// Nobody can say what the remote has.
	check(t, os.Rename(remote, remote+".away"))
	keeps(locked, "failed")
	check(t, os.Rename(remote+".away", remote))
	c.ages(locked, 13*day)
	equal(t, len(c.finds()), 2)
	if why := c.removes(repo, locked); !strings.Contains(why, "no old worktree") {
		t.Errorf("a worktree that is not old: %q", why)
	}
	c.ages(locked, month)
	goes(locked)
	for _, path := range []string{repo, home, "/"} {
		if why := c.removes(repo, path); !strings.Contains(why, "no old worktree") {
			t.Errorf("%s: %q", path, why)
		}
	}
	equal(t, b.git(repo, "branch", "--list", "locked", "--format", "%(refname:short)"), "locked") // the branch stays

	// The runner takes the session's own one.
	b.local(`"op":"archive","session":"one"`)
	eventually(t, 10*time.Second, "the server has the archive", func() bool {
		var list struct{ Sessions []any }
		check(t, json.Unmarshal([]byte(app.sessions(b.id).body), &list))
		return len(list.Sessions) == 0
	})
	goes(folder)
	equal(t, len(c.finds()), 0)
	equal(t, exists(own), false)
}
