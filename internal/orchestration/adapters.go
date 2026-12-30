package orchestration

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// AdapterCapabilities advertises what an executor adapter supports (REQ-OR-08,
// api-contract.md). Unsupported controls are hidden in the UI and rejected by
// the service. Display-only adapters cannot claim coordinator/delegation roles.
type AdapterCapabilities struct {
	Roles                []string `json:"roles"` // subset of coordinator|worker|reviewer
	StructuredDelegation bool     `json:"structured_delegation"`
	Start                bool     `json:"start"`
	Observe              bool     `json:"observe"`
	Resume               bool     `json:"resume"`
	Steer                bool     `json:"steer"`
	ExclusiveInput       bool     `json:"exclusive_input"`
	Stop                 bool     `json:"stop"`
	Terminal             bool     `json:"terminal"`
	Changes              bool     `json:"changes"`
	Usage                bool     `json:"usage"`
	SupportsAccountPool  bool     `json:"supports_account_pool"`
}

// SupportsRole reports whether the adapter can serve in role.
func (c AdapterCapabilities) SupportsRole(role string) bool {
	if role == RoleCoordinator && !c.StructuredDelegation {
		return false
	}
	return slices.Contains(c.Roles, role)
}

// ExecutionRequest carries scoped delegation context to an executor adapter
// (REQ-OR-11). Only permitted references and scoped brief are included;
// unrelated chat, raw terminal output and credentials are never passed.
type ExecutionRequest struct {
	meter              *attemptMeter
	EvidenceDir        string            `json:"-"`
	Log                io.Writer         `json:"-"` // shows the work of a background worker
	StructuredReview   bool              `json:"structured_review,omitempty"`
	Scope              Scope             `json:"scope"`
	TaskID             string            `json:"task_id"`
	NodeID             string            `json:"node_id"`
	AttemptID          string            `json:"attempt_id"`
	DispatchKey        string            `json:"dispatch_key"`
	Role               string            `json:"role"`
	ProfileID          string            `json:"profile_id"`
	AgentName          string            `json:"agent_name,omitempty"`
	ProviderID         string            `json:"provider_id,omitempty"`
	ModelID            string            `json:"model_id,omitempty"`
	Effort             string            `json:"effort,omitempty"`
	AccountRef         string            `json:"-"` // resolved local account reference; never logged or serialized
	Paid               bool              `json:"-"` // the owner chose an account that costs money for each call
	AccountLabel       string            `json:"account_label,omitempty"`
	DeviceID           string            `json:"device_id,omitempty"`
	Title              string            `json:"title"`
	Goal               string            `json:"goal"`
	Instructions       string            `json:"instructions,omitempty"`
	ScopePaths         []string          `json:"scope_paths,omitempty"`
	ExpectedOutputs    []string          `json:"expected_outputs,omitempty"`
	AcceptanceCriteria []string          `json:"acceptance_criteria,omitempty"`
	Workspace          string            `json:"workspace,omitempty"`
	WorktreePath       string            `json:"worktree_path,omitempty"`
	BaseRef            string            `json:"base_ref,omitempty"`
	ReuseSessionID     string            `json:"reuse_session_id,omitempty"`
	AdoptedByCaller    bool              `json:"adopted_by_caller,omitempty"`
	PriorDiagnostic    string            `json:"prior_diagnostic,omitempty"`
	Permissions        []string          `json:"permissions,omitempty"`
	ContextRefs        map[string]string `json:"context_refs,omitempty"`
	PlanRevision       int               `json:"plan_revision,omitempty"`
	Inputs             []ConsumedInput   `json:"inputs,omitempty"`            // the exact versions to work from
	Checkpoint         string            `json:"checkpoint,omitempty"`        // earlier result that this attempt goes on from
	ConversationID     string            `json:"conversation_id,omitempty"`   // name for the new conversation of the tool
	ResumeSessionID    string            `json:"resume_session_id,omitempty"` // earlier conversation that this attempt continues
}

// ExecutionHandle identifies a live or adopted external execution session.
type ExecutionHandle struct {
	ExternalSessionID string
	Workspace         string
	WorktreePath      string
	Reused            bool
	TaskStarted       bool
}

// ExecutionStatus reports the observed or final state of an execution handle.
type ExecutionStatus struct {
	Evidence       []EvidenceInput `json:"evidence,omitempty"`
	collected      *evidenceBatch
	State          string // running|completed|failed|canceled|uncertain
	Summary        string
	Error          string
	CandidateRef   string
	ChangedFiles   []string
	Outputs        map[string]any
	Usage          UsageMetrics
	SideEffectDone bool
	Uncertain      bool

	Result *StepResult // the checked structured report of the worker
	Code   string      // stable error code, see the Code constants
	digest string      // content of the whole result

	checkpoint string // commit with the files of a try that did not finish

	checked bool // checkStepResult already read the report

	confirmed bool   // the owner said that the external action happened
	accepted  string // what was still wrong with it then
	// notStarted says that Lana ended the attempt before any agent ran.
	notStarted bool

	originals []StepOutput // the owner's files that the step changed in a plain folder
	// The result is still on the other laptop, which must not clean up yet.
	notReturned bool
	release     func() // gives the folder free after the outputs are stored
}

// accept keeps the result of a confirmed external action although something is
// wrong with it. Asking again could only end in a second action.
func (s *ExecutionStatus) accept(problem string) {
	s.State, s.Error, s.Code, s.accepted = "completed", "", "", problem
	s.Summary += "\nStill open: " + problem + "."
}

// Adapter is the role-independent executor interface (REQ-OR-08).
type Adapter interface {
	ID() string
	Name() string
	Capabilities() AdapterCapabilities
	Available(ctx context.Context) (bool, string)
	Start(ctx context.Context, req ExecutionRequest) (ExecutionHandle, error)
	Observe(ctx context.Context, handle ExecutionHandle) (ExecutionStatus, error)
	// Wait blocks until the attempt finishes or ctx cancels; adapters that
	// execute synchronously or via background goroutines implement this.
	Wait(ctx context.Context, handle ExecutionHandle) (ExecutionStatus, error)
	Steer(ctx context.Context, handle ExecutionHandle, message string) error
	TakeOver(ctx context.Context, handle ExecutionHandle) error
	GiveBack(ctx context.Context, handle ExecutionHandle) error
	Stop(ctx context.Context, handle ExecutionHandle) error
	Reconcile(ctx context.Context, dispatchKey string, externalSessionID string) (ExecutionStatus, bool, error)
}

// NativeAgentInfo describes an authorized native Lana Harness agent (REQ-OR-28).
type NativeAgentInfo struct {
	Name         string
	DisplayName  string
	ProviderID   string
	ModelID      string
	Instructions string
	Skills       []string
	Tools        []string
	Permissions  []string
	Paid         bool     // its model is paid by use, not by a plan
	Unavailable  string   // why it cannot start in this scope
	AllowedScope []string // empty means allowed in all scopes; otherwise scope keys / project IDs
}

// CatalogAccount describes a configured local account for an executor/runtime.
type CatalogAccount struct {
	Executor     string
	Ref          string
	Label        string
	DeviceID     string
	InPool       bool
	Priority     int
	Disabled     bool
	SignedIn     bool
	Cooling      bool
	Compatible   bool
	Reason       string
	Paid         bool      // paid by use, not by a plan
	CoolingUntil time.Time // its quota is used up until then
}

