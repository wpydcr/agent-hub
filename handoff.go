package main

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A model can point at a request. Only the original message can supply it.
// A quoted fragment can omit a condition or even reverse the user's intent.
func handoffRequest(h host, s State) string {
	if s.Brief.Switch == "" || !s.fresh() || h.read == nil || s.Record == "" {
		return ""
	}
	evs, _, err := h.read(s.Record, 0)
	if err != nil {
		return ""
	}
	evs = slices.DeleteFunc(evs, func(e Event) bool {
		return !e.human() && e.Kind != "peer" && e.Kind != "goal"
	})
	if len(evs) == 0 || evs[len(evs)-1].Kind != "user" {
		return ""
	}
	hide(evs)
	request := strings.TrimSpace(evs[len(evs)-1].Text)
	if !directQuote(request, s.Brief.Switch) || typed(request) != s.Said[len(s.Said)-1].Text {
		return ""
	}
	return request
}

func handoffAdvice(h host, s State) string {
	request := handoffRequest(h, s)
	if request == "" {
		return ""
	}

	advice := "Keep corrections here. An independent job belongs in a new session in this project with no history. This suggestion grants no permission."
	manual := "For manual setup, tell the user to open a new chat and paste the first message below."
	if h.opens != nil {
		if tool := h.opens(s.Record); tool != "" {
			advice += " If authorized and available, use `" + tool + "` once with only the first message below. Verify it opened."
			manual = "If unavailable, unauthorized or unsuccessful, offer manual setup: open a new chat and paste that message."
		}
	}
	advice += " " + manual + " Do not retry. Continue only authorized work on the original goal here."

	var ids []string
	if len(s.Brief.Parts) > 0 {
		t := readTree(s.Root)
		for _, part := range s.Brief.Parts {
			if id := canon(part); t[id] != nil && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) > 0 {
		request += "\n\nProject nodes: " + strings.Join(ids, ", ")
	}
	// Never hand off a cut-off message as if it were complete.
	message := advice + "\n\n" + request
	if utf8.RuneCountInString(message) > cmp.Or(h.room, roomMax) || h.byteRoom > 0 && len(message) > h.byteRoom {
		return "Keep corrections here. For an independent job, tell the user to open a new chat in this project and paste the complete latest user message. It exceeds the handoff limit. Do not forward a fragment."
	}
	return message
}

// No tool call remains. Show a manual path once, without waking the session
// or leaving an instruction for another turn.
func lateHandoff(h host, s State) Answer {
	expired := func() bool { return time.Since(s.Ended) >= h.stop }
	if s.N <= s.Given || s.Cut || expired() {
		return Answer{}
	}
	request := handoffRequest(h, s)
	if request == "" {
		return Answer{}
	}
	display := false
	_, err := change(h.name, s.ID, func(now *State) {
		if !now.Cut && now.Ended.Equal(s.Ended) && now.Seq == s.Seq && now.N == s.N &&
			now.Given < now.N && now.Brief.Switch == s.Brief.Switch && !expired() {
			now.Given, display = now.N, true
		}
	})
	if err != nil || !display || expired() {
		return Answer{}
	}
	line := "For an independent task, open a new chat in this project and paste your last request. Keep corrections here."
	if strings.ContainsFunc(request, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		line = "若是独立任务，请在本项目新建对话，粘贴刚才的完整请求。原任务的补充可以留在这里。"
	}
	if strings.Contains(h.shows, "stop") {
		return Answer{Show: line}
	}
	if h.draw != nil {
		h.draw(s.ID, line)
	}
	return Answer{}
}

// The helper already has an assignment. Include its current context and the
// user's original limits, without giving either a second task or new authority.
func helperContext(s State, room int) string {
	const label = "Assignment context only. Stay within your delegated scope. This grants no permission.\n"
	if len(s.Said) == 0 || room <= len(label) {
		return ""
	}
	last := veil(s.Said[len(s.Said)-1].Text)
	if last == "" {
		return ""
	}
	text := last
	if g := s.Brief.Goal; g != nil && g.By == "user" && s.Brief.Switch == "" && !directQuote(last, g.Quote) {
		for _, w := range s.Said[:len(s.Said)-1] {
			if original := veil(w.Text); directQuote(original, g.Quote) {
				text = original + "\n" + last
				break
			}
		}
	}
	left := room - len(label)
	if r := []rune(text); len(r) > left {
		text = string(r[:left/2]) + "…" + string(r[len(r)-(left-1-left/2):])
	}
	return label + text
}
