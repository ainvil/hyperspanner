package runner

import "testing"

func TestPiWorks(t *testing.T) {
	for output, want := range map[string]bool{
		"1.5.0": true, "1.5.0-beta.1": true, "1.10.0": true, "2.0.0": true, "10.0.1": true, "a warning\n1.12.0": true,
		"1.4.9": false, "0.80.3": false, "0.5.0": false, "": false, "no version": false,
	} {
		if piWorks(output) != want {
			t.Errorf("piWorks(%q) is %v", output, !want)
		}
	}
}
