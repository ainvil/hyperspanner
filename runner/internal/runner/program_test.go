package runner

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// TestLogTailBeginsWithALine reads the log after each write, whatever the sizes of the lines and of the writes.
func TestLogTailBeginsWithALine(t *testing.T) {
	for _, line := range []int{8, 100, 1021, 5000} {
		for _, write := range []int{line, 1000, 4096, 32 << 10, 100_001} {
			t.Run(fmt.Sprintf("lines of %d bytes in writes of %d", line, write), func(t *testing.T) {
				var all strings.Builder
				for i := 0; all.Len() < 5*wire.MaxLogBytes; i++ {
					fmt.Fprintf(&all, "%0*d\n", line-1, i)
				}
				var l logTail
				for text, end := all.String(), 0; end < len(text); {
					from := end
					end = min(end+write, len(text))
					l.Write([]byte(text[from:end]))
					got := l.String()
					if begin := end - len(got); !strings.HasSuffix(text[:end], got) || begin%line != 0 {
						t.Fatalf("after %d bytes, the log has %d bytes, and begins with %.20q", end, len(got), got)
					}
					if len(got) > wire.MaxLogBytes || len(got) < min(end, wire.MaxLogBytes-line) {
						t.Fatalf("after %d bytes, the log has %d bytes", end, len(got))
					}
				}
			})
		}
	}
}

// A program that does not read holds nobody up. Once it reads again, it gets the first events, and then hears that it has missed some.
func TestEventsForAProgramThatHangs(t *testing.T) {
	run := newProgramRun(t.Context(), nil, "ears")
	event := func(i int) { run.event(fmt.Appendf(nil, `{"n":%d}`, i)) }
	for i := range waitingEvents + 500 {
		event(i)
	}
	from, to, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	defer to.Close()
	go run.write(to)
	in := bufio.NewScanner(from)
	next := func(want string) {
		t.Helper()
		if in.Scan(); in.Text() != want {
			t.Fatalf("the program got %q, want %q", in.Text(), want)
		}
	}
	for i := range waitingEvents {
		next(fmt.Sprintf(`{"t":"event","event":{"n":%d}}`, i))
	}
	next(`{"t":"event","event":{"type":"events_missed"}}`)
	event(7)
	next(`{"t":"event","event":{"n":7}}`)
}
