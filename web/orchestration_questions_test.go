package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

// The owner answers a worker in the pane that started the task, and says there
// who answers the next questions.
func TestPaneAnswersAWorkerAndChangesTheQuestionSettings(t *testing.T) {
	s, _, _, _, home := newProjectTestServer(t)
	reg := orchestration.NewAdapterRegistry()
	orchestration.RegisterDefaultAdapters(reg, nil)
	lana, _ := reg.Get("lana")
	lana.(*orchestration.BuiltinCLIAdapter).SetRunner(func(_ context.Context, req orchestration.ExecutionRequest) (orchestration.ExecutionStatus, error) {
		switch {
		case req.Role == orchestration.RoleReviewer:
			return orchestration.ExecutionStatus{State: "completed", Summary: acceptedReview(req.Instructions)}, nil
		case strings.Contains(req.PriorDiagnostic, "answered:"):
			return orchestration.ExecutionStatus{State: "completed", Summary: "done"}, nil
		}
		return orchestration.ExecutionStatus{State: "completed", Summary: "```lana-question\n{\"question\":\"Which bank?\",\"choices\":[\"BCA\",\"BRI\"]}\n```"}, nil
	})
	svc := orchestration.NewService(orchestration.ServiceOptions{
		Adapters: reg, Admission: orchestration.NewResourceAdmission(lowLoadSampler{}),
		Catalog: fakeCatalogForWebOrch{agents: []orchestration.NativeAgentInfo{{Name: "rina", DisplayName: "Rina"}}},
	})
	defer svc.Close()
	s.SetOrchestration(svc)
	const secret = "secret-questions"
	s.SetLocalSecret(secret)
	s.SetWorkbench(&fakeWorkbenchForOrch{
		sessions: map[string]workbench.Session{"pane-q": {ID: "pane-q", Agent: "claude", Dir: home}, "pane-x": {ID: "pane-x", Agent: "claude", Dir: home}},
		layout:   json.RawMessage(`{"version":1,"spaces":[{"id":"space_q","dir":` + jsonString(home) + `,"tabs":[{"id":"t1","root":{"type":"split","dir":"row","children":[{"type":"pane","session":"pane-q"},{"type":"pane","session":"pane-x"}]}}]}]}`),
	})
	post := func(path, body string, want int) []byte {
		t.Helper()
		rec := doLocalOrchPost(s, secret, path, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", path, body, rec.Code, rec.Body, want)
		}
		return rec.Body.Bytes()
	}
	say := func(pane, text string) {
		t.Helper()
		post(localOrchestrationPromptPath, fmt.Sprintf(`{"source_session_id":%q,"prompt":%q}`, pane, text), http.StatusOK)
	}

	// Nobody typed anything yet, so no agent may change who answers.
	post(localOrchestrationSettingsPath, `{"source_session_id":"pane-q","questions":"lead"}`, http.StatusForbidden)
	say("pane-q", "pakai task Lana untuk ini, pertanyaan worker aku yang jawab")
	var receipt orchestration.ActivationReceipt
	_ = json.Unmarshal(post(localOrchestrationActivatePath, `{"source_session_id":"pane-q","goal":"Pay the invoice","questions":"owner","coordinator":"rina","reviewer":"rina","steps":[{"id":"pay","title":"Pay","agent":"rina"}]}`, http.StatusOK), &receipt)

	scope := orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: "space_q"}
	wait := func(state orchestration.TaskState) orchestration.Task {
		t.Helper()
		var task orchestration.Task
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if task, _ = svc.GetTask(t.Context(), scope, receipt.TaskID); task.State == state {
				return task
			}
		}
		t.Fatalf("state %s reason %q decisions %+v, want %s", task.State, task.Reason, task.Decisions, state)
		return task
	}
	task := wait(orchestration.TaskNeedsInput)
	if note, ok := orchestration.PaneNotice(task); !ok || !strings.Contains(note, "Which bank?") || !strings.Contains(note, "lana_task_answer") {
		t.Fatalf("note %v %q", ok, note)
	}

	answer := strings.Replace(localOrchestrationTaskAnswerPath, "{task}", receipt.TaskID, 1)
	body := func(pane, words string) string {
		return fmt.Sprintf(`{"source_session_id":%q,"answer":{"response":"BCA","owner_words":%q}}`, pane, words)
	}
	post(answer, body("pane-q", "pakai task Lana untuk ini"), http.StatusBadRequest) // Written before the question.
	say("pane-x", "BCA")
	post(answer, body("pane-x", "BCA"), http.StatusForbidden) // Another pane.
	post(answer, body("nope", "BCA"), http.StatusForbidden)
	say("pane-q", "yang BCA ya")
	post(answer, body("pane-q", "yang BRI"), http.StatusBadRequest) // Not what the owner said.
	if rec := doLocalOrchPost(s, "wrong", answer, body("pane-q", "yang BCA")); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Fatalf("wrong secret = %d", rec.Code)
	}
	post(answer, body("pane-q", "yang BCA"), http.StatusOK)
	if got := wait(orchestration.TaskDone); got.Decisions[0].Resolution != "BCA" || got.Decisions[0].Actor != "owner" {
		t.Fatalf("%+v", got.Decisions)
	}

	post(localOrchestrationSettingsPath, `{"source_session_id":"pane-q","questions":"nobody"}`, http.StatusBadRequest)
	var set orchestration.ScopeSettings
	_ = json.Unmarshal(post(localOrchestrationSettingsPath, `{"source_session_id":"pane-q","questions":"lead","autonomy":"ask_first"}`, http.StatusOK), &set)
	if set.Questions != "lead" || set.Autonomy != orchestration.AutonomyAskFirst || set.Sources["questions"] != "chat" {
		t.Fatalf("%+v", set)
	}
	req := httptest.NewRequest(http.MethodGet, "http://"+s.Addr()+localOrchestrationSettingsPath+"?source_session_id=pane-q", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(LocalSecretHeader, secret)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"questions":"lead"`) {
		t.Fatalf("read = %d %s", rec.Code, rec.Body)
	}
}
