package agentcontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestScreenReadDoesNotHoldServiceLock(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Screen lock", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	coreClient.onScreen = func(_ *fakeCore, _ string) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	readDone := make(chan error, 1)
	go func() {
		_, err := svc.Read(ctx, call, res.ID, 20)
		readDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not reach Screen")
	}
	listDone := make(chan error, 1)
	go func() {
		_, err := svc.List(ctx, Caller{Owner: true, Agent: "coder", Chat: "ses_1"})
		listDone <- err
	}()
	select {
	case err := <-listDone:
		if err != nil {
			close(release)
			t.Fatalf("List: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		close(release)
		t.Fatal("List blocked while a screen was being read: service lock held during Screen")
	}
	close(release)
	if err := <-readDone; err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestAnswerReadsScreenWithoutServiceLock(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	ctx := context.Background()
	call := Caller{Agent: "coder", Chat: "ses_1"}
	res := mustStart(t, svc, call, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Answer lock", Folder: folder,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	coreClient.setPermissionDialog(res.WorkbenchSession, "git push origin main", permissionDialog("git push origin main"))
	detail, err := svc.Read(ctx, call, res.ID, 20)
	if err != nil || detail.Ask == nil {
		t.Fatalf("ask = %+v err=%v", detail.Ask, err)
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	coreClient.onScreen = func(_ *fakeCore, _ string) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	answerDone := make(chan error, 1)
	go func() {
		_, err := svc.Answer(ctx, Caller{Owner: true, Agent: "coder", Chat: "ses_1"}, res.ID, AnswerInput{
			AskID: detail.Ask.AskID, Option: "1",
		})
		answerDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Answer did not reach Screen")
	}
	listDone := make(chan error, 1)
	go func() {
		_, err := svc.List(ctx, Caller{Owner: true, Agent: "coder", Chat: "ses_1"})
		listDone <- err
	}()
	select {
	case err := <-listDone:
		if err != nil {
			close(release)
			t.Fatalf("List: %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		close(release)
		t.Fatal("List blocked while Answer read the screen")
	}
	close(release)
	if err := <-answerDone; err != nil {
		t.Fatalf("Answer: %v", err)
	}
}
