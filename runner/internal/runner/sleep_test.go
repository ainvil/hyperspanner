package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The tests of the server put machines to sleep, with this runner on them (server/internal/server/sleep_test.go).

// After the machine has slept, no host runs. A message starts the one of an open session, and a report does too.
func TestMessagesStartMissingHosts(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b", "closed")
	a.tell("a", "b", "m1", "ask")
	s.reported("a", "m1", "Delete it?")
	a.must("close", "closed")
	s.kill("host a")
	s.kill("host b")
	s.stop()
	s.start()

	a = s.connect()
	a.tell("closed", "b", "m2", "hello")
	if texts := s.userTexts("b"); len(texts) == 0 {
		t.Error("b has no message")
	}
	if _, err := a.request(sending("b", "closed", "m3", "hello")); err != errClosed.Error() {
		t.Errorf("a message to a closed session gives %q", err)
	}
	a.attach("b")
	a.toHost("b", map[string]any{"t": "req", "id": "x", "op": "abort"})
	s.reported("a", "m1", "Delete it?", "was stopped")
	if _, running := s.readHost("closed"); running {
		t.Error("the report has started the host of a closed session")
	}
}

func TestNeedsOfAHost(t *testing.T) {
	works, idle := true, false
	for _, test := range []struct {
		h    hostFile
		want string
	}{
		{hostFile{}, "unknown"}, // one from before an update
		{hostFile{Works: &idle}, ""},
		{hostFile{Works: &works}, "agent"},
		{hostFile{Works: &works, Subagents: 2, Processes: 1}, "agent subagent process"},
	} {
		var kinds []string
		for _, n := range test.h.needs("a") {
			kinds = append(kinds, n.Kind)
		}
		if got := strings.Join(kinds, " "); got != test.want {
			t.Errorf("%+v: %q, want %q", test.h, got, test.want)
		}
	}
}

func TestRemoteLogins(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	says := func(script string) {
		t.Helper()
		write(t, filepath.Join(dir, "loginctl"), "#!/bin/sh\n"+script)
		if err := os.Chmod(filepath.Join(dir, "loginctl"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// One on the screen, two over SSH, one of which has ended, and one that is gone once it is asked about.
	says(`case "$1 $2" in
"list-sessions --no-legend") printf '1 1000 ada seat0\n2 1000 ada -\n3 1000 ada -\n4 1000 ada -\n' ;;
"show-session 1") printf 'Remote=no\nState=active\n' ;;
"show-session 2") printf 'Remote=yes\nState=active\n' ;;
"show-session 3") printf 'Remote=yes\nState=closing\n' ;;
*) exit 1 ;;
esac`)
	if n, err := remoteLogins(); n != 1 || err != nil {
		t.Errorf("got %d logins and the error %v, want 1", n, err)
	}
	says("exit 1")
	if _, err := remoteLogins(); err == nil {
		t.Error("there is no error")
	}
	var r Runner
	if needs := r.logins(true); !slices.Equal(needs, []need{{Kind: "unknown", Text: "loginctl does not say who is logged in"}}) {
		t.Errorf("got %v", needs)
	}
}
