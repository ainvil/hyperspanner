package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/remote"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// A person can name a remote for their repo, such as a private one on GitHub. The server pushes main there after each change.
// What others push there comes back as the branch remoteBranch, which asks the person as the branch of a machine does.
// The server never pushes with force: while the remote has commits that main lacks, it waits.

// remoteBranch has what the remote's main has and ours lacks. Only the server moves it.
const remoteBranch = "remote/main"

// remoteLogin is what the server sends to a host, and for whose remotes. Another person on this server must not get at a repo with it.
type remoteLogin struct {
	Sub      string `json:"sub"`
	Address  string `json:"address"` // of the host
	User     string `json:"user"`
	Password string `json:"password"`
}

// readLogins reads them from a file. Its errors say nothing of what the file has.
func readLogins(file string) ([]remoteLogin, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var logins []remoteLogin
	if json.Unmarshal(b, &logins) != nil {
		return nil, fmt.Errorf("%s is not a JSON list of logins, each with the texts sub, address, user and password", file)
	}
	seen := map[[2]string]bool{}
	for i := range logins {
		l := &logins[i]
		u, err := wire.ParseAddress(l.Address)
		if err != nil || strings.Trim(u.Path, "/") != "" {
			return nil, fmt.Errorf("the address of login %d in %s has to be one such as https://github.com, without a path", i+1, file)
		}
		l.Address = hostOf(u)
		if l.Sub == "" || l.User == "" || l.Password == "" {
			return nil, fmt.Errorf("login %d in %s lacks its sub, user or password", i+1, file)
		}
		if key := [2]string{l.Sub, l.Address}; seen[key] {
			return nil, fmt.Errorf("login %d in %s is the second one of this person for this host", i+1, file)
		} else {
			seen[key] = true
		}
	}
	return logins, nil
}

// hostOf returns the part of an address that decides which login it gets.
func hostOf(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return u.Scheme + "://" + host
}

// openRemote finds the login for an address. The file is read each time, so that a new password counts at once.
func (s *server) openRemote(sub, address string) (*remote.Remote, error) {
	u, err := wire.ParseAddress(address)
	if err != nil {
		return nil, err
	}
	if s.RemoteLogins != "" {
		logins, err := readLogins(s.RemoteLogins)
		if err != nil {
			return nil, err
		}
		for _, l := range logins {
			if l.Sub == sub && l.Address == hostOf(u) {
				return &remote.Remote{Address: address, User: l.User, Password: l.Password}, nil
			}
		}
	}
	return nil, &refusal{http.StatusConflict, "no_login", "The server has no login of yours for " + hostOf(u) + ". Whoever runs the server has to add one to the file that HYPERSPANNER_REMOTE_LOGINS_FILE names."}
}

// savedRemote is a remote as the database has it.
type savedRemote struct {
	owner, sub, address string
}

// remoteView is a remote as the app shows it.
type remoteView struct {
	Address string     `json:"address"`
	Looked  *time.Time `json:"looked"`
	Pushed  *time.Time `json:"pushed"`
	// Current: the remote's main had the commit of ours when the server looked.
	Current bool   `json:"current"`
	Problem string `json:"problem"`
	// Request is "asks" or "refused" if the remote has commits that wait for the person's yes, or have got a no.
	Request string `json:"request"`
}

