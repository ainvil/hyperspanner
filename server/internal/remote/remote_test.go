package remote

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ainvil/hyperspanner/server/internal/repo"
)

func line(text string) string { return fmt.Sprintf("%04x%s", len(text)+4, text) }

// A server can answer with anything, also with the login that it got.
func TestErrorsOfRemotes(t *testing.T) {
	const password = "pass word/1"
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	list := func(text string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			w.Write([]byte(text))
		}
	}
	for name, c := range map[string]struct {
		answer http.HandlerFunc
		want   string
		away   bool
	}{
		"login":   {status(http.StatusUnauthorized), "refuses the login", false},
		"no repo": {status(http.StatusNotFound), "no repo", false},
		"fault":   {status(http.StatusBadGateway), "502", true},
		"a page":  {func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }, "no Git repo", false},
		"cut":     {list(line("# service=git-upload-pack\n") + "0000"), "whole answer", true},
		"not git": {list("hello, this is no list"), "does not understand", false},
		"SHA-256": {list(line(strings.Repeat("a", 64) + " HEAD")), "SHA-256", false},
		"its text": {func(w http.ResponseWriter, r *http.Request) {
			list(line("ERR no\n"+r.Header.Get("Authorization")+" "+password))(w, r)
		}, "no Basic … …", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(c.answer)
			defer s.Close()
			_, _, err := (&Remote{s.URL, "ada", password}).Main(t.Context())
			var wrong *Error
			if !errors.As(err, &wrong) || !strings.Contains(wrong.Text, c.want) || wrong.Away != c.away {
				t.Errorf("the error is %+v", err)
			}
		})
	}
}

// The login goes to no other host.
func TestRedirect(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusMovedPermanently))
	defer s.Close()
	err := (&Remote{s.URL, "ada", "secret"}).Push(t.Context(), repo.Hash{}, repo.Hash{}, nil)
	if err == nil || !strings.Contains(err.Error(), "another address") || asked {
		t.Errorf("the error is %v, and the other host was asked: %v", err, asked)
	}
}