// CatalogProvider supplies live native agents, models, accounts and devices
// from the running Lana daemon without duplicating config stores.
type CatalogProvider interface {
	LocalDeviceID() string
	NativeAgents(ctx context.Context, scope Scope) []NativeAgentInfo
	ModelsForExecutor(ctx context.Context, executor, providerID string) []ChoiceModelInfo
	AccountsForExecutor(ctx context.Context, executor string) []CatalogAccount
	OnlineDevices(ctx context.Context) []string
}

// AdapterRegistry manages all registered executor adapters cleanly across roles.
type AdapterRegistry struct {
	mu       sync.RWMutex
	adapters map[string]Adapter
}

// NewAdapterRegistry creates an empty registry.
func NewAdapterRegistry() *AdapterRegistry {
	return &AdapterRegistry{adapters: map[string]Adapter{}}
}

// Register adds or replaces an adapter by its ID.
func (r *AdapterRegistry) Register(a Adapter) {
	if a == nil || a.ID() == "" {
		return
	}
	r.mu.Lock()
	r.adapters[a.ID()] = a
	r.mu.Unlock()
}

// Get returns the adapter with id.
func (r *AdapterRegistry) Get(id string) (Adapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[id]
	return a, ok
}

// List returns all registered adapters in deterministic ID order.
func (r *AdapterRegistry) List() []Adapter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Adapter, 0, len(r.adapters))
	for _, a := range r.adapters {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// BuiltinCLIAdapter represents a real local coding CLI executor (claude-code,
// codex, antigravity, command-code, omp, dsh) backed by real binary detection,
// optional Workbench pane integration, and local process management.
type BuiltinCLIAdapter struct {
	id          string
	name        string
	binary      string
	caps        AdapterCapabilities
	runFn       func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error)
	reconcileFn func(ctx context.Context, dispatchKey, externalSessionID string) (ExecutionStatus, bool, error)
	accountDir  func(executor, ref string) (string, error)
	paneHook    WorkbenchPaneControl
	mu          sync.Mutex
	runs        map[string]*cliRunState
	byDispatch  map[string]string
}

// WorkbenchPaneInfo captures live state of a real Workbench pane so adapters
// never inject into busy terminals or falsely treat TypeInput as completion.
type WorkbenchPaneInfo struct {
	Exists         bool
	Busy           bool
	Exited         bool
	Agent          string
	AgentState     string
	Program        string
	WorkDir        string
	ConversationID string
}

// WorkbenchPaneControl bridges adapters to the real Workbench core when
// reusing or controlling a live pane session (REQ-OR-26, REQ-OR-33).
type WorkbenchPaneControl interface {
	SessionState(ctx context.Context, sessionID string) (WorkbenchPaneInfo, error)
	TypeInput(ctx context.Context, sessionID, text string) error
	KillSession(ctx context.Context, sessionID string) error
}

type cliRunState struct {
	handle   ExecutionHandle
	req      ExecutionRequest
	cancel   context.CancelFunc
	done     chan struct{}
	reportCh chan ExecutionStatus
	mu       sync.Mutex
	status   ExecutionStatus
	ownerIn  bool
}

// NewCLIAdapter creates a real adapter for one of Lana's supported executors.
func NewCLIAdapter(id, name, binary string, caps AdapterCapabilities, pane WorkbenchPaneControl) *BuiltinCLIAdapter {
	return &BuiltinCLIAdapter{
		id:         id,
		name:       name,
		binary:     binary,
		caps:       caps,
		paneHook:   pane,
		runs:       map[string]*cliRunState{},
		byDispatch: map[string]string{},
	}
}

// SetRunner attaches a custom real execution function (used by Lana runtime
// wiring for native Lana agent sessions or process runners).
func (a *BuiltinCLIAdapter) SetRunner(fn func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error)) {
	a.mu.Lock()
	a.runFn = fn
	a.mu.Unlock()
}

// SetReconciler attaches a store-backed reconciler for cold-restart recovery
// when in-memory run maps are empty (Round 3 Point 2).
func (a *BuiltinCLIAdapter) SetReconciler(fn func(ctx context.Context, dispatchKey, externalSessionID string) (ExecutionStatus, bool, error)) {
	a.mu.Lock()
	a.reconcileFn = fn
	a.mu.Unlock()
}

// SetPaneControl wires or updates the real Workbench pane backend on this CLI
// adapter (Round 2 Item D).
func (a *BuiltinCLIAdapter) SetPaneControl(pane WorkbenchPaneControl) {
	a.mu.Lock()
	a.paneHook = pane
	a.mu.Unlock()
}

// HasPaneControl reports whether this adapter is connected to a real Workbench
// pane controller.
func (a *BuiltinCLIAdapter) HasPaneControl() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paneHook != nil
}

// PaneControl returns the wired WorkbenchPaneControl, if any.
func (a *BuiltinCLIAdapter) PaneControl() WorkbenchPaneControl {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paneHook
}

// CompleteAdopted delivers an authenticated step report from an adopted
// Workbench session (Item F) so its waiting goroutine proceeds through normal
// runtime verification and review.
func (a *BuiltinCLIAdapter) CompleteAdopted(externalSessionID, attemptID string, status ExecutionStatus) bool {
	a.mu.Lock()
	st, ok := a.runs[externalSessionID]
	a.mu.Unlock()
	if !ok || st == nil {
		return false
	}
	if attemptID != "" && st.req.AttemptID != attemptID {
		return false
	}
	select {
	case st.reportCh <- status:
		return true
	default:
		return false
	}
}

func (a *BuiltinCLIAdapter) ID() string                        { return a.id }
func (a *BuiltinCLIAdapter) Name() string                      { return a.name }
func (a *BuiltinCLIAdapter) Capabilities() AdapterCapabilities { return a.caps }

func (a *BuiltinCLIAdapter) Available(_ context.Context) (bool, string) {
	a.mu.Lock()
	hasRunner := a.runFn != nil
	a.mu.Unlock()
	if hasRunner {
		return true, ""
	}
	if a.binary == "" {
		return false, "no executor binary configured"
	}
	if _, err := exec.LookPath(a.binary); err != nil {
		return false, a.installHint()
	}
	return true, ""
}

