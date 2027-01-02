package server

import (
	"context"
	"net/http"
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
	answerCall(w, r, readCall, func(ctx context.Context, body []byte) ([]byte, error) {
		return s.callMachine(ctx, owner, r.PathValue("id"), r.PathValue("machine"), r.URL.Query().Get("wake") == "true", body)
	})
}

func (s *server) callMachine(ctx context.Context, owner, plugin, machine string, wake bool, body []byte) ([]byte, error) {
	hash, err := runningHash(ctx, s.store.db, owner, plugin, ofMachine)
	if err != nil {
		return nil, err
	}
	c, err := s.runnerForParts(ctx, owner, machine, wake)
	if err != nil {
		return nil, err
	}
	return c.callProgram(ctx, plugin, hash, body, refusedNotConnected)
}

func (s *server) runnerForParts(ctx context.Context, owner, machine string, wake bool) (*runnerLink, error) {
	return s.runnerFrom(ctx, owner, machine, wake, runsParts, refusedNoParts)
}

// runnerFrom returns the connection of a machine's runner, and refuses with tooOld if the runner is from before the version v.
// With wake, a machine that sleeps starts, as reach says.
func (s *server) runnerFrom(ctx context.Context, owner, machine string, wake bool, v int, tooOld error) (c *runnerLink, err error) {
	m, err := s.store.machine(ctx, owner, machine)
	if err != nil {
		return nil, err
	}
	err = s.reach(ctx, m, wake, func() error {
		if c = s.runners.get(m.ID); c == nil {
			return s.notConnected(m)
		}
		if c.v < v {
			return tooOld
		}
		return nil
	})
	return c, err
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
