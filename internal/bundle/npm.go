package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// lockFile is the file in which npm names the exact packages that a plugin uses, with the hash of each.
const lockFile = "package-lock.json"

// What the server fetches for one plugin.
const (
	maxPackage  = 32 << 20  // one archive
	maxPackages = 100 << 20 // all files of the packages, each with at least minFile bytes, since a small one fills a block of the disk
	minFile     = 4 << 10
)

// BuildWithPackages builds a source that lacks the files of its npm packages. It fetches those that the code imports from the registry,
// and checks each against the hash in the plugin's package-lock.json. It runs no script of a package.
// If the registry does not answer, the error is a *RegistryError.
func (s *Source) BuildWithPackages(ctx context.Context, registry *url.URL) (*Build, error) {
	return s.build(func(dir string) (app, server []byte, err error) {
		p, err := newInstaller(s.files[lockFile], dir, registry)
		if err != nil {
			return nil, nil, err
		}
		for {
			app, server, _, imports, err := runParts(dir, s.manifest)
			// The code of the packages from this round can import more.
			more, problem := p.fetch(ctx, imports)
			if problem != nil {
				return nil, nil, problem
			}
			if more {
				continue
			}
			if err != nil && p.locked == nil && slices.ContainsFunc(imports, func(i bare) bool { return strings.Contains(err.Error(), fmt.Sprintf("Could not resolve %q", i.name)) }) {
				err = fmt.Errorf("%w\n\nThe plugin has no %s. Without that file, the server does not fetch packages from npm", err, lockFile)
			}
			return app, server, err
		}
	})
}

// LacksLock says whether the source brings files of npm packages, but not the file without which the server cannot fetch them.
func (s *Source) LacksLock() bool {
	_, locked := s.files[lockFile]
	return !locked && len(s.OwnFiles()) < len(s.files)
}

// ErrNoLock is the problem that LacksLock finds.
var ErrNoLock = fmt.Errorf("The plugin uses packages from npm, but its folder has no %s. Without that file, the server cannot fetch them. Run `npm install` in the folder to get it", lockFile)

// Packages returns the packages that the lock file among a plugin's files names, by their folders. It is empty if npm did not write the file.
func Packages(files map[string][]byte) map[string]Package {
	var q struct{ Packages map[string]lockedPackage }
	if json.Unmarshal(files[lockFile], &q) != nil {
		return nil
	}
	found := map[string]Package{}
	for folder, p := range q.Packages {
		at := strings.LastIndex(folder, packages+"/")
		if at < 0 {
			continue // the plugin itself
		}
		name := folder[at+len(packages)+1:]
		if p.Name != "" && p.Name != name {
			name += " (" + p.Name + ")"
		}
		found[folder] = Package{name, p.Version, p.Integrity}
	}
	return found
}

// Package is a package as a lock file names it.
type Package struct{ Name, Version, Integrity string }

// RegistryError says why the server could not fetch a package, which can work later.
type RegistryError struct{ Err error }

func (e *RegistryError) Error() string {
	return "the server could not fetch a package from npm: " + e.Err.Error()
}
func (e *RegistryError) Unwrap() error { return e.Err }

// installer puts the packages that a lock file names into a folder.
type installer struct {
	locked   map[string]lockedPackage
	dir      string
	registry *url.URL
	fetched  map[string]bool
	room     int64
}

type lockedPackage struct {
	Name, Version, Integrity string
	Link, InBundle           bool
}

func newInstaller(lock []byte, dir string, registry *url.URL) (*installer, error) {
	p := &installer{dir: dir, registry: registry, fetched: map[string]bool{}, room: maxPackages}
	if lock == nil {
		return p, nil
	}
	var q struct{ Packages map[string]lockedPackage }
	if err := json.Unmarshal(lock, &q); err != nil {
		return nil, fmt.Errorf("%s: %w", lockFile, err)
	}
	if q.Packages == nil {
		return nil, fmt.Errorf(`%s has no "packages". Make it again with npm 7 or newer`, lockFile)
	}
	p.locked = q.Packages
	return p, nil
}

// fetch gets the packages of these imports that are not there yet, and says whether there were any.
func (p *installer) fetch(ctx context.Context, imports []bare) (more bool, err error) {
	for _, i := range imports {
		name := packageOf(i.name)
		from, err := filepath.Rel(p.dir, i.from)
		if err != nil || !filepath.IsLocal(from) || !fs.ValidPath(name) {
			continue
		}
		// As npm puts them, the nearest one counts.
		for at := filepath.ToSlash(from); ; at = path.Dir(at) {
			folder := path.Join(at, packages, name)
			if locked, ok := p.locked[folder]; ok {
				if !p.fetched[folder] && !locked.InBundle { // else it came with the package that has it
					if err := p.install(ctx, folder, locked); err != nil {
						return false, fmt.Errorf("the package %s from %s: %w", name, lockFile, err)
					}
					p.fetched[folder], more = true, true
				}
				break
			}
			if at == "." {
				break
			}
		}
	}
	return more, nil
}

