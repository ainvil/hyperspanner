package proxmox

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// The file has the answers of a real Proxmox VE 9.3.1, and the fake has to give the same ones.
// The fake may leave fields out, and its error messages need not be the same.
func TestFakeAnswersAsProxmoxDoes(t *testing.T) {
	text, err := os.ReadFile("testdata/proxmox-9.3.1.json")
	if err != nil {
		t.Fatal(err)
	}
	var steps []struct {
		When, Method, Path, Token, Save string
		Params                          map[string]any
		Wait                            bool // the answer is the one after which nothing changes any more
		Status                          int
		Answer                          struct{ Data any }
	}
	if err := json.Unmarshal(text, &steps); err != nil {
		t.Fatal(err)
	}
	fake := newFake()
	names := map[string]string{"node": "node1", "template": fmt.Sprint(templateID), "pool": "test", "storage": "disks"}
	fill := func(text string) string {
		for name, value := range names {
			text = strings.ReplaceAll(text, "{"+name+"}", value)
		}
		return text
	}
	for _, step := range steps {
		params := url.Values{}
		for name, value := range step.Params {
			params.Set(name, fill(fmt.Sprint(value)))
		}
		var status int
		var answer struct{ Data any }
		for range 50 {
			r := httptest.NewRequest(step.Method, "https://proxmox.example.com/api2/json"+fill(step.Path)+"?"+params.Encode(), nil)
			r.Header.Set("Authorization", "PVEAPIToken="+apiToken+step.Token)
			w := httptest.NewRecorder()
			fake.ServeHTTP(w, r)
			status, answer.Data = w.Code, nil
			if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
			if !step.Wait || status == step.Status && differ(answer.Data, step.Answer.Data) == "" {
				break
			}
		}
		if status != step.Status {
			t.Errorf("%s: the status is %d, and not %d", step.When, status, step.Status)
		} else if why := differ(answer.Data, step.Answer.Data); why != "" {
			t.Errorf("%s: %s", step.When, why)
		}
		if step.Save != "" {
			names[step.Save], _ = answer.Data.(string)
		}
	}
}

// same are the fields that the program reads, and whose values do not depend on the machine.
var same = map[string]bool{"status": true, "exitstatus": true, "description": true, "template": true, "cores": true, "memory": true}

// differ says where the form of the two differs, or a value that the program reads.
func differ(fake, real any) string {
	if fmt.Sprintf("%T", fake) != fmt.Sprintf("%T", real) {
		return fmt.Sprintf("%v is not of the same type as %v", fake, real)
	}
	switch fake := fake.(type) {
	case []any:
		real := real.([]any)
		if len(fake) != len(real) {
			return fmt.Sprintf("%v has not as many entries as %v", fake, real)
		}
		for i := range fake {
			if why := differ(fake[i], real[i]); why != "" {
				return why
			}
		}
	case map[string]any:
		for name, value := range fake {
			other, ok := real.(map[string]any)[name]
			if !ok {
				return fmt.Sprintf("Proxmox does not give %q", name)
			}
			if why := differ(value, other); why != "" {
				return name + ": " + why
			}
			// The fake gives no state in the pool, since the one there can be old.
			if same[name] && value != other && value != "unknown" {
				return fmt.Sprintf("%s is %q, and not %q", name, value, other)
			}
		}
	}
	return ""
}