func (a *BuiltinCLIAdapter) Start(ctx context.Context, req ExecutionRequest) (ExecutionHandle, error) {
	a.mu.Lock()
	if existingID, ok := a.byDispatch[req.DispatchKey]; ok && req.DispatchKey != "" {
		if st, exists := a.runs[existingID]; exists {
			a.mu.Unlock()
			return st.handle, nil
		}
	}
	accountDir := a.accountDir
	runFn := a.runFn
	paneHook := a.paneHook
	a.mu.Unlock()

	sessionID := req.ReuseSessionID
	reused := false
	if sessionID != "" && paneHook != nil {
		if info, err := paneHook.SessionState(ctx, sessionID); err == nil && info.Exists {
			if info.Exited {
				return ExecutionHandle{}, codedErr(ErrControlConflict, "pane_exited", fmt.Sprintf("workbench pane %s has exited", sessionID), nil)
			}
			// When the adopted caller session itself just invoked lana_task_start
			// for its own step, it is naturally mid-turn (busy) and must NOT be
			// injected with TypeInput; otherwise refuse injecting into busy panes!
			if info.Busy && !req.AdoptedByCaller {
				return ExecutionHandle{}, codedErr(ErrControlConflict, "pane_busy", fmt.Sprintf("workbench pane %s is currently busy; wait for it to become idle before dispatching", sessionID), nil)
			}
			reused = true
		}
	} else if sessionID != "" && req.AdoptedByCaller {
		reused = true
	}
	if sessionID == "" {
		sessionID = fmt.Sprintf("%s-%s", a.id, req.AttemptID)
	}

	if runFn == nil && !reused {
		if err := a.resolveHeadlessPins(&req, accountDir); err != nil {
			return ExecutionHandle{}, err
		}
	}

	// For a non-caller adopted idle pane, deliver scoped input synchronously
	// before returning the handle so any send error fails Start immediately.
	if runFn == nil && reused && paneHook != nil && !req.AdoptedByCaller {
		prompt := formatScopedPrompt(req)
		if sendErr := paneHook.TypeInput(ctx, sessionID, prompt+"\r"); sendErr != nil {
			return ExecutionHandle{}, sendErr
		}
	}

	handle := ExecutionHandle{
		ExternalSessionID: sessionID,
		Workspace:         req.Workspace,
		WorktreePath:      req.WorktreePath,
		Reused:            reused,
		TaskStarted:       !reused,
	}

	runCtx, cancel := context.WithCancel(context.Background())
	state := &cliRunState{
		handle:   handle,
		req:      req,
		cancel:   cancel,
		done:     make(chan struct{}),
		reportCh: make(chan ExecutionStatus, 1),
		status:   ExecutionStatus{State: "running"},
	}
	a.mu.Lock()
	a.runs[sessionID] = state
	if req.DispatchKey != "" {
		a.byDispatch[req.DispatchKey] = sessionID
	}
	a.mu.Unlock()

	go func() {
		defer close(state.done)
		var st ExecutionStatus
		var err error
		if runFn != nil {
			st, err = runFn(runCtx, req)
		} else if reused && req.AdoptedByCaller {
			// Adopted caller pane works directly in its own session and reports
			// completion via the authenticated lana_task_report_step tool.
			select {
			case reported := <-state.reportCh:
				st = reported
			case <-runCtx.Done():
				st, err = ExecutionStatus{State: "canceled"}, runCtx.Err()
			}
		} else if reused && paneHook != nil {
			// Adopted live Workbench pane: input was delivered synchronously to
			// an idle pane; observe until the agent actually finishes OR receives
			// an authenticated step report!
			st, err = a.waitForPaneCompletion(runCtx, paneHook, sessionID, state.reportCh, req)
		} else {
			// Real headless CLI runner for non-pane execution; fails closed when
			// binary is unavailable or exits non-zero.
			st, err = a.runHeadlessCLI(runCtx, req)
			if err == nil && req.ResumeSessionID != "" && conversationGone(st) {
				req.ResumeSessionID = "" // Start again with the whole assignment.
				st, err = a.runHeadlessCLI(runCtx, req)
			}
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		if state.status.State == "canceled" {
			return
		}
		if err != nil {
			if runCtx.Err() != nil {
				state.status = ExecutionStatus{State: "canceled", Error: "stopped"}
				return
			}
			state.status = ExecutionStatus{State: "failed", Error: RedactSensitive(err.Error())}
			return
		}
		if st.State == "" {
			st.State = "completed"
		}
		state.status = st
	}()

	return handle, nil
}

// waitForPaneCompletion observes an adopted Workbench pane after input was sent
// until the foreground agent transitions from working back to idle, reports via
// lana_task_report_step, exits, or ctx cancels. Never marks completion merely
// because TypeInput returned nil.
func (a *BuiltinCLIAdapter) waitForPaneCompletion(ctx context.Context, paneHook WorkbenchPaneControl, sessionID string, reportCh <-chan ExecutionStatus, req ExecutionRequest) (ExecutionStatus, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	sawWorking := false
	idlePolls := 0
	for {
		select {
		case reported := <-reportCh:
			return reported, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		case <-ticker.C:
			info, err := paneHook.SessionState(ctx, sessionID)
			if err != nil || !info.Exists {
				return ExecutionStatus{State: "uncertain", Uncertain: true, Error: "workbench pane disconnected before completion"}, nil
			}
			if info.Exited {
				return ExecutionStatus{State: "uncertain", Uncertain: true, Error: "workbench pane exited before completion was confirmed"}, nil
			}
			if info.Busy {
				sawWorking = true
				idlePolls = 0
				continue
			}
			if sawWorking {
				return ExecutionStatus{
					State:   "completed",
					Summary: fmt.Sprintf("observed workbench session %s complete turn", sessionID),
					Outputs: map[string]any{"session_id": sessionID, "reused": true},
				}, nil
			}
			idlePolls++
			// If pane never entered working state within observation window, do NOT fake success!
			if idlePolls >= 20 {
				return ExecutionStatus{
					State:     "uncertain",
					Uncertain: true,
					Error:     fmt.Sprintf("pane %s did not report active execution after dispatch; verify session output", sessionID),
				}, nil
			}
		}
	}
}

// runHeadlessCLI executes a real supported CLI binary non-interactively with
// scoped instructions and pinned model/account environment, failing closed when
// the binary is missing, exits non-zero, or returns empty output.
func (a *BuiltinCLIAdapter) runHeadlessCLI(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
	if a.binary == "" {
		return ExecutionStatus{}, fmt.Errorf("executor %s has no CLI binary configured", a.id)
	}
	binPath, err := exec.LookPath(a.binary)
	if err != nil {
		return ExecutionStatus{}, fmt.Errorf("%s", a.installHint())
	}
	devEnv := a.workerNix(ctx, req)
	if len(devEnv) > 0 {
		req.Instructions += "\nLana put the installed tools of the project Nix devShell on PATH. Run the tools directly. The sandbox may refuse a nested nix develop."
	}
	args, err := a.headlessArgs(req)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if binPath, args, err = a.sandboxCommand(ctx, req, binPath, args); err != nil {
		return ExecutionStatus{}, err
	}
	run, end := context.WithCancelCause(ctx)
	defer end(nil)
	cmd := exec.CommandContext(run, binPath, args...)
	if req.WorktreePath != "" {
		cmd.Dir = req.WorktreePath
	} else if req.Workspace != "" {
		cmd.Dir = req.Workspace
	}
	base := cmd.Environ()
	if req.Scope.Kind == ScopeProject && !req.Paid {
		base = a.planEnv(base)
	}
	cmd.Env, err = a.headlessEnv(base, req.AccountRef)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if req.Role == RoleWorker {
		cmd.Env = append(cmd.Env, "npm_config_cache="+filepath.Join(os.TempDir(), "lana-npm"))
		cmd.Env = append(cmd.Env, devEnv...)
		cmd.Env = append(cmd.Env, goCaches(ctx, a.id == "codex")...)
	}
	if strings.Contains(req.Instructions, knowledgeHeader) {
		cmd.Env = append(cmd.Env, "LANA_MEMORY_RECALL=off") // The memory hook would add the same notes again.
	}
	if req.EvidenceDir != "" {
		cmd.Env = append(cmd.Env, "LANA_EVIDENCE_DIR="+req.EvidenceDir)
	}
	if a.id == "claude-code" {
		// Its shell files go to /tmp by default, which the sandbox refuses.
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_TMPDIR="+os.TempDir())
	}
	var stderr bytes.Buffer
	stdout := &eventReader{log: req.Log, meter: req.meter}
	if req.Scope.Kind == ScopeProject {
		stdout.loop = &loopWatch{stop: func(call string) {
			end(fmt.Errorf("the same tool call failed %d times in a row: %s", maxSameFailure, call))
		}}
	}
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	if req.Log != nil {
		cmd.Stderr = io.MultiWriter(&stderr, req.Log)
		if a.id == "codex" {
			stdout.log = nil // Codex shows its work and its answer on stderr.
		}
	}
	started := time.Now()
	req.meter.start(started, func(reason string) { end(errors.New(reason)) })
	err = runWithTree(cmd, 2*time.Second)
	answer := stdout.text()
	req.meter.finish(time.Now())
	usage := stdout.usage
	usage.DurationMS = time.Since(started).Milliseconds()
	usage.Unknown = usage.InputTokens == 0 && usage.OutputTokens == 0
	if err != nil {
		if run.Err() != nil && ctx.Err() == nil {
			return ExecutionStatus{
				State: "failed", Code: CodeNoProgress, Error: RedactSensitive(context.Cause(run).Error()),
				Usage: usage,
			}, nil
		}
		return ExecutionStatus{
			State: "failed",
			Error: a.exitDiagnostic(err, answer, stderr.String()),
			Usage: usage,
		}, nil
	}
	outText := RedactSensitive(strings.TrimSpace(answer))
	if signInPrompt(outText) || (outText == "" && signInPrompt(stderr.String())) {
		return ExecutionStatus{
			State: "failed",
			Error: a.loginHint(),
			Usage: usage,
		}, nil
	}
	if outText == "" {
		reason := fmt.Sprintf("%s returned empty output", a.id)
		if detail := errorLines(stderr.String()); detail != "" {
			reason += ": " + RedactSensitive(detail)
		}
		if req.StructuredReview {
			// The review round decides what an empty answer means.
			return ExecutionStatus{
				State: "completed",
				Error: reason,
				Usage: usage,
			}, nil
		}
		return ExecutionStatus{
			State: "failed",
			Error: reason,
			Usage: usage,
		}, nil
	}
	return ExecutionStatus{
		State:   "completed",
		Summary: outText,
		Outputs: map[string]any{"summary": outText, "executor": a.id},
		Usage:   usage,
	}, nil
}

func formatScopedPrompt(req ExecutionRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s (%s / %s): %s", req.TaskID, req.Title, req.Role, req.Goal)
	if req.Instructions != "" {
		fmt.Fprintf(&b, "\nInstructions: %s", req.Instructions)
	}
	if len(req.ScopePaths) > 0 {
		fmt.Fprintf(&b, "\nAllowed paths: %s", strings.Join(req.ScopePaths, ", "))
	}
	if len(req.AcceptanceCriteria) > 0 {
		fmt.Fprintf(&b, "\nAcceptance criteria: %s", strings.Join(req.AcceptanceCriteria, "; "))
	}
	if req.PriorDiagnostic != "" {
		fmt.Fprintf(&b, "\nPrior diagnostic to fix: %s", req.PriorDiagnostic)
	}
	if req.StructuredReview {
		b.WriteString("\n\nYour final answer must end with this exact fence and JSON shape. Replace the example with the requested IDs and actual findings. Both arrays are required, even when empty. Do not return a worker report or a VERDICT line.\n```lana-review\n" +
			`{"results":[{"id":"item-id","status":"met","reason":"observed result"}],"findings":[]}` + "\n```")
	} else if req.Role == RoleReviewer {
		fmt.Fprintf(&b, "\n\n%s", ReviewVerdictPromptInstruction)
	}
	return b.String()
}

// ReviewVerdictPromptInstruction tells every executor (native Lana and CLI)
// the exact explicit verdict format required for review acceptance (Round 3 Point 1).
const ReviewVerdictPromptInstruction = `Review verdict format (required): inspect the actual candidate changes and end your final message with a line of its own containing either "VERDICT: ACCEPTED" (or "VERDICT: APPROVED") if all acceptance criteria are met, or "VERDICT: REJECTED" followed by concrete reasons if changes are needed. A summary without an explicit verdict line will not be accepted.`

func (a *BuiltinCLIAdapter) Observe(_ context.Context, handle ExecutionHandle) (ExecutionStatus, error) {
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	a.mu.Unlock()
	if !ok {
		return ExecutionStatus{State: "uncertain", Uncertain: true}, nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.status, nil
}

func (a *BuiltinCLIAdapter) Wait(ctx context.Context, handle ExecutionHandle) (ExecutionStatus, error) {
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	paneHook := a.paneHook
	a.mu.Unlock()
	if !ok {
		// Round 3 Point 2: After a daemon restart, reattach cleanly to a live
		// Workbench pane that is still alive in the core and wait for completion!
		if paneHook != nil && handle.ExternalSessionID != "" {
			if info, err := paneHook.SessionState(ctx, handle.ExternalSessionID); err == nil && info.Exists && !info.Exited {
				runCtx, cancel := context.WithCancel(context.Background())
				reattached := &cliRunState{
					handle:   handle,
					cancel:   cancel,
					done:     make(chan struct{}),
					reportCh: make(chan ExecutionStatus, 1),
					status:   ExecutionStatus{State: "running"},
				}
				a.mu.Lock()
				if existing, exists := a.runs[handle.ExternalSessionID]; exists {
					st = existing
				} else {
					a.runs[handle.ExternalSessionID] = reattached
					st = reattached
					go func() {
						defer close(reattached.done)
						res, werr := a.waitForPaneCompletion(runCtx, paneHook, handle.ExternalSessionID, reattached.reportCh, ExecutionRequest{})
						reattached.mu.Lock()
						defer reattached.mu.Unlock()
						if reattached.status.State == "canceled" {
							return
						}
						if werr != nil {
							if runCtx.Err() != nil {
								reattached.status = ExecutionStatus{State: "canceled", Error: "stopped"}
								return
							}
							reattached.status = ExecutionStatus{State: "failed", Error: RedactSensitive(werr.Error())}
							return
						}
						reattached.status = res
					}()
				}
				a.mu.Unlock()
				ok = true
			}
		}
		if !ok {
			return ExecutionStatus{State: "uncertain", Uncertain: true}, nil
		}
	}
	select {
	case <-st.done:
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.status, nil
	case <-ctx.Done():
		return ExecutionStatus{}, ctx.Err()
	}
}

func (a *BuiltinCLIAdapter) Steer(ctx context.Context, handle ExecutionHandle, message string) error {
	if !a.caps.Steer {
		return codedErr(ErrForbidden, "unsupported_control", "executor does not support steer", nil)
	}
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	paneHook := a.paneHook
	a.mu.Unlock()
	if !ok {
		return codedErr(ErrControlConflict, "not_running", "no live attempt is running for this session", nil)
	}
	st.mu.Lock()
	running := st.status.State == "running"
	ownerControlled := st.ownerIn
	st.mu.Unlock()
	if !running {
		return codedErr(ErrControlConflict, "not_running", "attempt is no longer running", nil)
	}
	if ownerControlled {
		return codedErr(ErrControlConflict, "control_conflict", "owner currently has exclusive input control; give back before steering", nil)
	}
	if paneHook == nil || !handle.Reused {
		return codedErr(ErrForbidden, "unsupported_control", "executor attempt does not have an interactive pane to steer", nil)
	}
	return paneHook.TypeInput(ctx, handle.ExternalSessionID, message)
}

func (a *BuiltinCLIAdapter) TakeOver(_ context.Context, handle ExecutionHandle) error {
	if !a.caps.ExclusiveInput {
		return codedErr(ErrForbidden, "unsupported_control", "executor does not support take_over", nil)
	}
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	paneHook := a.paneHook
	a.mu.Unlock()
	if !ok {
		return codedErr(ErrControlConflict, "not_running", "no live attempt is running for this session", nil)
	}
	if paneHook == nil || !handle.Reused {
		return codedErr(ErrForbidden, "unsupported_control", "exclusive input control is only supported on interactive pane sessions", nil)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.status.State != "running" {
		return codedErr(ErrControlConflict, "not_running", "attempt is no longer running", nil)
	}
	st.ownerIn = true
	return nil
}

func (a *BuiltinCLIAdapter) GiveBack(_ context.Context, handle ExecutionHandle) error {
	if !a.caps.ExclusiveInput {
		return codedErr(ErrForbidden, "unsupported_control", "executor does not support give_back", nil)
	}
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	paneHook := a.paneHook
	a.mu.Unlock()
	if !ok {
		return codedErr(ErrControlConflict, "not_running", "no live attempt is running for this session", nil)
	}
	if paneHook == nil || !handle.Reused {
		return codedErr(ErrForbidden, "unsupported_control", "exclusive input control is only supported on interactive pane sessions", nil)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.status.State != "running" {
		return codedErr(ErrControlConflict, "not_running", "attempt is no longer running", nil)
	}
	st.ownerIn = false
	return nil
}

// Close stops the runs that live inside this daemon, so no coding tool keeps
// working after it. Workbench panes stay: only their observation ends.
func (a *BuiltinCLIAdapter) Close() {
	a.mu.Lock()
	runs := make([]*cliRunState, 0, len(a.runs))
	for _, st := range a.runs {
		runs = append(runs, st)
	}
	a.mu.Unlock()
	for _, st := range runs {
		st.cancel()
	}
	timeout := time.After(3 * time.Second)
	for _, st := range runs {
		select {
		case <-st.done:
		case <-timeout:
			return
		}
	}
}

func (a *BuiltinCLIAdapter) Stop(ctx context.Context, handle ExecutionHandle) error {
	if !a.caps.Stop {
		return codedErr(ErrForbidden, "unsupported_control", "executor does not support stop", nil)
	}
	a.mu.Lock()
	st, ok := a.runs[handle.ExternalSessionID]
	paneHook := a.paneHook
	a.mu.Unlock()
	wasRunning := false
	ownerControlled := false
	adoptedByCaller := false
	if ok {
		st.mu.Lock()
		wasRunning = st.status.State == "running"
		ownerControlled = st.ownerIn
		adoptedByCaller = st.req.AdoptedByCaller
		st.status = ExecutionStatus{State: "canceled", Error: "stopped"}
		st.mu.Unlock()
		st.cancel()
	}
	if paneHook == nil {
		return nil
	}
	// Round 2 Item A: NEVER kill a reused owner session that the task did not
	// start! Release the assignment and at most send an interrupt (Ctrl-C) when
	// the running turn was dispatched by this attempt (and not taken over by
	// the owner or currently running the owner's own chat turn).
	if handle.Reused {
		if wasRunning && !ownerControlled && !adoptedByCaller {
			_ = paneHook.TypeInput(ctx, handle.ExternalSessionID, "\x03")
		}
		return nil
	}
	if handle.TaskStarted {
		_ = paneHook.KillSession(ctx, handle.ExternalSessionID)
	}
	return nil
}

// Stopped waits until a canceled run has ended.
func (a *BuiltinCLIAdapter) Stopped(ctx context.Context, handle ExecutionHandle) {
	a.mu.Lock()
	st := a.runs[handle.ExternalSessionID]
	a.mu.Unlock()
	if st == nil {
		return
	}
	select {
	case <-st.done:
	case <-ctx.Done():
	}
}

func (a *BuiltinCLIAdapter) Reconcile(ctx context.Context, dispatchKey, externalSessionID string) (ExecutionStatus, bool, error) {
	a.mu.Lock()
	if dispatchKey != "" {
		if sid, ok := a.byDispatch[dispatchKey]; ok {
			if st, exists := a.runs[sid]; exists {
				st.mu.Lock()
				res := st.status
				st.mu.Unlock()
				a.mu.Unlock()
				return res, true, nil
			}
		}
	}
	if externalSessionID != "" {
		if st, exists := a.runs[externalSessionID]; exists {
			st.mu.Lock()
			res := st.status
			st.mu.Unlock()
			a.mu.Unlock()
			return res, true, nil
		}
	}
	reconcileFn := a.reconcileFn
	paneHook := a.paneHook
	a.mu.Unlock()

	// Round 3 Point 2: Cold-restart reconciliation when in-memory run maps are empty.
	// 1. Store-backed native agent session reconciler (checks finished turn result).
	if reconcileFn != nil {
		return reconcileFn(ctx, dispatchKey, externalSessionID)
	}
	// 2. Live Workbench pane still alive in the core -> reattach & wait!
	if paneHook != nil && strings.TrimSpace(externalSessionID) != "" {
		if info, err := paneHook.SessionState(ctx, externalSessionID); err == nil && info.Exists && !info.Exited {
			return ExecutionStatus{State: "running"}, true, nil
		}
	}
	// 3. Headless CLI / disappeared process: explicitly gone (NOT "running").
	return ExecutionStatus{State: "gone"}, false, nil
}

// RegisterDefaultAdapters populates the registry with Lana's supported
// executor adapters (REQ-OR-08): lana, claude-code, codex, antigravity,
// command-code, omp, and dsh.
func RegisterDefaultAdapters(reg *AdapterRegistry, pane WorkbenchPaneControl) {
	reg.Register(NewCLIAdapter("lana", "Lana Agent", "", AdapterCapabilities{
		Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
		StructuredDelegation: true,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                false,
		ExclusiveInput:       false,
		Stop:                 true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  false,
	}, nil))
	reg.Register(NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{
		Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
		StructuredDelegation: true,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                true,
		ExclusiveInput:       true,
		Stop:                 true,
		Terminal:             true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  true,
	}, pane))
	reg.Register(NewCLIAdapter("codex", "Codex", "codex", AdapterCapabilities{
		Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
		StructuredDelegation: true,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                true,
		ExclusiveInput:       true,
		Stop:                 true,
		Terminal:             true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  true,
	}, pane))
	reg.Register(NewCLIAdapter("antigravity", "Antigravity", "agy", AdapterCapabilities{
		Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
		StructuredDelegation: true,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                true,
		ExclusiveInput:       true,
		Stop:                 true,
		Terminal:             true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  true,
	}, pane))
	codingCaps := AdapterCapabilities{
		Roles:                []string{RoleWorker, RoleReviewer},
		StructuredDelegation: false,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                true,
		ExclusiveInput:       false,
		Stop:                 true,
		Terminal:             true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  false,
	}
	reg.Register(NewCLIAdapter("command-code", "Command Code", "cmd", codingCaps, pane))
	reg.Register(NewCLIAdapter("omp", "OMP", "omp", codingCaps, pane))
	reg.Register(NewCLIAdapter("dsh", "dsh", "dsh", AdapterCapabilities{
		Roles:                []string{RoleWorker, RoleReviewer},
		StructuredDelegation: false,
		Start:                true,
		Observe:              true,
		Resume:               false,
		Steer:                false,
		ExclusiveInput:       false,
		Stop:                 true,
		Terminal:             false,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  false,
	}, nil))
}

// canonicalProfileMatch matches a profile or bare native agent name against the
// scope's choice catalog so bare "rina" and "lana-rina" always resolve to the
// exact same choice (Item 5a).
func canonicalProfileMatch(catalog []ChoiceCatalogItem, ref string) (ChoiceCatalogItem, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ChoiceCatalogItem{}, false
	}
	bare := strings.TrimPrefix(ref, "lana-")
	prefixed := "lana-" + bare
	for _, item := range catalog {
		if item.ProfileID == ref || item.ID == ref {
			return item, true
		}
	}
	for _, item := range catalog {
		if item.Kind == "native_agent" && (item.Name == ref || item.Name == bare || item.ProfileID == prefixed || item.ID == prefixed) {
			return item, true
		}
		if item.Executor == ref && item.Kind == "tool" {
			return item, true
		}
	}
	return ChoiceCatalogItem{}, false
}

// ValidateRolePolicy validates a stage RolePolicy against REQ-OR-27..29 and
// api-contract.md rules.
func ValidateRolePolicy(policy *RolePolicy, catalog []ChoiceCatalogItem, localDeviceID string) error {
	if policy == nil {
		return nil
	}
	if policy.Role == "" {
		policy.Role = RoleWorker
	}
	if policy.Role != RoleCoordinator && policy.Role != RoleWorker && policy.Role != RoleReviewer {
		return codedErr(ErrInvalidPolicy, "invalid_policy", fmt.Sprintf("unknown role %q", policy.Role), nil)
	}
	if policy.Mode == "" {
		policy.Mode = StagePolicyLeadChooses
	}
	if policy.Mode != StagePolicyLeadChooses && policy.Mode != StagePolicyFixed {
		return codedErr(ErrInvalidPolicy, "invalid_policy", fmt.Sprintf("invalid stage policy mode %q", policy.Mode), nil)
	}
	if len(policy.Choices) == 0 {
		return codedErr(ErrInvalidPolicy, "invalid_policy", "explicit stage policy requires at least one choice", nil)
	}

	seenChoice := map[string]bool{}
	foundFixed := false
	for _, ch := range policy.Choices {
		ch.ID = strings.TrimSpace(ch.ID)
		if ch.ID == "" {
			return codedErr(ErrInvalidPolicy, "invalid_policy", "choice id is required", nil)
		}
		if seenChoice[ch.ID] {
			return codedErr(ErrInvalidPolicy, "invalid_policy", fmt.Sprintf("duplicate choice id %q", ch.ID), nil)
		}
		seenChoice[ch.ID] = true
		if ch.ID == policy.FixedChoiceID {
			foundFixed = true
		}

		// Validate compatibility against the authorized catalog when present.
		if len(catalog) > 0 {
			item, ok := canonicalProfileMatch(catalog, ch.ProfileID)
			if !ok {
				return codedErr(ErrIncompatibleChoice, "incompatible_choice", fmt.Sprintf("profile %q is not authorized in this scope", ch.ProfileID), map[string]any{"choice_id": ch.ID, "profile_id": ch.ProfileID})
			}
			if !item.Capabilities.SupportsRole(policy.Role) {
				return codedErr(ErrIncompatibleChoice, "incompatible_choice", fmt.Sprintf("profile %q does not support role %q", ch.ProfileID, policy.Role), map[string]any{"choice_id": ch.ID, "role": policy.Role})
			}
			if err := validateChoiceModelAndAccount(ch, item, localDeviceID); err != nil {
				return err
			}
			if err := validateChoiceEffort(item, ch.ProviderID, ch.ModelID, ch.Effort); err != nil {
				return err
			}
		}
	}
	if policy.Mode == StagePolicyFixed && !foundFixed {
		return codedErr(ErrInvalidPolicy, "invalid_policy", fmt.Sprintf("fixed_choice_id %q is not in choices", policy.FixedChoiceID), nil)
	}
	return nil
}

// choiceModel finds a model of the agent by its id or address.
func choiceModel(item ChoiceCatalogItem, providerID, modelID string) (ChoiceModelInfo, bool) {
	for _, m := range item.Models {
		if (m.ID == modelID || m.Address == modelID) && (providerID == "" || m.ProviderID == "" || m.ProviderID == providerID) {
			return m, true
		}
	}
	return ChoiceModelInfo{}, false
}

// providerCosts tells whether a provider wants money for each call. Its listed
// models show that; unknown is the answer for a provider without any.
func (c ChoiceCatalogItem) providerCosts(id string, unknown bool) bool {
	for _, m := range c.Models {
		if m.ProviderID == id {
			return m.Paid
		}
	}
	return unknown
}

// validateChoiceEffort refuses a reasoning effort that the picked model does
// not have. Without a model, some model of the agent must have it.
func validateChoiceEffort(item ChoiceCatalogItem, providerID, modelID, effort string) error {
	models := item.Models
	if modelID != "" {
		m, _ := choiceModel(item, providerID, modelID)
		models = []ChoiceModelInfo{m}
	}
	if effort == "" || slices.ContainsFunc(models, func(m ChoiceModelInfo) bool { return slices.Contains(m.Efforts, effort) }) {
		return nil
	}
	return codedErr(ErrIncompatibleChoice, "incompatible_effort", fmt.Sprintf("reasoning effort %q is not offered by %q", effort, item.Name), map[string]any{
		"profile_id": item.ProfileID,
		"model_id":   modelID,
		"effort":     effort,
	})
}

func validateChoiceModelAndAccount(ch StageChoice, item ChoiceCatalogItem, localDeviceID string) error {
	// Validate model compatibility if models are advertised for this choice.
	if ch.ModelID != "" && len(item.Models) > 0 {
		matched := false
		for _, m := range item.Models {
			if m.ID == ch.ModelID || m.Address == ch.ModelID || (ch.ProviderID != "" && m.ProviderID == ch.ProviderID && m.ID == ch.ModelID) {
				matched = true
				break
			}
		}
		if !matched {
			return codedErr(ErrIncompatibleChoice, "incompatible_model", fmt.Sprintf("model %q is not compatible with %q", ch.ModelID, item.Name), map[string]any{
				"choice_id":  ch.ID,
				"profile_id": ch.ProfileID,
				"model_id":   ch.ModelID,
			})
		}
	}
	if ch.Account != nil {
		switch ch.Account.Mode {
		case "", AccountModeAuto:
			// Pool auto selection only valid if supported when accounts exist.
			if ch.Account.Mode == AccountModeAuto && len(item.AccountModes) > 0 && !slices.Contains(item.AccountModes, AccountModeAuto) {
				return codedErr(ErrIncompatibleChoice, "incompatible_account_mode", fmt.Sprintf("auto account pool is not supported by %q", item.Name), map[string]any{"choice_id": ch.ID})
			}
		case AccountModePinned:
			if strings.TrimSpace(ch.Account.Ref) == "" {
				return codedErr(ErrInvalidPolicy, "invalid_account_pin", "pinned account requires ref", map[string]any{"choice_id": ch.ID})
			}
			targetDev := ch.Account.DeviceID
			if targetDev == "" && ch.DeviceID != deviceAuto {
				targetDev = ch.DeviceID
			}
			if targetDev != "" && localDeviceID != "" && targetDev != localDeviceID && !slices.Contains(item.Devices, targetDev) {
				return codedErr(ErrIncompatibleChoice, "wrong_device_account", fmt.Sprintf("pinned account %q is bound to unavailable device %q", ch.Account.Ref, targetDev), map[string]any{
					"choice_id": ch.ID,
					"device_id": targetDev,
				})
			}
			// Verify account ref exists on the target device when accounts are listed.
			if len(item.Accounts) > 0 && (targetDev == "" || targetDev == localDeviceID) {
				found := false
				for _, acct := range item.Accounts {
					if acct.Ref == ch.Account.Ref {
						if targetDev != "" && acct.DeviceID != "" && acct.DeviceID != targetDev {
							return codedErr(ErrIncompatibleChoice, "wrong_device_account", fmt.Sprintf("account %q is not bound to device %q", ch.Account.Ref, targetDev), map[string]any{"choice_id": ch.ID})
						}
						found = true
						break
					}
				}
				if !found {
					return codedErr(ErrIncompatibleChoice, "unknown_account", fmt.Sprintf("pinned account %q not found for %q", ch.Account.Ref, item.Name), map[string]any{"choice_id": ch.ID})
				}
			}
		default:
			return codedErr(ErrInvalidPolicy, "invalid_account_mode", fmt.Sprintf("unknown account mode %q", ch.Account.Mode), nil)
		}
	}
	return nil
}

// ResolvedAssignment is the concrete validated assignment bound to an attempt.
type ResolvedAssignment struct {
	ChoiceID     string
	ProfileID    string
	Executor     string
	AgentName    string // non-empty for native Lana Harness agents (REQ-OR-28)
	ProviderID   string
	ModelID      string
	Effort       string
	AccountMode  string
	AccountRef   string // local binding; never returned in public events
	AccountLabel string // safe label for UI/Activity
	DeviceID     string
	Reason       string
	Pinned       bool
	Available    bool
	Unavailable  string
	ResumeAt     *time.Time // when the quota that it waits for is back
	Paid         bool       // each call costs money

	modelAuto  bool // the default model of the agent
	deviceAuto bool
	unfit      bool // it cannot do the step on any laptop
	noPlan     bool // only an account that costs money could do it now
}

// ResolveStageAssignment resolves a single eligible assignment from a stage
// policy, respecting fixed mode, owner pins, Router account pool priority,
// strict pinned accounts (never silently falling back!), and native Lana agent
// scope preservation (REQ-OR-27..30, AC-OR-21, AC-OR-22).
func ResolveStageAssignment(
	policy *RolePolicy,
	catalog []ChoiceCatalogItem,
	localDeviceID string,
	brief string,
	taskOverrideChoiceID string,
	leadSelectedChoiceID string,
	leadReason string,
	fallbackProfile string,
) (ResolvedAssignment, []AssignmentAlternative, error) {
	// Absent policy inherits the fallback profile. Resolve both bare agent names
	// ("rina") and prefixed IDs ("lana-rina"). Never silently fall back to
	// catalog[0] when an explicit agent/profile is unknown!
	if policy == nil || len(policy.Choices) == 0 {
		if strings.TrimSpace(fallbackProfile) == "" {
			return ResolvedAssignment{}, nil, codedErr(ErrIncompatibleChoice, "unknown_agent", "no agent or executor is configured for this step", nil)
		}
		item, ok := canonicalProfileMatch(catalog, fallbackProfile)
		if !ok {
			if len(catalog) > 0 {
				return ResolvedAssignment{}, nil, codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("agent or profile %q is not authorized or does not exist in this scope", fallbackProfile), map[string]any{"profile_id": fallbackProfile})
			}
			return ResolvedAssignment{
				ProfileID: fallbackProfile,
				Executor:  fallbackProfile,
				DeviceID:  localDeviceID,
				Reason:    "Inherited default executor",
				Available: true,
			}, []AssignmentAlternative{}, nil
		}
		res := resolveOneChoice(StageChoice{ID: item.ID, ProfileID: item.ProfileID}, item, localDeviceID, inheritedAssignment, false)
		return res, []AssignmentAlternative{}, nil
	}

	// Build evaluated candidate list.
	type candidate struct {
		choice StageChoice
		item   ChoiceCatalogItem
		res    ResolvedAssignment
		score  int
	}
	cands := make([]candidate, 0, len(policy.Choices))
	byChoiceID := make(map[string]candidate, len(policy.Choices))
	for _, ch := range policy.Choices {
		item, ok := canonicalProfileMatch(catalog, ch.ProfileID)
		if !ok {
			// Member removed after preview or unauthorized in scope!
			c := candidate{
				choice: ch,
				res: ResolvedAssignment{
					ChoiceID:    ch.ID,
					ProfileID:   ch.ProfileID,
					Available:   false,
					Unavailable: fmt.Sprintf("profile %q is no longer authorized in this scope", ch.ProfileID),
					Reason:      fmt.Sprintf("profile %q is no longer authorized in this scope", ch.ProfileID),
				},
			}
			cands = append(cands, c)
			byChoiceID[ch.ID] = c
			continue
		}
		reason := ch.UseFor
		if reason == "" {
			reason = fmt.Sprintf("Eligible choice %s", item.Name)
		}
		res := resolveOneChoice(ch, item, localDeviceID, reason, policy.Mode == StagePolicyFixed)
		c := candidate{
			choice: ch,
			item:   item,
			res:    res,
			score:  scoreChoiceForBrief(ch, item, brief),
		}
		cands = append(cands, c)
		byChoiceID[ch.ID] = c
	}

	buildAlternatives := func(selectedID string) []AssignmentAlternative {
		alts := make([]AssignmentAlternative, 0, len(cands))
		for _, c := range cands {
			if c.choice.ID == selectedID {
				continue
			}
			r := c.res.Reason
			if !c.res.Available && c.res.Unavailable != "" {
				r = c.res.Unavailable
			}
			alts = append(alts, AssignmentAlternative{
				ChoiceID:     c.choice.ID,
				ProfileID:    c.choice.ProfileID,
				Executor:     c.res.Executor,
				ModelID:      c.res.ModelID,
				AccountLabel: c.res.AccountLabel,
				Available:    c.res.Available,
				Reason:       r,
			})
		}
		return alts
	}

	// 1. Owner task override takes highest precedence (REQ-OR-27).
	if taskOverrideChoiceID != "" {
		c, ok := byChoiceID[taskOverrideChoiceID]
		if !ok {
			return ResolvedAssignment{}, nil, codedErr(ErrIncompatibleChoice, "unauthorized_choice", fmt.Sprintf("override choice %q is not in the stage policy", taskOverrideChoiceID), nil)
		}
		c.res.Pinned = true
		c.res.Reason = "Owner task override"
		return c.res, buildAlternatives(c.choice.ID), nil
	}

	// 2. Fixed mode strictly selects fixed_choice_id (REQ-OR-27).
	if policy.Mode == StagePolicyFixed {
		c, ok := byChoiceID[policy.FixedChoiceID]
		if !ok {
			return ResolvedAssignment{}, nil, codedErr(ErrInvalidPolicy, "invalid_policy", fmt.Sprintf("fixed choice %q not found", policy.FixedChoiceID), nil)
		}
		c.res.Pinned = true
		if c.res.Reason == "" {
			c.res.Reason = "Fixed stage assignment"
		}
		return c.res, buildAlternatives(c.choice.ID), nil
	}

	// 3. Explicit lead selection (controlled coordinator choice).
	if leadSelectedChoiceID != "" {
		c, ok := byChoiceID[leadSelectedChoiceID]
		if !ok {
			return ResolvedAssignment{}, nil, codedErr(ErrIncompatibleChoice, "unauthorized_choice", fmt.Sprintf("lead selected choice %q which is not authorized", leadSelectedChoiceID), nil)
		}
		if leadReason != "" {
			c.res.Reason = leadReason
		}
		return c.res, buildAlternatives(c.choice.ID), nil
	}

	// 4. Lead chooses best available candidate matching brief & stage guidance.
	// A choice that costs money does not replace a plan that ran out of quota.
	pick := func(can func(c *candidate) bool) *candidate {
		var best *candidate
		for i := range cands {
			if c := &cands[i]; can(c) && (best == nil || c.score > best.score) {
				best = c
			}
		}
		return best
	}
	best := pick(func(c *candidate) bool { return c.res.Available })
	waits := pick(func(c *candidate) bool { return c.res.Available || c.res.ResumeAt != nil })
	if waits != nil && !waits.res.Available && !waits.res.Paid {
		best = pick(func(c *candidate) bool { return c.res.Available && !c.res.Paid })
	}
	if best != nil {
		return best.res, buildAlternatives(best.choice.ID), nil
	}
	if waits != nil {
		return waits.res, buildAlternatives(waits.choice.ID), nil
	}
	// None available — return the first choice with its precise unavailability reason.
	return cands[0].res, buildAlternatives(cands[0].choice.ID), nil
}

func resolveOneChoice(ch StageChoice, item ChoiceCatalogItem, localDeviceID, reason string, pinned bool) ResolvedAssignment {
	auto := ch.DeviceID == deviceAuto
	if auto {
		ch.DeviceID = ""
	}
	res := ResolvedAssignment{
		ChoiceID:   ch.ID,
		ProfileID:  item.ProfileID,
		Executor:   item.Executor,
		ProviderID: ch.ProviderID,
		ModelID:    ch.ModelID,
		Effort:     ch.Effort,
		DeviceID:   ch.DeviceID,
		Reason:     reason,
		Pinned:     pinned,
		Available:  item.Available,
		Paid:       item.Paid,
		modelAuto:  ch.ModelID == "",
		deviceAuto: auto,
	}
	if item.Kind == "native_agent" {
		res.AgentName = item.Name
	}
	if res.ProviderID == "" {
		res.ProviderID = item.DefaultProvider
	}
	if res.ModelID == "" {
		res.ModelID = item.DefaultModel
	}
	if item.Kind == "native_agent" {
		m, ok := choiceModel(item, res.ProviderID, res.ModelID)
		res.Paid = res.Paid || m.Paid || !ok && item.providerCosts(res.ProviderID, false)
	}
	if res.DeviceID == "" {
		res.DeviceID = localDeviceID
	}
	if item.unfit != "" {
		res.Available, res.Unavailable, res.unfit = false, item.unfit, true
		return res
	}
	if localDeviceID != "" && res.DeviceID != localDeviceID && (ch.Account == nil || ch.Account.Mode != AccountModePinned) {
		// The tools and accounts of this laptop say nothing about the other one,
		// which answers for itself when the step starts.
		res.Available = true
		res.AccountMode = AccountModeAuto
		return res
	}
	if !item.Available {
		res.Unavailable, res.ResumeAt = item.Reason, item.ResetAt
		if res.Unavailable == "" {
			res.Unavailable = fmt.Sprintf("%s is currently unavailable", item.Name)
		}
		return res
	}

	// Resolve account policy (REQ-OR-29, AC-OR-22):
	// - Pinned account is a strict pin (never falls back silently).
	// - Auto uses eligible Router pool ordered by priority, skipping disabled/signed-out/cooling.
	mode := AccountModeAuto
	if ch.Account != nil && ch.Account.Mode != "" {
		mode = ch.Account.Mode
	}
	res.AccountMode = mode

	if mode == AccountModePinned && ch.Account != nil {
		res.Pinned = true
		res.AccountRef = ch.Account.Ref
		res.AccountLabel = ch.Account.Label
		if res.AccountLabel == "" {
			res.AccountLabel = ch.Account.Ref
		}
		if ch.Account.DeviceID != "" {
			res.DeviceID = ch.Account.DeviceID
		}
		if ch.Account.DeviceID != "" && localDeviceID != "" && ch.Account.DeviceID != localDeviceID && !slices.Contains(item.Devices, ch.Account.DeviceID) {
			res.Available = false
			res.Unavailable = fmt.Sprintf("pinned account %q requires device %s which is unavailable", res.AccountLabel, ch.Account.DeviceID)
			return res
		}
		if len(item.Accounts) > 0 {
			found := false
			for _, acct := range item.Accounts {
				if acct.Ref == ch.Account.Ref {
					found = true
					if acct.Label != "" {
						res.AccountLabel = acct.Label
					}
					res.Paid = res.Paid || acct.Paid
					if !acct.Available {
						res.Available = false
						res.Unavailable, res.ResumeAt = acct.Reason, acct.ResetAt
						if strings.Contains(strings.ToLower(acct.Reason), "signed out") {
							res.Unavailable = fmt.Sprintf("%s account is signed out. Sign in to %s and retry", item.Name, item.Name)
						}
						if res.Unavailable == "" {
							res.Unavailable = fmt.Sprintf("pinned account %q is unavailable", res.AccountLabel)
						}
					}
					break
				}
			}
			if !found {
				res.Available = false
				res.Unavailable = fmt.Sprintf("pinned account %q is not configured on device %s", res.AccountLabel, res.DeviceID)
			}
		}
		return res
	}

	// Auto mode: select highest-priority available pooled account if accounts exist.
	if len(item.Accounts) > 0 {
		acct, unavailable, resetAt := autoAccount(item)
		if unavailable != "" {
			res.Available, res.Unavailable, res.ResumeAt = false, unavailable, resetAt
			res.noPlan = item.needsPaid() != nil
			return res
		}
		res.AccountRef, res.AccountLabel = acct.Ref, cmp.Or(acct.Label, acct.Ref)
	}
	return res
}

func scoreChoiceForBrief(ch StageChoice, item ChoiceCatalogItem, brief string) int {
	lowerBrief := strings.ToLower(brief)
	lowerUseFor := strings.ToLower(ch.UseFor)
	score := 10

	// Match task complexity cues against stage choice guidance.
	complexCue := strings.Contains(lowerBrief, "refactor") ||
		strings.Contains(lowerBrief, "cross-package") ||
		strings.Contains(lowerBrief, "architecture") ||
		strings.Contains(lowerBrief, "complex") ||
		strings.Contains(lowerBrief, "shared session")
	smallCue := strings.Contains(lowerBrief, "small") ||
		strings.Contains(lowerBrief, "edge case") ||
		strings.Contains(lowerBrief, "localized") ||
		strings.Contains(lowerBrief, "typo") ||
		strings.Contains(lowerBrief, "parser")

	if complexCue && (strings.Contains(lowerUseFor, "complex") || strings.Contains(lowerUseFor, "cross-package") || strings.Contains(lowerUseFor, "refactor") || strings.Contains(strings.ToLower(ch.ID), "complex")) {
		score += 50
	}
	if smallCue && (strings.Contains(lowerUseFor, "small") || strings.Contains(lowerUseFor, "localized") || strings.Contains(lowerUseFor, "quick") || strings.Contains(strings.ToLower(ch.ID), "small")) {
		score += 50
	}

	// Token overlap between brief and use_for description.
	for _, word := range strings.Fields(lowerUseFor) {
		word = strings.Trim(word, ",.;:()")
		if len(word) >= 4 && strings.Contains(lowerBrief, word) {
			score += 5
		}
	}
	// Prefer native Lana agent slightly for small tasks if tied.
	if smallCue && item.Kind == "native_agent" {
		score += 10
	}
	return score
}
