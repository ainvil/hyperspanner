package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// The machine part of a plugin runs on each machine that an app part or the server part calls it on (runner/internal/runner/machineparts.go).

// machineParts lists what the machine's runner can run.
func (s *server) machineParts(w http.ResponseWriter, r *http.Request, m Machine) {
	list, err := s.store.parts(r.Context(), m.owner, ofMachine)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"parts": list})
}

func (s *server) machineCode(w http.ResponseWriter, r *http.Request, m Machine) {
	code, err := s.store.partCode(r.Context(), m.owner, ofMachine, r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		fail(w, err)
		return
	}
	answerCode(w, code)
}

func (s *server) giveMachineCall(w http.ResponseWriter, r *http.Request, m Machine) {
	s.runners.get(m.ID).giveCall(w, r)
}

func (s *server) takeMachineAnswer(w http.ResponseWriter, r *http.Request, m Machine) {
	s.runners.get(m.ID).takeAnswer(w, r)
}

func (s *server) takeMachineLog(w http.ResponseWriter, r *http.Request, m Machine) {
	s.runners.get(m.ID).takeLog(w, r)
}

func (s *server) callMachinePart(w http.ResponseWriter, r *http.Request, app App) {
	s.callOnMachine(w, r, app.owner)
}

// callFromPluginHost is the same for a server part, which the plugin host names.
func (s *server) callFromPluginHost(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.callOnMachine(w, r, h.owner)
}

// callOnMachine has the machine part of a plugin answer a call, on the machine in the address. The answer is as that of a server part.
func (s *server) callOnMachine(w http.ResponseWriter, r *http.Request, owner string) {
	plugin := r.PathValue("id")
	answerCall(w, r, func(ctx context.Context, body []byte) ([]byte, error) {
		hash, err := runningHash(ctx, s.store.db, owner, plugin, ofMachine)
		if err != nil {
			return nil, err
		}
		c, err := s.runnerForParts(ctx, owner, r.PathValue("machine"), r.URL.Query().Get("wake") == "true")
		if err != nil {
			return nil, err
		}
		return c.callProgram(ctx, plugin, hash, body, refusedNotConnected)
	})
}

// runnerForParts returns the connection of a machine's runner. With wake, a machine that sleeps starts, and refusedWaking says to ask again.
func (s *server) runnerForParts(ctx context.Context, owner, machine string, wake bool) (*runnerLink, error) {
	m, err := s.store.machine(ctx, owner, machine)
	if err != nil {
		return nil, err
	}
	if s.backend.has(m) {
		if err := s.backend.admit(ctx, m, wake); err != nil {
			return nil, err
		}
	}
	c := s.runners.get(m.ID)
	if c == nil {
		err := s.notConnected(m)
		if wake && s.backend.has(m) && errors.Is(err, refusedNotConnected) && s.backend.starts(ctx, m.ID) {
			err = refusedWaking
		}
		return nil, err
	}
	if c.v < runsParts {
		return nil, refusedNoParts
	}
	return c, nil
}

// machinePartLog has the machine's runner send the log of a plugin's machine part. It does not wake a machine.
func (s *server) machinePartLog(w http.ResponseWriter, r *http.Request, app App) {
	c, err := s.runnerForParts(r.Context(), app.owner, r.PathValue("machine"), false)
	if err != nil {
		fail(w, err)
		return
	}
	c.sendLog(w, r, refusedNotConnected, refusedNoAnswer)
}

// updateFromMachine passes on an update of a machine part, if the plugin has one that can run.
// Any program on the machine can use the key of its runner, so the app gets the machine with the update.
func (s *server) updateFromMachine(m Machine, plugin string, value json.RawMessage) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := runningHash(ctx, s.store.db, m.owner, plugin, ofMachine); err != nil {
		slog.Warn("an update of a plugin does not count", "plugin", plugin, "machine", m.ID, "error", err)
		return
	}
	s.updates.send(m.owner, plugin, m.ID, value)
}
