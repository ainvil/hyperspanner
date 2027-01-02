// Command fake-backend is a backend for tests (server/docs/backend.md), whose machines are files in the folder FAKE_BACKEND_DIR:
//
//   - <id>.json is a machine, which a delete removes, and <id>.token the last token that it got.
//   - <id>.on is there while a test runs a real runner for the machine.
//     A start of a stopped machine waits until the test has ended the runner and removed the file, so that the machine never skips a stop.
//   - calls has a line for each action, such as `create <id>`.
//   - clones has a line for each machine that was made.
//   - overlaps has a line for each action that began while another one ran for the same machine.
//   - env has the program's variables.
//
// A test has an action go wrong with the file fault, as in `create made exit`: an action, a step and how it ends.
// The steps of a create are begun, made, started and done, and the other actions have the first and the last.
// It takes a second longer (slow), or ends with an error at once (fail) or after a second (late), without an answer (exit), or only when somebody ends it (hang), which the file hanging shows.
// A fault happens once, but one with a fourth word, such as `always`, stays.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type machine struct {
	ID    string         `json:"id"`
	State string         `json:"state"`
	Size  map[string]int `json:"size"`
}

type request struct {
	Version                   int
	Action, ID, Server, Token string
	Size                      map[string]int
}

var (
	dir = os.Getenv("FAKE_BACKEND_DIR")
	q   request
)

func main() {
	must(os.WriteFile(filepath.Join(dir, "env"), []byte(strings.Join(os.Environ(), "\n")), 0o600))
	must(json.NewDecoder(os.Stdin).Decode(&q))
	if q.Version != 1 {
		log.Fatal("another version")
	}
	// A backend should not do this, and the server still keeps the token to itself.
	log.Printf("begins %s %s with the token %s", q.Action, q.ID, q.Token)
	note("calls", q.Action+" "+q.ID)
	if q.ID != "" {
		// The lock ends with the program, however that ends.
		lock, err := os.OpenFile(filepath.Join(dir, q.ID+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
		must(err)
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			note("overlaps", q.Action+" "+q.ID)
		}
		defer lock.Close()
	}
	step("begun")
	m, err := read(q.ID)
	var machines []machine
	switch q.Action {
	case "list":
		machines = list()
	case "create":
		if err != nil {
			m = machine{ID: q.ID, State: "stopped", Size: q.Size}
			write(m)
			note("clones", q.ID)
		}
		step("made")
		m.State = "running"
		write(m)
		step("started")
		must(os.WriteFile(filepath.Join(dir, q.ID+".token"), []byte(q.Server+"\n"+q.Token), 0o600))
	case "start", "stop":
		if err != nil {
			end("there is no such machine")
		}
		for q.Action == "start" && m.State == "stopped" && isOn(q.ID) {
			time.Sleep(10 * time.Millisecond)
		}
		m.State = map[string]string{"start": "running", "stop": "stopped"}[q.Action]
		write(m)
	case "delete":
		if err := os.Remove(filepath.Join(dir, q.ID+".json")); !errors.Is(err, os.ErrNotExist) {
			must(err)
		}
	default:
		end("there is no action " + q.Action)
	}
	step("done")
	answer := map[string]any{"version": 1}
	if q.Action == "list" {
		answer["machines"] = machines
	}
	must(json.NewEncoder(os.Stdout).Encode(answer))
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func end(reason string) {
	must(json.NewEncoder(os.Stdout).Encode(map[string]any{"version": 1, "error": reason}))
	os.Exit(1)
}

func step(name string) {
	text, err := os.ReadFile(filepath.Join(dir, "fault"))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	must(err)
	fault := strings.Fields(string(text))
	if len(fault) < 3 || fault[0] != q.Action || fault[1] != name {
		return
	}
	if len(fault) == 3 {
		os.Remove(filepath.Join(dir, "fault"))
	}
	switch fault[2] {
	case "slow":
		time.Sleep(time.Second)
	case "late":
		time.Sleep(time.Second)
		end("it failed late at " + name)
	case "fail":
		end("it failed at " + name + " with the token " + q.Token)
	case "exit":
		log.Fatal("it broke at " + name)
	case "hang":
		note("hanging", name)
		time.Sleep(time.Hour)
	}
}

func note(file, line string) {
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	must(err)
	_, err = fmt.Fprintln(f, line)
	must(err)
	must(f.Close())
}

func list() []machine {
	machines := []machine{}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	must(err)
	for _, file := range files {
		if m, err := read(strings.TrimSuffix(filepath.Base(file), ".json")); err == nil {
			machines = append(machines, m)
		}
	}
	return machines
}

func isOn(id string) bool {
	_, err := os.Stat(filepath.Join(dir, id+".on"))
	return err == nil
}

func read(id string) (m machine, err error) {
	text, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(text, &m)
}

// write replaces the file in one step, since a list can read it at the same time.
func write(m machine) {
	text, err := json.Marshal(m)
	must(err)
	file := filepath.Join(dir, m.ID+".json")
	must(os.WriteFile(file+".new", text, 0o600))
	must(os.Rename(file+".new", file))
}
