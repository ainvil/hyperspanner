package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// maxTranscript is how many bytes an answer of read_session or list_sessions has at most. Pi cuts a longer one in the middle.
const maxTranscript = 20_000

// maxHeader is the part of it that is kept for the lines above the messages.
const maxHeader = 2000

// item is what read_session shows of an item of the timeline (host/docs/protocol.md, "Item").
type item struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	From        string `json:"from"`
	FromSession *ref   `json:"fromSession"`
	FromPlugin  string `json:"fromPlugin"`
	Time        int64  `json:"ts"`     // in ms
	Images      any    `json:"images"` // of a user's message, how many
	Skills      []struct {
		Command string `json:"command"`
	} `json:"skills"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

// written is the text of a user's message, with the skills in front of it.
func (i item) written() string {
	var parts []string
	for _, s := range i.Skills {
		parts = append(parts, s.Command)
	}
	if i.Text != "" {
		parts = append(parts, i.Text)
	}
	return strings.Join(parts, " ")
}

// block returns the item as text, or an empty one if the agent's reader does not need it.
func (i item) block() string {
	switch i.Kind {
	case "user":
		who := "The person"
		if i.FromSession != nil {
			who = fmt.Sprintf("Session %s (%s)", i.FromSession.Session, i.From)
			if m := i.FromSession.Machine; m != "" {
				who = fmt.Sprintf("Session %s on the machine %s (%s)", i.FromSession.Session, m, i.From)
			}
		} else if i.FromPlugin != "" {
			who = "The plugin " + i.FromPlugin
		} else if i.From != "" {
			who = i.From
		}
		var parts []string
		if text := i.written(); text != "" {
			parts = append(parts, text)
		}
		if n, _ := i.Images.(float64); n > 0 {
			parts = append(parts, fmt.Sprintf("(with %.0f images)", n))
		}
		return who + ":\n" + strings.Join(parts, " ")
	case "assistant":
		text := i.Text
		if i.Error != "" {
			text = strings.TrimSpace(text + "\nError: " + i.Error)
		}
		if text == "" {
			return ""
		}
		return "The agent:\n" + text
	case "tool":
		return fmt.Sprintf("Tool call (%s): %s", i.Status, i.Title)
	case "notice", "custom":
		return "Notice: " + i.Text
	}
	return "" // what the agent thinks
}

// place is where a text ends: at this byte of an item's block.
// A message only grows at its end, so the place stays the same while the session goes on.
// The status of a tool call moves its title by a few bytes, but a tool call is almost never longer than an answer.
// The items of the session's next host have other IDs, so a place also names the host by when it started.
type place struct {
	host   int64
	offset int
	item   string
}

func (p place) String() string { return fmt.Sprintf("%d-%d-%s", p.host, p.offset, p.item) }

func parsePlace(s string) (place, error) {
	var p place
	if _, err := fmt.Sscanf(s, "%d-%d-%s", &p.host, &p.offset, &p.item); err != nil || p.offset < 0 {
		return place{}, errors.New("`before` has to be as the last answer of read_session named it")
	}
	return p, nil
}

// transcript returns the end of the items' text before a place, or before the end if there is no place, with at most limit bytes.
// It has whole items, unless the last one alone is longer.
// If there is text before it, earlier says where. If the items do not reach back far enough, ok is false.
func transcript(items []item, before *place, limit int) (text string, earlier *place, ok bool) {
	last := len(items) - 1
	if before != nil {
		if last = slices.IndexFunc(items, func(i item) bool { return i.ID == before.item }); last < 0 {
			return "", nil, false
		}
	}
	for n := last; n >= 0; n-- {
		block := items[n].block()
		if before != nil && n == last {
			block = block[:min(before.offset, len(block))]
		}
		switch {
		case block == "":
		case text == "" && len(block) > limit:
			cut := len(block) - limit + len("…")
			for !utf8.RuneStart(block[cut]) {
				cut++
			}
			return "…" + block[cut:], &place{offset: cut, item: items[n].ID}, true
		case text == "":
			text = block
		case len(block)+len("\n\n")+len(text) > limit:
			return text, &place{offset: len(block), item: items[n].ID}, true
		default:
			text = block + "\n\n" + text
		}
	}
	return text, nil, false
}

func (t *tools) readSession(ctx context.Context, in readArgs) (string, error) {
	var before *place
	if in.Before != "" {
		p, err := parsePlace(in.Before)
		if err != nil {
			return "", err
		}
		before = &p
	}
	c, err := t.reachMachine(ctx, in.Machine)
	if err != nil {
		return "", err
	}
	defer c.close()
	e, err := c.session(in.Session)
	if err != nil {
		return "", err
	}
	if !e.Open {
		return "", errClosed
	}
	host, s, err := c.attach(in.Session)
	if err != nil {
		return "", err
	}
	if before != nil && before.host != host {
		return "", errNoPlace
	}
	items, hasOlder := s.Items, s.HasOlder
	text, earlier, ok := transcript(items, before, maxTranscript-maxHeader)
	for !ok && hasOlder && len(items) > 0 {
		b, err := c.request(in.Session, map[string]any{"op": "history", "before": items[0].ID, "limit": 500})
		if err != nil {
			return "", err
		}
		var page struct {
			Items    []item `json:"items"`
			HasOlder bool   `json:"hasOlder"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return "", err
		}
		items, hasOlder = append(page.Items, items...), page.HasOlder && len(page.Items) > 0
		text, earlier, ok = transcript(items, before, maxTranscript-maxHeader)
	}
	if before != nil && !slices.ContainsFunc(items, func(i item) bool { return i.ID == before.item }) {
		return "", errNoPlace
	}
	header := "State: " + stateOf(e) + "."
	if d := s.State.Dialog; d != nil {
		header += " It asks the person: " + firstBytes(d.Title, 1000)
	}
	if earlier != nil {
		earlier.host = host
		header += fmt.Sprintf("\nThere is earlier text: call read_session with `before` %q.", earlier)
	}
	if text == "" {
		text = "There are no messages."
	}
	return header + "\n\n" + text, nil
}

var errNoPlace = errors.New("the session does not have this place any more. Call read_session without `before`")

// firstBytes returns the start of a text, without half a character at its end.
func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
