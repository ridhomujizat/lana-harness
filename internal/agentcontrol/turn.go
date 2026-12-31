package agentcontrol

import (
	"context"
	"fmt"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

const (
	// turnSettle is how long after typing the input box is still watched for
	// the message once a turn was seen. A tool that is still loading can show
	// the text late, without the Enter that came with it.
	turnSettle = 1500 * time.Millisecond
	// enterGap is the pause between two tries to send a text that is still in
	// the input box, and maxEnters the most tries.
	enterGap  = time.Second
	maxEnters = 5
	// turnWait is how long an idle coding agent may show no turn after a
	// message was typed. Then it is reported as failed, never as finished.
	turnWait = 60 * time.Second
)

// typedTurn is a message Lana typed whose turn was not seen to start yet. A
// coding agent with one is never Done.
type typedTurn struct {
	Text   string    `json:"text"`
	Marker string    `json:"marker,omitempty"` // newest transcript item before typing
	At     time.Time `json:"at"`               // when it was typed, or Enter pressed again
	Enters int       `json:"enters,omitempty"`
	Seen   bool      `json:"seen,omitempty"` // a turn was seen since At
	Held   bool      `json:"held,omitempty"` // the text was seen in the input box
	// Echoes is how often the text was on screen before typing.
	Echoes int `json:"echoes,omitempty"`
}

// newTypedTurn describes a message typed after before was read.
func (s *Service) newTypedTurn(text string, before PaneScreen) *typedTurn {
	text = claudechat.CleanPaneText(text)
	return &typedTurn{
		Text: text, Marker: before.TranscriptMarker, At: s.nowTime(),
		Echoes: livechat.CountText(before.Lines, text),
	}
}

// turnStarted reports whether the screen proves that the tool took a message:
// it works, it asks, or its transcript has a new item. A turn can also end
// between two reads, for example with an error about the account. Then the text
// left the input box, or it shows in the conversation above an empty one.
func (t *typedTurn) turnStarted(screen PaneScreen) bool {
	if screen.Dialog != nil || screen.State == "working" || screen.State == "blocked" ||
		(screen.TranscriptMarker != "" && screen.TranscriptMarker != t.Marker) {
		return true
	}
	return screen.InputEmpty && (t.Held || livechat.CountText(screen.Lines, t.Text) > t.Echoes)
}

// checkTypedTurn follows the last typed message of a coding agent until its
// turn is seen to start. It presses Enter again while the text is still in the
// input box of an idle agent. It returns true when the agent may be judged as
// finished, and a failure text when the message was never taken.
func (s *Service) checkTypedTurn(ctx context.Context, id string, screen PaneScreen) (settled bool, failure string) {
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil || rec.Turn == nil {
		s.mu.Unlock()
		return true, ""
	}
	if screen.Stale {
		s.mu.Unlock()
		return false, ""
	}
	turn := rec.Turn
	now := s.nowTime()
	idle := screen.State == "idle" && screen.Dialog == nil
	if screen.Dialog == nil && livechat.DraftHolds(screen.Draft, turn.Text) {
		defer s.mu.Unlock()
		if turn.Seen || !turn.Held {
			turn.Seen, turn.Held = false, true
			_ = s.saveLocked()
		}
		// A working agent takes the Enter later: while it works, a permission
		// question could open and the Enter would answer it.
		if !idle || now.Sub(turn.At) < enterGap || s.core == nil {
			return false, ""
		}
		if turn.Enters >= maxEnters {
			return false, "the message is still in the input box and was not sent"
		}
		turn.Enters++
		turn.At = now
		_ = s.saveLocked()
		if err := s.core.Submit(ctx, rec.WorkbenchSession); err != nil {
			s.log.Warn("agentcontrol: pressing Enter again failed", "id", id, "error", err)
		} else {
			s.log.Info("agentcontrol: the message was still in the input box, pressed Enter again", "id", id, "try", turn.Enters)
		}
		return false, ""
	}
	defer s.mu.Unlock()
	if !turn.Seen && turn.turnStarted(screen) {
		turn.Seen = true
		_ = s.saveLocked()
	}
	if turn.Seen {
		// The idle wait before Done is longer than turnSettle, so a text that
		// shows up late is still caught.
		if now.Sub(turn.At) >= turnSettle {
			rec.Turn = nil
			_ = s.saveLocked()
		}
		return true, ""
	}
	if idle && now.Sub(turn.At) >= turnWait {
		return false, fmt.Sprintf("no turn started in %s after the message was typed: %s", turnWait, lastScreenLines(screen.Lines))
	}
	return false, ""
}
