package runner

import (
	"fmt"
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
