package main

import (
	"testing"
	"time"
)

// A session that was copied from another one has goals of its own. One whose memory was cut down goes on with those it had.
func TestGoalIgnoresForkRetainsCompact(t *testing.T) {
	const old = "Restore the violin"
	const now = "Book the ferry"
	store := shelf(t.TempDir())
	first := ccTyped("u1", old, time.Hour)
	store.put("music", first)
	fork := store.put("trip", first, ccComes(`{"id":"music","via":"fork"}`), ccTyped("u2", now, time.Minute))
	compacted := store.put("continued", ccComes(`{"id":"trip","via":"compact"}`))
	cc := claude
	cx := cxSample(t, asJSON(cxObject{"type": "session_meta", "timestamp": time.Now().Add(-time.Minute), "payload": cxObject{"forked_from_id": "music"}}), asJSON(cxSaid(time.Now().Add(-time.Hour), old)), asJSON(cxSaid(time.Now(), now)))
	for _, test := range []struct {
		h    host
		path string
	}{{cc, fork}, {cc, compacted}, {codex, cx}} {
		s := State{Host: test.h.name, Model: "small", Record: test.path}
		evs, err := readHere(test.h, s.Record)
		if err != nil || len(evs) != 1 || evs[0].Text != now {
			t.Errorf("record from %s: %+v %v", test.h.name, evs, err)
		}
	}
}
