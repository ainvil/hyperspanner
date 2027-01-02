package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The server gives out the release that its image holds: two installers, and the archives that they download.
// Anybody can get them, as they can build them from the public repo.

const (
	linuxArchive = "hyperspanner-linux-x64.tar.gz"
	macArchive   = "hyperspanner-mac-arm64.tar.gz"
)

// appInstallCommand is the command that installs or updates the app on a Mac.
func (s *server) appInstallCommand() string {
	return "curl -fsSL '" + s.Public.String() + "/install.sh' | sh"
}

// runnerInstallCommand is the command that installs or updates the runner on a machine, and joins it with the token.
// The app makes the same one (app/src/main/settings.ts).
func (s *server) runnerInstallCommand(token string) string {
	return "curl -fsSL '" + s.Public.String() + "/install-runner.sh' | HYPERSPANNER_TOKEN=" + token + " sh"
}

// installer gives out a script with the server's own address in it.
func (s *server) installer(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		script, err := os.ReadFile(filepath.Join(s.Release, name))
		if err != nil {
			fail(w, noRelease(err))
			return
		}
		// ParseAddress takes only what means nothing to a shell.
		script = bytes.ReplaceAll(script, []byte("@SERVER@"), []byte(s.Public.String()))
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(script))
	}
}

func (s *server) archive(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		file, err := os.Open(filepath.Join(s.Release, name))
		if err != nil {
			fail(w, noRelease(err))
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/gzip")
		http.ServeContent(w, r, name, time.Time{}, file)
	}
}

func sha256Of(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func noRelease(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return refusedNoRelease
	}
	return err
}
