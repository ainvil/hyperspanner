package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// What plugins bring for the agents: a folder that pi loads in each session, and tools, which the server part or the machine part answers.
// The runner asks for both when pi starts (runner/internal/runner/agentparts.go).

func (s *server) agentParts(w http.ResponseWriter, r *http.Request, m Machine) {
	list, err := s.store.parts(r.Context(), m.owner, ofAgent)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"parts": list})
}

func (s *server) agentCode(w http.ResponseWriter, r *http.Request, m Machine) {
	archive, err := s.store.partCode(r.Context(), m.owner, ofAgent, r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Write(archive)
}

// mayUse says whether the agents on a machine can use a tool. A server part can reach more than a machine that may not reach the others.
func (m Machine) mayUse(t bundle.Tool) bool {
	return t.Part == bundle.OfMachine || t.Harmless || m.ReachesOthers
}

// agentTools lists the tools that the agents on the machine can use.
func (s *server) agentTools(w http.ResponseWriter, r *http.Request, m Machine) {
	plugins, err := s.store.pluginTools(r.Context(), m.owner)
	if err != nil {
		fail(w, err)
		return
	}
	list := []wire.Tool{}
	for _, p := range plugins {
		for _, t := range p.tools {
			if m.mayUse(t) {
				list = append(list, wire.Tool{Plugin: p.id, Name: t.Name, Description: t.Description, Arguments: t.Arguments})
			}
		}
	}
	answer(w, http.StatusOK, map[string]any{"tools": list})
}

// callTool has a part of a plugin answer an agent on the machine. A machine part answers on this same machine.
func (s *server) callTool(w http.ResponseWriter, r *http.Request, m Machine) {
	answerCall(w, r, readCallBody, func(ctx context.Context, body []byte) ([]byte, error) {
		var q struct {
			Session   string
			Arguments json.RawMessage
		}
		if json.Unmarshal(body, &q) != nil || !validSession.MatchString(q.Session) || q.Arguments == nil {
			return nil, refusedRequest
		}
		if len(q.Arguments) > wire.MaxCallBytes {
			return nil, refusedTooLong
		}
		plugin := r.PathValue("id")
		// The list that the agent has can be old, in all that follows.
		t, err := s.store.pluginTool(ctx, m.owner, plugin, r.PathValue("tool"))
		if err != nil {
			return nil, err
		}
		if !m.mayUse(t) {
			return nil, refusedNoPermission
		}
		if err := t.Check(q.Arguments); err != nil {
			// The agent reads this, and can call the tool again.
			return nil, &refusal{http.StatusBadRequest, "bad_arguments", "The arguments do not fit the tool: " + strings.ToValidUTF8(err.Error(), "")}
		}
		call, err := wire.JSONWith(map[string]any{"function": t.Name, "by": wire.Caller{Machine: m.ID, Session: q.Session}}, "args",
			append(append(json.RawMessage{'['}, q.Arguments...), ']'))
		if err != nil {
			return nil, err
		}
		if t.Part == bundle.OfServer {
			return s.callPart(ctx, m.owner, plugin, call)
		}
		return s.callMachine(ctx, m.owner, plugin, m.ID, false, call)
	})
}

// What the database has of the tools.

type toolsOf struct {
	id    string
	tools []bundle.Tool
}

// pluginTools returns the tools whose part can run, by the plugins that have any.
func (s *store) pluginTools(ctx context.Context, owner string) ([]toolsOf, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, `+runningTools+` FROM `+runningPlugins+` WHERE json_typeof(tools) = 'array' ORDER BY created, id`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p toolsOf, err error) {
		err = row.Scan(&p.id, &p.tools)
		return p, err
	})
}

// runningTools are the tools of the parts that run, each after the person's yes.
const runningTools = `(
	SELECT coalesce(json_agg(t), '[]') FROM json_array_elements(tools) t
	WHERE t->>'part' = '` + string(ofServer) + `' AND server_hash IS NOT NULL AND server_yes
		OR t->>'part' = '` + string(ofMachine) + `' AND machine_hash IS NOT NULL AND machine_yes)`

func (s *store) pluginTool(ctx context.Context, owner, plugin, name string) (bundle.Tool, error) {
	var tools []bundle.Tool
	err := s.db.QueryRow(ctx, `SELECT `+runningTools+` FROM `+runningPlugins+` WHERE id = $2 AND json_typeof(tools) = 'array'`, owner, plugin).Scan(&tools)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return bundle.Tool{}, err
	}
	for _, t := range tools {
		if t.Name == name {
			return t, nil
		}
	}
	return bundle.Tool{}, refusedNoTool
}
