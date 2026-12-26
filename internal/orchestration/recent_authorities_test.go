package orchestration

import (
	"slices"
	"testing"
	"time"
)

func TestRecentAuthorities(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), true)
	now := time.Now().UTC()
	for _, r := range []RemoteAttemptReceipt{
		{AttemptID: "a", AuthorityDevice: "waits", State: "running", UpdatedAt: now.Add(-9 * time.Hour)},
		{AttemptID: "b", AuthorityDevice: "recent", State: "completed", UpdatedAt: now.Add(-time.Minute)},
		{AttemptID: "c", AuthorityDevice: "recent", State: "failed", UpdatedAt: now},
		{AttemptID: "d", AuthorityDevice: "old", State: "completed", UpdatedAt: now.Add(-9 * time.Hour)},
	} {
		if err := s.store.SaveRemoteReceipt(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Remote().RecentAuthorities(t.Context(), now.Add(-time.Hour))
	if slices.Sort(got); !slices.Equal(got, []string{"recent", "waits"}) {
		t.Fatalf("got %v", got)
	}
}
