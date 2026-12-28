package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// A review belongs to one reply. It never becomes a brief for the next turn.
type review struct {
	Leave                  *bool
	Paused                 bool
	Quote, Missing, Action string
	Admission              string
	source                 string
}

// Track the instruction that was quoted. A different excerpt, or a
// paraphrase of the same gap, does not make it a new assignment.
func instruction(sources []Event, quote string) string {
	for _, e := range sources {
		if directQuote(e.Text, quote) {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(e.Text)))
		}
	}
	return ""
}

func gapID(missing string) string {
	return fmt.Sprintf("gap/%x", sha256.Sum256([]byte(squeeze(missing))))
}

// Reviewers may quote rendered bold text. Never relax the match on the
// assignment itself, which must come from the original request.
func admits(reply, quote string) bool {
	plain := func(s string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(s, "**", "")), "")
	}
	return directQuote(reply, quote) || directQuote(plain(reply), plain(quote))
}

func (r *review) read(raw string, sources []Event) error {
	if json.Unmarshal([]byte(raw), r) != nil || r.Leave == nil {
		return errors.New("no stop verdict")
	}
	if *r.Leave {
		return nil
	}
	r.Quote = strings.TrimSpace(r.Quote)
	r.Missing = strings.TrimSpace(r.Missing)
	r.Action = strings.TrimSpace(r.Action)
	r.source = instruction(sources, r.Quote)
	if r.Paused || r.Missing == "" || r.Action == "" || r.source == "" {
		return errors.New("no quoted assignment and actionable gap")
	}
	return nil
}

// Only outside input and recorded results can change the evidence. A
// proposed action, an assistant reply or a timer cannot renew a review.
func evidence(evs []Event) (key string, latest time.Time) {
	digest := sha256.New()
	enc := json.NewEncoder(digest)
	for _, e := range evs {
		result := (e.acts() || e.Kind == "read" || e.Kind == "tool") && (e.OK != nil || e.Out != "")
		if result || e.human() || e.Kind == "goal" && e.From == "user" || e.Kind == "peer" || e.Kind == "report" {
			enc.Encode(e)
			if e.At.After(latest) {
				latest = e.At
			}
		}
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), latest
}

// Only the hook that owns this reply can use its verdict. Waiting for the
// assignment and reviewing the reply share the host's deadline.
func judged(h host, c Call, s State) (a Answer) {
	until := time.Now().Add(h.stop)
	mine := s.Ended
	moved := func(now State) bool { return now.Cut || !now.Ended.Equal(mine) }
	think(s)
	s = await(h, s, h.stop, func(now State) bool { return moved(now) || c.over() || len(now.News) == 0 })
	if moved(s) || c.over() || len(s.News) > 0 || !time.Now().Before(until) {
		return a
	}
	if s.Fails > 0 {
		change(h.name, s.ID, func(now *State) {
			if !moved(*now) && now.Why != "" {
				a.Show = "agent-hub could not check this turn: " + now.Why
				now.Why = ""
			}
		})
		return a
	}
	if s.Brief.Switch != "" {
		return lateHandoff(h, s)
	}
	if s.Done || s.Brief.Goal == nil && !s.Brief.idle() {
		return a
	}
	if limit := time.Now().Add(answerMax); limit.Before(until) {
		until = limit
	}
	ctx, cancel := context.WithDeadline(context.Background(), until)
	defer cancel()
	stale := func(now State) bool {
		return moved(now) || now.Seq != s.Seq || c.over() || ctx.Err() != nil
	}
	var r review
	err := reviewReply(ctx, h, s, c.Text, &r, stale)
	if c.over() || ctx.Err() != nil || errors.Is(err, errStale) {
		return a
	}
	outcome := "superseded"
	grow := false
	_, writeErr := change(h.name, s.ID, func(now *State) {
		if stale(*now) {
			return
		}
		now.Given = now.N
		if err != nil {
			// A failed reply review cannot invalidate the assignment or
			// schedule a retry in another turn.
			outcome = "failed: " + err.Error()
			return
		}
		now.Looked, now.Saw, now.Busy = time.Now(), time.Now(), 0
		if *r.Leave && s.Brief.idle() {
			outcome = "answered"
			return
		}
		now.Done = *r.Leave && !r.Paused
		now.Lacks = nil
		grow = now.Done || now.Acted.After(now.Grew) && time.Since(now.Grew) > time.Hour
		if now.Done {
			outcome = "accepted"
			return
		}
		if r.Paused {
			outcome = "paused"
			return
		}
		now.Lacks = []Demand{{Must: r.Missing, Quote: r.Quote, There: "no"}}
		gap := gapID(r.Missing)
		if slices.Contains(now.Feedback, r.source) || slices.Contains(now.Feedback, gap) {
			outcome = "still missing after feedback"
			return
		}
		now.Feedback = append(now.Feedback, r.source, gap)
		now.woken()
		outcome = "returned missing work"
		a.Wake = "agent-hub: “" + r.Quote + "”\n" + r.Missing + "\n" + r.Action + "\nStay within the original permissions. Do not answer this hook or repeat the previous reply."
	})
	if writeErr != nil {
		return Answer{}
	}
	note(s.name() + " stop: " + outcome)
	if grow {
		launch("grow", h.name, s.ID)
	}
	return a
}

