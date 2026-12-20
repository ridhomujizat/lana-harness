package agent

import (
	"encoding/json"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestIsQuietNoUpdate(t *testing.T) {
	for _, quiet := range []string{"", "   ", "NO_UPDATE", "no_reply", "[no update]", "No Update"} {
		if !isQuietNoUpdate(quiet) {
			t.Fatalf("expected %q to be treated as quiet no-update", quiet)
		}
	}
	for _, loud := range []string{"Build failed on main", "Updated 2 tickets."} {
		if isQuietNoUpdate(loud) {
			t.Fatalf("expected %q to be treated as meaningful update", loud)
		}
	}
}

func TestQuietTurnPayloadRoundTrip(t *testing.T) {
	startRaw, err := json.Marshal(core.TurnStart{V: 1, TurnID: "t1", Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	var start core.TurnStart
	if err := json.Unmarshal(startRaw, &start); err != nil {
		t.Fatal(err)
	}
	if !start.Quiet {
		t.Fatalf("expected Quiet=true, got %+v", start)
	}

	endRaw, err := json.Marshal(core.TurnEnd{V: 1, TurnID: "t1", Reason: "end_turn", Quiet: true, Hidden: true})
	if err != nil {
		t.Fatal(err)
	}
	var end core.TurnEnd
	if err := json.Unmarshal(endRaw, &end); err != nil {
		t.Fatal(err)
	}
	if !end.Quiet || !end.Hidden {
		t.Fatalf("expected Quiet=true Hidden=true, got %+v", end)
	}
}
