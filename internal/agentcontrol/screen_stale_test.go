package agentcontrol

import (
	"context"
	"testing"
)

func TestStaleScreenReadDoesNotAnswerOpenAsk(t *testing.T) {
	svc, coreClient, _, _, _, call, res := answerTestStart(t, wbConfig(nil, claudeRow("ask")))
	ctx := context.Background()
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin main", permissionDialog("git push origin main"))

	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if detail.Ask == nil || detail.State != StateNeedsOwner {
		t.Fatalf("open ask = %+v state=%q, want needs_owner", detail.Ask, detail.State)
	}
	askID := detail.Ask.AskID

	// A failed or late screen read has no dialog on it, but must not count as
	// the ask being answered by the terminal.
	coreClient.setScreen(res.WorkbenchSession, PaneScreen{State: StateWorking, Stale: true})
	detail, err = svc.Read(ctx, call, res.ID, 20)
	if err != nil {
		t.Fatalf("Read stale: %v", err)
	}
	if detail.Ask == nil || detail.Ask.AskID != askID {
		t.Fatalf("ask after stale read = %+v, want the same open ask %q", detail.Ask, askID)
	}
	if detail.State != StateNeedsOwner {
		t.Fatalf("state after stale read = %q, want needs_owner", detail.State)
	}
	if len(detail.Log) != 0 {
		t.Fatalf("answer log after stale read = %+v, want no terminal answer", detail.Log)
	}
}