// packageOf returns the name of the package in an import such as `@scope/name/file.js`.
func packageOf(imported string) string {
	parts := strings.SplitN(imported, "/", 3)
	if strings.HasPrefix(imported, "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

var (
	packageName    = regexp.MustCompile(`^(?:@[A-Za-z0-9_~-][A-Za-z0-9._~-]*/)?[A-Za-z0-9_~-][A-Za-z0-9._~-]*$`)
	packageVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]*$`)
)

func (p *installer) install(ctx context.Context, folder string, locked lockedPackage) error {
	if locked.Link {
		return errors.New("it is a link to another folder, which a plugin cannot use")
	}
	name := locked.Name // which npm writes only if the folder has another one
	if name == "" {
		name = folder[strings.LastIndex(folder, packages+"/")+len(packages+"/"):]
	}
	if !packageName.MatchString(name) || !packageVersion.MatchString(locked.Version) {
		return errors.New("its name or its version is not valid")
	}
	// The address in the lock file does not count, since anybody can have written it.
	address := p.registry.JoinPath(name, "-", fmt.Sprintf("%s-%s.tgz", path.Base(name), locked.Version))
	archive, err := download(ctx, address.String())
	if err != nil {
		return err
	}
	if err := checkIntegrity(archive, locked.Integrity); err != nil {
		return err
	}
	return p.unpack(archive, folder)
}

func download(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := (&http.Client{CheckRedirect: wire.NoRedirect}).Do(req)
	if err != nil {
		return nil, &fault{&RegistryError{err}}
	}
	defer res.Body.Close()
	if res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests {
		return nil, &fault{&RegistryError{fmt.Errorf("%s answers %s", address, res.Status)}}
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server could not fetch it: %s answers %s", address, res.Status)
	}
	archive, err := io.ReadAll(io.LimitReader(res.Body, maxPackage+1))
	if err != nil {
		return nil, &fault{&RegistryError{err}}
	}
	if len(archive) > maxPackage {
		return nil, fmt.Errorf("its archive has more than %d MiB", maxPackage>>20)
	}
	return archive, nil
}

// checkIntegrity compares the archive with the hashes in the lock file, of which the strongest kind counts.
func checkIntegrity(archive []byte, integrity string) error {
	long, middle, short := sha512.Sum512(archive), sha512.Sum384(archive), sha256.Sum256(archive)
	for _, kind := range []struct {
		name string
		sum  []byte
	}{{"sha512-", long[:]}, {"sha384-", middle[:]}, {"sha256-", short[:]}} {
		named := false
		for hash := range strings.FieldsSeq(integrity) {
			text, ok := strings.CutPrefix(hash, kind.name)
			if !ok {
				continue
			}
			named = true
			if text, _, _ = strings.Cut(text, "?"); text == base64.StdEncoding.EncodeToString(kind.sum) {
				return nil
			}
		}
		if named {
			return errors.New("the archive in the registry is another one than the lock file says, by its hash")
		}
	}
	return errors.New("the lock file has no SHA-256, SHA-384 or SHA-512 of it")
}

// unpack writes the files of an archive into the package's folder, without the archive's own top folder.
func (p *installer) unpack(archive []byte, folder string) error {
	root, err := os.OpenRoot(p.dir) // no name can lead out of it
	if err != nil {
		return &fault{err}
	}
	defer root.Close()
	damaged := func(err error) error { return fmt.Errorf("its archive is damaged: %w", err) }
	// With a name that is a file and a folder, the archive is wrong. Otherwise it is this computer, such as with a full disk.
	notWritten := func(err error) error {
		if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EISDIR) || errors.Is(err, fs.ErrExist) {
			return damaged(err)
		}
		return &fault{err}
	}
	z, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return damaged(err)
	}
	// The headers count too: an archive can have very many of them.
	errFull := fmt.Errorf("the packages of the plugin have more than %d MiB", maxPackages>>20)
	in := &io.LimitedReader{R: z, N: p.room + 1}
	for r := tar.NewReader(in); ; {
		h, err := r.Next()
		if in.N <= 0 || p.room < 0 {
			return errFull
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return damaged(err)
		}
		_, name, ok := strings.Cut(h.Name, "/")
		if h.Typeflag != tar.TypeReg || !ok || !fs.ValidPath(name) || len(name) > maxName {
			continue // npm leaves out links too
		}
		if p.room -= max(h.Size, minFile); p.room < 0 {
			return errFull
		}
		text, err := io.ReadAll(r)
		if in.N <= 0 {
			return errFull
		}
		if err != nil {
			return damaged(err)
		}
		file := filepath.Join(filepath.FromSlash(folder), filepath.FromSlash(name))
		if err := root.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return notWritten(err)
		}
		if err := root.WriteFile(file, text, 0o600); err != nil {
			return notWritten(err)
		}
	}
}
