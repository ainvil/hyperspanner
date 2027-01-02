package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner packs the plugins whose folders are linked on this machine, and sends their sources to the server, which builds them.

// pluginsInterval is how often the runner looks for changes in the linked folders while it is connected to the server.
// It packs a plugin once two looks in a row found the same, so that it does not pack files that are half saved.
// After maxLooks it packs one whose files never rest, such as because a program writes a log there.
const (
	pluginsInterval = 250 * time.Millisecond
	maxLooks        = 8
)

// look is what the runner found in a plugin's folder, and how many looks in a row found something else each time.
type look struct {
	files string
	looks int
}

// plugin is a linked plugin, with what the runner has found in its folder since it connected to the server.
type plugin struct {
	wire.LinkedPlugin // what the server has of it
	seen              look
	packed            string  // the fingerprint of the files that were packed last, or empty
	name              string  // what follows is of these files
	source            *source // nil if they give no version
	err               string  // why not
	behind            bool    // other files than those of the code have changed since, and do not rest yet

	sending bool // a request is on its way
	listed  bool // a list came after that request began
	// After a request that failed, the next one waits until again.
	again time.Time
	wait  time.Duration
	// What follows is of the source that the server lacks.
	failed  int    // how often the server did not take it
	refusal string // why, if the server is to tell the person
}

type source struct {
	*bundle.Source
	hash    string
	archive []byte
}

// sendPlugins sends the sources of the plugins whose folders are linked, after each saved change, until ctx ends.
// It reads the list of them from the server each time changed has a value.
func sendPlugins(ctx context.Context, s savedServer, changed <-chan struct{}) {
	lists := make(chan []wire.LinkedPlugin)
	go readAgain(ctx, s, "/api/runner/plugins", "plugins", changed, func(q struct{ Plugins []wire.LinkedPlugin }) {
		select {
		case lists <- q.Plugins:
		case <-ctx.Done():
		}
	})
	var all []*plugin
	sent := make(chan func()) // what a request that has ended changes in its plugin
	tick := time.NewTicker(pluginsInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case list := <-lists:
			all = withList(all, list)
		case change := <-sent:
			change()
		case <-tick.C:
			for _, p := range all {
				p.refresh()
				p.send(ctx, s, sent)
			}
		}
	}
}

// readAgain reads a list from the server each time changed has a value, until ctx ends. The path is its address, and `what` its name in the log.
func readAgain[T any](ctx context.Context, s savedServer, path, what string, changed <-chan struct{}, take func(T)) {
	for {
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
		for wait := retryFirst; ; wait = min(2*wait, retryMost) {
			list, err := readList[T](ctx, s, path)
			if err == nil {
				take(list)
				break
			}
			if ctx.Err() != nil {
				return
			}
			log.Printf("could not read the list of %s: %v", what, err)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
		}
	}
}

func readList[T any](ctx context.Context, s savedServer, path string) (list T, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodGet, path, "", nil)
	if err != nil {
		return list, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return list, wire.ReadRefusal(res)
	}
	err = json.NewDecoder(res.Body).Decode(&list)
	return list, err
}

// withList returns the plugins of a new list, which keep what the runner has found in their folders.
func withList(all []*plugin, list []wire.LinkedPlugin) []*plugin {
	known := map[string]*plugin{}
	for _, p := range all {
		known[p.ID+" "+p.Folder] = p
	}
	next := make([]*plugin, len(list))
	for i, linked := range list {
		p := known[linked.ID+" "+linked.Folder]
		if p == nil {
			p = &plugin{}
		}
		p.LinkedPlugin, p.listed, p.again, p.wait = linked, true, time.Time{}, 0
		next[i] = p
	}
	return next
}

// refresh packs the plugin if its files have changed.
func (p *plugin) refresh() {
	files, err := fingerprint(p.Folder)
	if err != nil {
		files = err.Error()
	}
	last := p.seen
	p.seen = look{files: files}
	rest := files == last.files
	if files == p.packed && !(p.behind && rest) {
		return
	}
	if !rest && last.looks < maxLooks {
		p.seen.looks = last.looks + 1
		return
	}
	before := p.source
	p.packed, p.err, p.behind = files, "", false
	p.again, p.wait, p.failed, p.refusal = time.Time{}, 0, 0, ""
	p.name, p.source, err = pack(p.Folder)
	if err != nil {
		p.err = wire.ErrorText(err)
		log.Printf("could not pack the plugin in %s: %v", p.Folder, err)
	} else if !rest && before != nil && p.source.SameCode(before.Source) {
		p.source, p.behind = before, true // else a log in the folder would have the runner send all of it every two seconds
	}
}