func reviewReply(ctx context.Context, h host, s State, last string, r *review, stale func(State) bool) error {
	// The reply can arrive before it appears in the record. Cover it with
	// the same secrets, in memory, during the single read of the record.
	last = veil(last)
	evs, err := readHere(h, s.Record, &last)
	if err != nil {
		return err
	}
	sources := assignments(evs)
	key, latest := evidence(evs)
	// Claim the evidence before asking. Even a timeout or an interrupted
	// review consumes this opportunity. No answer is kept for a later hook.
	claimed := false
	_, err = change(h.name, s.ID, func(now *State) {
		if stale(*now) || now.Reviewed == key {
			return
		}
		if now.Reviewed == "" && now.Woken != 0 { // before evidence was stored
			for _, d := range now.Lacks {
				if id := instruction(sources, d.Quote); id != "" {
					now.Feedback = append(now.Feedback, id, gapID(d.Must))
				}
			}
			now.Reviewed = key
			if !latest.After(now.Woke) {
				return
			}
		}
		now.Reviewed, now.Given, claimed = key, now.N, true
	})
	if err != nil || !claimed {
		return errStale
	}
	// An empty stop is also current. Never substitute a previous reply.
	if strings.TrimSpace(last) == "" {
		last = ""
	}
	evs = append(evs, Event{Kind: "say", Text: last})
	m := Material{Events: evs, Goal: s.Brief.Goal, Looked: s.Saw, OpenedBy: firstOf(s.Up, "user"), Project: projectContext(s, readTree(s.Root)), Followup: s.Brief.Goal != nil && s.Brief.idle()}
	// Pair activity with this session's last confirmed message. Never import
	// another session's conversation, even if it works on the same project.
	sent := map[string]string{}
	for _, e := range evs {
		if e.Kind == "dispatch" && e.Work == "message" && e.OK != nil && *e.OK && e.To != "" {
			sent[e.To] = e.Text
		}
	}
	for _, child := range recent() {
		if child.Host != s.Host || child.ID == s.ID || child.Up == "" || s.Record == "" {
			continue
		}
		if !samePath(child.Up, s.Record) {
			if !s.launched(child) {
				continue
			}
			a, err := os.Stat(s.Record)
			b, other := os.Stat(child.Up)
			if err != nil || other != nil || !os.SameFile(a, b) {
				continue
			}
		}
		var activity string
		switch {
		case child.Cut:
			activity = "interrupted"
		case !child.works():
			activity = "stopped " + ago(child.Ended)
		case time.Since(child.Active) < hangs:
			activity = "active " + ago(child.Active)
		default:
			continue
		}
		if text := sent[child.ID]; text != "" {
			activity += fmt.Sprintf(" | parent sent %q", short(veil(text), stepsMax, 0))
		}
		m.Below = append(m.Below, activity)
	}
	slices.Sort(m.Below)
	if st, e := os.Stat(firstOf(s.Dir, s.Root)); e == nil {
		m.Writable = st.Mode().Perm()&0o200 != 0
	}
	prompt := stopPrompt
	if m.Goal == nil {
		prompt += "\n" + answerCheck
	}
	_, err = ask(ctx, h, s, "low", prompt, m.minimalText(atStop), func(raw string) error {
		if m.Goal == nil {
			// A tentative opening classification cannot excuse a partial
			// delivery. Only the current request can supply the assignment.
			return r.read(raw, sources[max(0, len(sources)-1):])
		}
		if !m.Followup {
			return r.read(raw, sources)
		}
		// A question can expose a gap in existing work but cannot create it.
		if err := r.read(raw, sources[:max(0, len(sources)-1)]); err != nil {
			return err
		}
		if !*r.Leave && !admits(last, r.Admission) {
			return errors.New("no admission in the answer")
		}
		return nil
	}, func() bool {
		return stale(readState(statePath(h.name, s.ID)))
	})
	return err
}
