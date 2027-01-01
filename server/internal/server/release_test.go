package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRelease(t *testing.T) {
	s := newServer(t, "ada")
	for name, text := range releaseFiles {
		path := "/release/" + name
		if strings.HasSuffix(name, ".sh") {
			path = "/" + name
		}
		got := get(t, http.DefaultClient, s.url+path)
		equal(t, got.StatusCode, http.StatusOK)
		if got.body != strings.ReplaceAll(text, "@SERVER@", s.url) {
			t.Errorf("%s has %d characters, which are not those of the release", path, len(got.body))
		}
	}
}

func TestServerWithoutRelease(t *testing.T) {
	h := (&server{Config: Config{Release: t.TempDir()}}).handler()
	for _, path := range []string{"/install.sh", "/install-runner.sh", "/release/" + linuxArchive, "/release/" + macArchive} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		equal(t, w.Code, http.StatusNotFound)
		equal(t, reply{body: w.Body.String()}.refusedWith(), "no_release")
	}
}

// TestSlowDownload takes longer than the server's ReadTimeout.
func TestSlowDownload(t *testing.T) {
	s := newServer(t, "ada")
	res, err := http.Get(s.url + "/release/" + macArchive)
	check(t, err)
	defer res.Body.Close()
	var got int64
	for range 36 {
		n, err := io.CopyN(io.Discard, res.Body, 100<<10)
		check(t, err)
		got += n
		time.Sleep(time.Second)
	}
	n, err := io.Copy(io.Discard, res.Body)
	check(t, err)
	equal(t, got+n, int64(len(releaseFiles[macArchive])))
}