// pack also returns the plugin's name if it fails, unless plugin.json has none.
func pack(folder string) (name string, _ *source, _ error) {
	if err := checkFolder(folder); err != nil {
		return "", nil, err
	}
	name, s, err := bundle.Pack(folder)
	if err != nil {
		return name, nil, err
	}
	return name, &source{s, s.Hash(), s.Archive()}, nil
}

// send begins to send the last source or its error, unless the server has it.
// The runner goes on looking at all folders meanwhile, since a large source can take minutes.
func (p *plugin) send(ctx context.Context, s savedServer, sent chan<- func()) {
	if p.packed == "" || p.sending || time.Now().Before(p.again) {
		return
	}
	from, problem := p.source, p.err
	switch {
	case p.refusal != "":
		from, problem = nil, p.refusal
	case from != nil && from.hash == p.Source && p.Error == "", from == nil && problem == p.Error:
		return
	}
	p.sending, p.listed = true, false
	files, id, folder, name := p.packed, p.ID, p.Folder, p.name
	go func() {
		err := put(ctx, s, id, folder, name, from, problem)
		select {
		case sent <- func() { p.end(files, from, problem, err) }:
		case <-ctx.Done():
		}
	}()
}

// end takes in how the request with this source or problem ended. It was of these files, which can have changed since.
func (p *plugin) end(files string, from *source, problem string, err error) {
	p.sending = false
	if err == nil {
		log.Printf("sent the plugin in %s to the server", p.Folder)
		if !p.listed { // else the list is newer, or one that is newer follows
			p.Error = problem
			if from != nil {
				p.Source = from.hash
			}
		}
	} else {
		log.Printf("could not send the plugin in %s to the server: %v", p.Folder, err)
	}
	if files != p.packed {
		return
	}
	p.refusal = ""
	if err == nil {
		p.wait = 0
		return
	}
	var why *wire.Refusal
	if errors.As(err, &why) && why.Code == wire.BadSource { // the same source would fail again
		p.source, p.err = nil, wire.ErrorText(err)
		return
	}
	p.wait = min(max(2*p.wait, retryFirst), retryMost)
	p.again = time.Now().Add(p.wait)
	if from == nil {
		return
	}
	// The first time can be a short cut of the network. Later ones would only say the same again.
	if p.failed++; p.failed == 2 {
		p.refusal = wire.ErrorText(fmt.Errorf("The server did not take the source of the plugin: %w", err))
		p.again = time.Time{}
	}
}

// put sends a source, or the problem if there is none.
func put(ctx context.Context, s savedServer, id, folder, name string, from *source, problem string) error {
	path := "/api/runner/plugins/" + url.PathEscape(id)
	var kind string
	var body []byte
	if from != nil {
		path += "/source?" + url.Values{"folder": {folder}}.Encode()
		kind, body = "application/x-tar", from.archive
	} else {
		var err error
		if body, err = json.Marshal(map[string]string{"folder": folder, "name": name, "error": problem}); err != nil {
			return err
		}
		path += "/error"
		kind = "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, wire.UploadTimeout)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, path, kind, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	return nil
}

// ask sends a request to the server, with the machine's key.
func ask(ctx context.Context, s savedServer, method, path, kind string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.Address+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Key)
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	res, err := (&http.Client{CheckRedirect: wire.NoRedirect}).Do(req)
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err // without the long address
	}
	return res, err
}

// findFolder returns the full path of a folder that a person typed.
// Two ways to one folder give the same path, so that it is the same plugin.
func findFolder(folder string) (string, error) {
	folder, err := absFolder(folder)
	if err != nil {
		return "", err
	}
	if err := checkFolder(folder); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(folder)
}

// fingerprint changes with each saved change to the folder's files.
func fingerprint(dir string) (string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	// Without it there is nothing to pack, and the folder can be one with very many files.
	if _, err := os.Stat(filepath.Join(dir, bundle.ManifestFile)); err != nil {
		return "", err
	}
	hash := sha256.New()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed just now
			}
			return err
		}
		if path != dir && bundle.Skips(d.Name()) {
			if !d.IsDir() {
				return nil
			}
			if d.Name() == "node_modules" { // npm changes the folder's time with each installation
				if info, err := d.Info(); err == nil {
					fmt.Fprintf(hash, "%q %d\n", path, info.ModTime().UnixNano())
				}
			}
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil { // of a link itself, since the source leaves out what it leads to
			fmt.Fprintf(hash, "%q %d %d\n", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return string(hash.Sum(nil)), err
}