func (s *store) remoteView(ctx context.Context, owner string) (*remoteView, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT address, looked, remotes.pushed, looked IS NOT NULL AND remotes.commit IS NOT DISTINCT FROM main, problem,
			CASE WHEN refused THEN 'refused' WHEN NOT refused THEN 'asks' ELSE '' END
		FROM remotes LEFT JOIN repos USING (owner) LEFT JOIN branches ON branches.owner = remotes.owner AND branches.name = $2
		WHERE remotes.owner = $1`, owner, remoteBranch)
	view, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[remoteView])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return view, err
}

func (s *server) showRemote(w http.ResponseWriter, r *http.Request, app App) {
	s.answerRemote(r.Context(), w, app.owner)
}

func (s *server) answerRemote(ctx context.Context, w http.ResponseWriter, owner string) {
	view, err := s.store.remoteView(ctx, owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"remote": view})
}

// setRemote is the person's yes to an address, to which their whole repo goes. The worker pushes it.
func (s *server) setRemote(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Address string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	u, err := wire.ParseAddress(q.Address)
	if err != nil || strings.Trim(u.Path, "/") == "" || len(q.Address) > 1000 {
		fail(w, refusedRemote)
		return
	}
	address := hostOf(u) + strings.TrimRight(u.EscapedPath(), "/")
	ctx, cancel := changing(r)
	defer cancel()
	sub, err := s.store.subOf(ctx, app.owner)
	if err == nil {
		_, err = s.openRemote(sub, address)
	}
	if err == nil {
		err = s.changeRemote(ctx, app.owner, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO remotes (owner, address) VALUES ($1, $2)
				ON CONFLICT (owner) DO UPDATE SET address = excluded.address, looked = NULL, commit = NULL, pushed = NULL, problem = '', due = now()`, app.owner, address)
			return err
		})
	}
	if err != nil {
		fail(w, err)
		return
	}
	slog.Info("remote set", "address", address, "by", app.ID)
	s.answerRemote(ctx, w, app.owner)
}

