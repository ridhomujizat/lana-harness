package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStopDoneAgentEndsLiveProcess(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "plain")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, coreClient, _, call := overlapService(t, root)
	res := startInPlaceAt(t, svc, call, "Done agent", folder)
	if err := svc.MarkDone(res.ID); err != nil {
		t.Fatalf("MarkDone: %v", err)
	}
	if kills := fakeKills(coreClient); len(kills) != 0 {
		t.Fatalf("kills before Stop = %v, want none", kills)
	}
	stopped, err := svc.Stop(context.Background(), call, res.ID)
	if err != nil {
		t.Fatalf("Stop Done agent: %v", err)
	}
	if stopped.State != StateStopped || stopped.CanResume == false {
		t.Fatalf("stopped item = %+v, want stopped and resumable", stopped.Item)
	}
	kills := fakeKills(coreClient)
	if len(kills) != 1 || kills[0] != res.WorkbenchSession {
		t.Fatalf("kills after Stop Done = %v, want [%s]", kills, res.WorkbenchSession)
	}
	if _, err := coreClient.Get(context.Background(), res.WorkbenchSession); err == nil {
		t.Fatal("Workbench session still exists after Stop Done")
	}
	// A repeat returns the item without killing again.
	again, err := svc.Stop(context.Background(), call, res.ID)
	if err != nil {
		t.Fatalf("repeat Stop: %v", err)
	}
	if again.State != StateStopped {
		t.Fatalf("repeat Stop state = %q, want stopped", again.State)
	}
	if got := len(fakeKills(coreClient)); got != 1 {
		t.Fatalf("kills after repeat Stop = %d, want 1", got)
	}
	_ = time.Now()
}
