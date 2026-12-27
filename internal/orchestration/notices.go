package orchestration

import (
	"cmp"
	"context"
	"fmt"
	"strings"
)

// Notice tells the chat that a task came from what the owner should hear.
type Notice struct {
	SessionID string
	TaskID    string
	Key       string
	Label     string // short text for the timeline
	Text      string // what the agent reads
	Title     string
	Asks      bool // the owner must decide something
	Failed    bool
}

// noticeStore looks at every saved change of a task. When the task has a new
// question for the owner, or ended, it sends one notice.
type noticeStore struct {
	Store
	send func(Notice)
}

func (n noticeStore) SaveTask(ctx context.Context, task Task, expectedRevision int, events []Event, cmd *CommandRecord) (int64, error) {
	var old Task
	var err error
	if task.SourceSessionID != "" {
		old, err = n.GetTask(ctx, task.Scope.Key(), task.ID)
	}
	cursor, saveErr := n.Store.SaveTask(ctx, task, expectedRevision, events, cmd)
	if saveErr == nil && err == nil && task.SourceSessionID != "" {
		if notice, ok := taskNotice(old, task); ok {
			go n.send(notice)
		}
	}
	return cursor, saveErr
}

// PaneNotice is the note for an agent in a Workbench pane, about what the owner
// must know of the task now. It reports false while the task just goes on.
func PaneNotice(task Task) (string, bool) {
	task.SourceSessionID = ""
	n, ok := taskNotice(Task{}, task)
	text, _, _ := strings.Cut(n.Text, " Send a file with send_file")
	if ok && n.Asks {
		text += " When the owner answers in a message, call lana_task_answer with their exact words, and then wait for the task again."
	}
	return text, ok
}

func taskNotice(old, task Task) (Notice, bool) {
	out := Notice{SessionID: task.SourceSessionID, TaskID: task.ID, Key: task.Key, Title: capRunes(task.Title, 200)}
	var b strings.Builder
	fmt.Fprintf(&b, "<task-notification>\nLana task: %s %q\ntask_id: %s\n", task.Key, capRunes(task.Title, 200), task.ID)
	asked := map[string]bool{}
	for _, d := range old.Decisions {
		asked[d.ID] = d.Status == "pending"
	}
	questions, fromStep := 0, false
	for _, d := range task.Decisions {
		if d.Status == "pending" && !asked[d.ID] {
			questions++
			if d.Kind == workerQuestion {
				fromStep = true
				fmt.Fprintf(&b, "a step asks the owner: %s\ndecision_id: %s, proposed answers: %s\n", capRunes(d.Reason, 2400), d.ID, cmp.Or(strings.Join(d.Choices, " | "), "none"))
				b.WriteString("the owner may also answer in their own words, and the response is then that answer\n")
				continue
			}
			fmt.Fprintf(&b, "waits for the owner: %s\ndecision_id: %s, choices: %s\n", capRunes(d.Reason, 800), d.ID, strings.Join(d.Choices, " | "))
			if d.Kind == quotaDecision {
				fmt.Fprintf(&b, "when the owner names another agent or model: action revise_plan with step id %q and the new profile and model\n", d.NodeID)
			}
			if d.Kind == "plan_approval" {
				b.WriteString("the plan:\n")
				for _, step := range task.Plan.Nodes {
					if step.Kind != planNodeKind {
						fmt.Fprintf(&b, "- %s\n", capRunes(step.Title, 160))
					}
				}
			}
		}
	}
	tell := ""
	switch {
	case questions > 0 && (task.State == TaskNeedsInput || fromStep):
		out.Label, out.Asks = task.Key+" needs you", true
		tell = "Tell the owner what is ready to look at and what they must decide. Explain the choices in plain words, without the ids, and say that they can answer here in chat. Do not decide for them."
	case task.State == TaskDone && old.State != TaskDone:
		out.Label = task.Key + " is done"
		tell = "Tell the owner what is ready and how to open it."
		for _, d := range task.Decisions {
			if d.Kind == workerQuestion && d.byLead() {
				fmt.Fprintf(&b, "the lead answered a step: %s Answer: %s\n", capRunes(d.Reason, 300), capRunes(d.Resolution, 300))
			}
		}
	case task.State == TaskFailed && old.State != TaskFailed:
		out.Label, out.Failed = task.Key+" failed", true
		tell = "Tell the owner what went wrong and what they can do."
	default:
		return Notice{}, false
	}
	fmt.Fprintf(&b, "state: %s\nproject folder: %s\n", task.State, task.Workspace)
	if task.CandidateWorktree != "" && task.ResultPlace != "project" {
		fmt.Fprintf(&b, "the files are not in the project folder yet, but in: %s\n", task.CandidateWorktree)
	}
	files := task.ChangedFiles
	for i := len(task.Attempts) - 1; i >= 0; i-- {
		a := task.Attempts[i]
		if len(files) == 0 {
			files = a.ChangedFiles
		}
		if a.State == "completed" && a.Summary != "" && a.NodeID != planNodeID && !strings.HasPrefix(a.NodeID, answerNodeID("")) {
			fmt.Fprintf(&b, "last step said: %s\n", capRunes(a.Summary, 1200))
			break
		}
	}
	if len(files) > 0 {
		fmt.Fprintf(&b, "changed files: %s\n", strings.Join(files[:min(len(files), 20)], ", "))
	}
	b.WriteString("</task-notification>\nThis note is from Lana, not from the owner. " + tell + " Send a file with send_file when the owner should see it. Use at most five short sentences, in the owner's language. Do not start other work.")
	out.Text = b.String()
	return out, true
}