func (s *server) removeRemote(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	err := s.changeRemote(ctx, app.owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM remotes WHERE owner = $1`, app.owner)
		return err
	})
	if err == nil {
		slog.Info("remote removed", "by", app.ID)
	}
	answerDone(w, err)
}

// changeRemote also deletes the branch with what the last remote had.
func (s *server) changeRemote(ctx context.Context, owner string, change func(pgx.Tx) error) error {
	unlock, err := s.repos.lock(ctx, owner)
	if err != nil {
		return err
	}
	defer unlock()
	saved, err := s.store.repo(ctx, owner, false)
	if err != nil {
		return err
	}
	if _, ok := saved.branches[remoteBranch]; !ok {
		return pgx.BeginFunc(ctx, s.store.db, change)
	}
	err = s.store.changeRepo(ctx, owner, saved, repoChange{deleted: []string{remoteBranch}, also: change})
	if err == nil {
		s.changes.tell(owner)
	}
	return err
}

// syncRemoteNow fetches and pushes now, and answers once that is done.
func (s *server) syncRemoteNow(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), remoteLasts)
	defer cancel()
	if err := s.syncRemote(ctx, app.owner); err != nil {
		fail(w, err)
		return
	}
	s.answerRemote(ctx, w, app.owner)
}

// remoteLasts ends one look at a remote, with a fetch or a push of a large repo.
const remoteLasts = 12 * time.Minute

// followRemotes looks at each remote when it is due, until ctx ends: after each change of main, every five minutes, and twice a minute while the remote is away.
func (s *server) followRemotes(ctx context.Context, unit time.Duration) {
	var running sync.WaitGroup
	defer running.Wait()
	for {
		owners, err := s.store.dueRemotes(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("could not read which remotes are due", "error", err)
		}
		for _, owner := range owners {
			running.Go(func() {
				ctx, cancel := context.WithTimeout(ctx, remoteLasts)
				defer cancel()
				if err := s.syncRemote(ctx, owner); err != nil && ctx.Err() == nil {
					slog.Error("could not work on a remote", "error", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(unit / 20):
		}
	}
}

// dueRemotes returns the owners of those that are due, and puts them off for longer than the work can take.
func (s *store) dueRemotes(ctx context.Context) ([]string, error) {
	rows, _ := s.db.Query(ctx, `UPDATE remotes SET due = now() + 2 * $1::interval WHERE due <= now() RETURNING owner::text`, remoteLasts)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *store) subOf(ctx context.Context, owner string) (sub string, err error) {
	err = s.db.QueryRow(ctx, `SELECT sub FROM people WHERE id = $1`, owner).Scan(&sub)
	return sub, err
}

var errNoRemote = errors.New("the repo has no remote")

func (s *store) remote(ctx context.Context, owner string) (*savedRemote, error) {
	r := &savedRemote{owner: owner}
	err := s.db.QueryRow(ctx, `SELECT sub, address FROM remotes JOIN people ON people.id = owner WHERE owner = $1`, owner).
		Scan(&r.sub, &r.address)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoRemote
	}
	return r, err
}

// syncRemote looks at the remote once, and keeps what has come of it. An error is a fault of the server.
func (s *server) syncRemote(ctx context.Context, owner string) error {
	unlock, err := s.remotes.lock(ctx, owner)
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.store.remote(ctx, owner)
	if err == errNoRemote { // it was removed meanwhile
		return nil
	}
	if err != nil {
		return err
	}
	done, err := s.pushOrFetch(ctx, r)
	if err == errOtherRemote || errors.Is(ctx.Err(), context.Canceled) { // or the server is stopping
		return nil
	}
	unit, _ := time.ParseDuration(minute) // Serve has checked it
	again, problem, level := 5*unit, "", slog.LevelWarn
	if err != nil {
		var of *remote.Error
		var why *refusal
		var wrong *repo.Error
		switch {
		case errors.As(err, &of):
			problem = of.Text
			if of.Away {
				again = unit / 2
			}
		case errors.As(err, &wrong):
			problem = "The server cannot take what the remote has: " + wire.ErrorText(wrong) + "."
		case err == refusedMoved:
			again = 0
		case errors.As(err, &why):
			problem = why.Text
		default:
			problem, level = "The server has a problem with the remote. Its log says more.", slog.LevelError
		}
		slog.Log(ctx, level, "remote not up to date", "address", r.address, "error", err)
	} else if done.pushed {
		slog.Info("pushed to the remote", "address", r.address, "commit", done.commit.String())
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second) // also if the time for the work is over
	defer cancel()
	// Main can have changed since, and then the remote is due already.
	_, err = s.store.db.Exec(ctx, `UPDATE remotes SET problem = $3, due = least(due, now() + $4::interval),
			looked = CASE WHEN $5 THEN now() ELSE looked END, commit = CASE WHEN $5 THEN nullif($6, '') ELSE commit END,
			pushed = CASE WHEN $7 THEN now() ELSE pushed END
		WHERE owner = $1 AND address = $2`, owner, r.address, problem, again, done.looked, commitText(done.commit), done.pushed)
	return err
}

// exchanged is what a look at a remote has found and done, also if it ends with an error.
type exchanged struct {
	looked bool
	commit repo.Hash // that the remote's main has now, or zero
	pushed bool
}

// errOtherRemote ends the work on a remote that the person has changed or removed meanwhile.
var errOtherRemote = errors.New("the person has changed the remote")

// pushOrFetch pushes main to the remote, or takes what the remote has, or neither if both have the same.
func (s *server) pushOrFetch(ctx context.Context, r *savedRemote) (done exchanged, err error) {
	to, err := s.openRemote(r.sub, r.address)
	if err != nil {
		return done, err
	}
	at, others, err := to.Main(ctx)
	if err != nil {
		return done, err
	}
	done.looked, done.commit = true, at
	// This does not read the repo's objects, since nothing has changed most of the time.
	saved, err := s.store.repo(ctx, r.owner, false)
	if err != nil {
		return done, err
	}
	if at == saved.main {
		if at.IsZero() && len(others) > 0 {
			slices.Sort(others)
			return done, &remote.Error{Text: fmt.Sprintf("The remote has no branch main, which is the only one that the server takes. It has the branch “%s”.", strings.Join(others[:min(len(others), 3)], "”, “"))}
		}
		return done, s.keepRemoteBranch(ctx, r, repo.Hash{}, nil)
	}
	state, pack, main, err := s.compareRemote(ctx, r, at)
	if err != nil {
		return done, err
	}
	if state == branchOnMain {
		if err := to.Push(ctx, at, main, pack); err != nil {
			return done, err
		}
		done.commit, done.pushed = main, true
		return done, s.keepRemoteBranch(ctx, r, repo.Hash{}, nil)
	}
	if state == "" {
		if pack, err = to.Fetch(ctx, at, saved.tips()); err != nil {
			return done, err
		}
	}
	if err := s.keepRemoteBranch(ctx, r, at, pack); err != nil {
		return done, err
	}
	if state == "" {
		if state, _, _, err = s.compareRemote(ctx, r, at); err != nil {
			return done, err
		}
	}
	if state == branchBehind {
		return done, refusedBothChanged
	}
	return done, nil
}

// compareRemote says how the remote's commit is to main, as branchState does, or nothing if the repo lacks the commit.
// If main has all of it, the pack has the rest of main.
func (s *server) compareRemote(ctx context.Context, r *savedRemote, at repo.Hash) (state string, pack []byte, main repo.Hash, err error) {
	s.repos.sending.Lock() // as for git, since a large repo needs much memory
	defer s.repos.sending.Unlock()
	saved, objects, err := s.openRepo(ctx, r.owner)
	if err != nil {
		return "", nil, main, err
	}
	var haves []repo.Hash
	if at.IsZero() {
		state = branchOnMain
	} else if !objects.Has(at) {
		return "", nil, main, nil
	} else if state, err = branchState(objects, saved.main, at); err != nil {
		return "", nil, main, err
	} else {
		haves = []repo.Hash{at}
	}
	if state == branchOnMain {
		pack, err = objects.PackFor([]repo.Hash{saved.main}, haves)
	}
	return state, pack, saved.main, err
}

// keepRemoteBranch has the branch of the remote be at this commit, or deletes it if that is zero. The pack can have what the repo lacks for it.
func (s *server) keepRemoteBranch(ctx context.Context, r *savedRemote, commit repo.Hash, pack []byte) error {
	unlock, err := s.repos.lock(ctx, r.owner)
	if err != nil {
		return err
	}
	defer unlock()
	saved, err := s.store.repo(ctx, r.owner, false)
	if err != nil || saved.branches[remoteBranch] == commit {
		return err
	}
	change := repoChange{also: func(tx pgx.Tx) error {
		var same bool
		err := tx.QueryRow(ctx, `SELECT address = $2 FROM remotes WHERE owner = $1 FOR UPDATE`, r.owner, r.address).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !same {
			return errOtherRemote
		}
		return err
	}}
	if commit.IsZero() {
		change.deleted = []string{remoteBranch}
	} else {
		if other, taken := besideBranch(saved.branches, remoteBranch); taken {
			return &remote.Error{Text: fmt.Sprintf("The remote has new commits, which come to the branch “%s” of your repo. Git allows no such branch beside the branch “%s”, so delete that one.", remoteBranch, other)}
		}
		s.repos.sending.Lock()
		defer s.repos.sending.Unlock()
		objects := (*repo.Repo)(nil)
		if saved, objects, err = s.openRepo(ctx, r.owner); err != nil {
			return err
		}
		if len(pack) > 0 {
			if err := objects.Add(pack); err != nil {
				return err
			}
		}
		next := savedRepo{main: saved.main, branches: maps.Clone(saved.branches)}
		next.branches[remoteBranch] = commit
		if change.pack, err = objects.Pack(next.tips()); err != nil {
			return err
		}
		change.pushed = map[string]repo.Hash{remoteBranch: commit}
	}
	if err := s.store.changeRepo(ctx, r.owner, saved, change); err != nil {
		return err
	}
	s.changes.tell(r.owner)
	return nil
}

// besideBranch finds a branch that Git cannot have beside this one: it keeps a branch in a file, whose name cannot be the one of a folder too.
func besideBranch(branches map[string]repo.Hash, name string) (string, bool) {
	for other := range branches {
		if strings.HasPrefix(other, name+"/") || strings.HasPrefix(name, other+"/") {
			return other, true
		}
	}
	return "", false
}

// behind says what to do with a branch that lacks commits of main.
func behind(branch string) *refusal {
	if branch == remoteBranch {
		return refusedBothChanged
	}
	return refusedBehind
}

// problemOf returns the text for something that is wrong with a commit, for which the person cannot say yes. Any other error is a fault of the server.
func problemOf(err error) (string, error) {
	var wrong *repo.Error
	var why *refusal
	switch {
	case errors.As(err, &wrong):
		return wire.ErrorText(wrong), nil
	case errors.As(err, &why):
		return cmp.Or(why.Text, why.Code), nil
	}
	return "", err
}
