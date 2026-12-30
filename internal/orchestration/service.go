package orchestration

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/id"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
)

// ProjectInfo is the minimal project metadata needed when operating in a
// project scope. Standalone Workbench scopes never call ProjectResolver.
type ProjectInfo struct {
	ID      string
	Name    string
	Folder  string
	Lead    string
	Members []string
}

// ProjectResolver looks up an existing project by ID (project scope only).
type ProjectResolver interface {
	GetProject(ctx context.Context, projectID string) (ProjectInfo, error)
}

// WorkflowBridge connects task orchestration and predefined Workflows
// bidirectionally without merging their models (REQ-OR-19, AC-OR-18).
type WorkflowBridge interface {
	StartWorkflow(ctx context.Context, workflowID, trigger string, input json.RawMessage) (runID string, err error)
}

// ServiceOptions configures Service.
type ServiceOptions struct {
	EvidenceHome    string
	Store           Store
	Adapters        *AdapterRegistry
	Catalog         CatalogProvider
	Admission       *ResourceAdmission
	Workspace       *WorkspaceManager
	Projects        ProjectResolver
	Peers           PeerTransport
	Workflows       WorkflowBridge
	Knowledge       KnowledgeSink
	LocalDeviceID   string
	Now             func() time.Time
	Logger          *slog.Logger
	TickInterval    time.Duration
	DisableAutoExec bool // when true, tests can drive DispatchReadyNodes deterministically
	// Notify hears when a task from a chat has a question for the owner or ended.
	Notify func(Notice)
	// Heard returns the notices about a task that its chat has in its log. It
	// reports false when the log cannot be read.
	Heard func(ctx context.Context, sessionID, taskID string) ([]string, bool)
}

// Service is the single Go application service for Spec 99 orchestration.
// UI routes, agent tools, Workbench MCP activation, automation triggers and
// linked-device peers all invoke commands through this service.
type Service struct {
	evidence     evidenceStore
	store        Store
	adapters     *AdapterRegistry
	catalog      CatalogProvider
	admission    *ResourceAdmission
	workspace    *WorkspaceManager
	projects     ProjectResolver
	peers        PeerTransport
	meters       sync.Map // attempt ID -> *attemptMeter while running
	reviewDrafts sync.Map // short-lived corrections keyed by attempt, never in task snapshots
	progress     sync.Map // attempt id -> *StepProgress of a running worker
	workflows    WorkflowBridge
	knowledge    KnowledgeSink
	remote       *RemoteExecutor
	paused       func() bool

	localDeviceID   string
	now             func() time.Time
	logger          *slog.Logger
	tickInterval    time.Duration
	lastCleanup     time.Time
	disableAutoExec bool

	mu         sync.RWMutex
	rootCtx    context.Context
	rootCancel context.CancelFunc
	started    bool
	wg         sync.WaitGroup

	// Serializes mutations per scope and per source session to prevent racing
	// chat activation vs manual conversion (REQ-OR-33, AC-OR-25).
	scopeLocks   sync.Map // scopeKey -> *sync.Mutex
	sessionLocks sync.Map // scopeKey+"|"+sessionID -> *sync.Mutex
	suggested    sync.Map // scopeKey+"|"+sessionID -> owner turn in which a task was only suggested

	// Tracks in-flight local attempts for cancellation, steer, take_over, give_back.
	liveMu       sync.Mutex
	liveAttempts map[string]*liveAttempt

	// Accounts whose quota ran out, and until when.
	restMu  sync.Mutex
	resting map[string]time.Time

	notify func(Notice)
	heard  func(ctx context.Context, sessionID, taskID string) ([]string, bool)

	learnMu sync.Mutex // one task at a time changes the notes

	maxBundle int64         // most bytes of commits for one step on another laptop
	linkPoll  time.Duration // time between two questions about such a step
}

type liveAttempt struct {
	attemptID          string
	taskID             string
	scopeKey           string
	nodeID             string
	adapter            Adapter
	handle             ExecutionHandle
	cancel             context.CancelFunc
	done               chan struct{}
	leaseKey           string
	alloc              WorktreeAllocation
	adoptedBaseline    map[string]string
	hasAdoptedBaseline bool
}

// NewService constructs a durable orchestration Service.
func NewService(opts ServiceOptions) *Service {
	if opts.Store == nil {
		opts.Store = NewMemStore()
	}
	if opts.Notify != nil {
		opts.Store = noticeStore{opts.Store, opts.Notify}
	}
	if opts.Adapters == nil {
		opts.Adapters = NewAdapterRegistry()
		RegisterDefaultAdapters(opts.Adapters, nil)
	}
	if opts.Admission == nil {
		opts.Admission = NewResourceAdmission(nil)
	}
	if opts.Workspace == nil {
		opts.Workspace = NewWorkspaceManager(nil)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.TickInterval <= 0 {
		opts.TickInterval = 5 * time.Second
	}
	if opts.LocalDeviceID == "" {
		if opts.Catalog != nil && opts.Catalog.LocalDeviceID() != "" {
			opts.LocalDeviceID = opts.Catalog.LocalDeviceID()
		} else {
			opts.LocalDeviceID = "local"
		}
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	s := &Service{
		evidence:        newEvidenceStore(opts.EvidenceHome),
		store:           opts.Store,
		adapters:        opts.Adapters,
		catalog:         opts.Catalog,
		admission:       opts.Admission,
		workspace:       opts.Workspace,
		projects:        opts.Projects,
		peers:           opts.Peers,
		workflows:       opts.Workflows,
		knowledge:       opts.Knowledge,
		localDeviceID:   opts.LocalDeviceID,
		now:             opts.Now,
		logger:          opts.Logger,
		tickInterval:    opts.TickInterval,
		disableAutoExec: opts.DisableAutoExec,
		rootCtx:         rootCtx,
		rootCancel:      rootCancel,
		liveAttempts:    map[string]*liveAttempt{},
		maxBundle:       maxBundleBytes,
		linkPoll:        time.Second,
		notify:          opts.Notify,
		heard:           opts.Heard,
	}
	s.remote = NewRemoteExecutor(s)
	return s
}

// Remote returns the destination-side RemoteExecutor for Phase 7 peer routes.
func (s *Service) Remote() *RemoteExecutor { return s.remote }

// Adapters returns the service's role-independent adapter registry.
func (s *Service) Adapters() *AdapterRegistry { return s.adapters }

// SetWorkbenchPaneControl wires a real WorkbenchPaneControl into all registered
// CLI executor adapters (claude-code, codex, antigravity, command-code, dsh)
// while leaving the native Lana agent adapter untouched (Round 2 Item D).
func (s *Service) SetWorkbenchPaneControl(pane WorkbenchPaneControl) {
	if s.adapters == nil {
		return
	}
	for _, a := range s.adapters.List() {
		if a.ID() == "lana" {
			continue
		}
		if cli, ok := a.(*BuiltinCLIAdapter); ok {
			cli.SetPaneControl(pane)
		}
	}
}

// Admission returns the service's resource & concurrency admission controller.
func (s *Service) Admission() *ResourceAdmission { return s.admission }

// Workspace returns the service's Git/worktree manager.
func (s *Service) Workspace() *WorkspaceManager { return s.workspace }

// LocalDeviceID returns the stable device identifier for this daemon.
func (s *Service) LocalDeviceID() string {
	s.mu.RLock()
	id := s.localDeviceID
	s.mu.RUnlock()
	if id == "" && s.catalog != nil {
		id = s.catalog.LocalDeviceID()
	}
	if id == "" {
		return "local"
	}
	return id
}

// SetPeerTransport installs or updates the linked-device transport (wired by
// cmd/lana once devices runtime initializes).
func (s *Service) SetPeerTransport(p PeerTransport, localDeviceID string) {
	s.mu.Lock()
	s.peers = p
	if localDeviceID != "" {
		s.localDeviceID = localDeviceID
	}
	s.mu.Unlock()
}

// SetPaused gives a function that tells whether the daemon is about to stop.
// While it does, no new step starts: the stop would only cut it off. The step
// waits and starts after the restart.
func (s *Service) SetPaused(paused func() bool) {
	s.mu.Lock()
	s.paused = paused
	s.mu.Unlock()
}

func (s *Service) isPaused() bool {
	s.mu.RLock()
	paused := s.paused
	s.mu.RUnlock()
	return paused != nil && paused()
}

// SetCatalog installs or updates the live catalog provider.
func (s *Service) SetCatalog(c CatalogProvider) {
	s.mu.Lock()
	s.catalog = c
	s.mu.Unlock()
}

// SetWorkflowBridge installs the bidirectional Workflow bridge.
func (s *Service) SetWorkflowBridge(b WorkflowBridge) {
	s.mu.Lock()
	s.workflows = b
	s.mu.Unlock()
}

// SetKnowledgeSink installs the project-only knowledge learning sink.
func (s *Service) SetKnowledgeSink(k KnowledgeSink) {
	s.mu.Lock()
	s.knowledge = k
	s.mu.Unlock()
}

// SetProjectResolver installs the project resolver (used only for project scope).
func (s *Service) SetProjectResolver(p ProjectResolver) {
	s.mu.Lock()
	s.projects = p
	s.mu.Unlock()
}

func (s *Service) rootContext() context.Context {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rootCtx
}

func (s *Service) scopeMutex(scopeKey string) *sync.Mutex {
	v, _ := s.scopeLocks.LoadOrStore(scopeKey, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Service) sessionMutex(scopeKey, sessionID string) *sync.Mutex {
	v, _ := s.sessionLocks.LoadOrStore(scopeKey+"|"+sessionID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// Start begins the durable daemon orchestration lifecycle (REQ-OR-16):
// 1. Reconciles any in-flight attempts or canceling tasks persisted before restart.
// 2. Starts the background scheduler pump (fair queued admissions, recurring/one-shot triggers, remote reconciliation).
func (s *Service) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	if s.rootCancel != nil {
		s.rootCancel()
	}
	s.rootCtx, s.rootCancel = context.WithCancel(ctx)
	runCtx := s.rootCtx
	s.mu.Unlock()

	for _, n := range s.missedNotices(runCtx) {
		go s.notify(n)
	}
	if err := s.ReconcileOnStartup(runCtx); err != nil && runCtx.Err() == nil {
		s.logger.Warn("orchestration: startup reconciliation", "error", err)
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.cleanupDue(runCtx)
		ticker := time.NewTicker(s.tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				s.Tick(runCtx)
			}
		}
	}()
}

// Close cancels background loops and waits for active goroutines to settle
// before the daemon closes its SQLite store.
func (s *Service) Close() {
	if s.remote != nil {
		s.remote.Close()
	}
	s.mu.Lock()
	cancel := s.rootCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	for _, a := range s.adapters.List() {
		if c, ok := a.(interface{ Close() }); ok {
			c.Close()
		}
	}
	s.evidence.close()
}

// Tick advances queued fair admissions, remote attempt observations and due
// scheduled triggers. Safe to call directly in tests.
func (s *Service) Tick(ctx context.Context) {
	if err := s.TickTriggers(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("orchestration: tick triggers", "error", err)
	}
	s.cleanupDue(ctx)
	if !s.disableAutoExec {
		s.resumeAfterQuota(ctx)
		s.resumePausing(ctx)
		s.reconcileRemotes(ctx)
		s.PumpQueuedTasks(ctx)
	}
}

// ProjectActiveBlockers lists unresolved active tasks blocking deletion/unlink
// of projectID (api-contract.md §Executor and resource contract #5).
func (s *Service) ProjectActiveBlockers(ctx context.Context, projectID string) ([]map[string]any, error) {
	scope := Scope{Kind: ScopeProject, ProjectID: projectID}
	tasks, _, err := s.store.ListTasks(ctx, scope.Key())
	if err != nil {
		return nil, err
	}
	var blockers []map[string]any
	for _, t := range tasks {
		if t.State.IsActive() {
			blockers = append(blockers, map[string]any{
				"task_id":  t.ID,
				"title":    t.Title,
				"state":    string(t.State),
				"stage_id": t.StageID,
			})
		}
	}
	return blockers, nil
}

// GetSettings returns the effective scoped policy document with provenance
// sources and device-wide limits (REQ-OR-09, REQ-OR-17).
func (s *Service) GetSettings(ctx context.Context, scope Scope) (ScopeSettings, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return ScopeSettings{}, err
	}
	return s.loadOrDefaultSettings(ctx, scope)
}

func (s *Service) loadOrDefaultSettings(ctx context.Context, scope Scope) (ScopeSettings, error) {
	st, ok, err := s.store.GetSettings(ctx, scope.Key())
	if err != nil {
		return ScopeSettings{}, err
	}
	if ok {
		if st.Profiles == nil {
			st.Profiles = []Profile{}
		}
		if st.Sources == nil {
			st.Sources = map[string]string{}
		}
		// An older document without the key gets the default. A stored 0 stays 0.
		if st.Limits.MaxRuntimeSeconds == 0 && !st.Limits.clearRuntime {
			st.Limits.MaxRuntimeSeconds = DefaultMaxRuntimeSeconds
		}
		if len(st.DefaultStages) == 0 && scope.Kind == ScopeWorkbench {
			st.DefaultStages = DefaultBoardStages()
		}
		return st, nil
	}

	coord := "lana"
	if scope.Kind == ScopeProject && s.projects != nil {
		if p, err := s.projects.GetProject(ctx, scope.ProjectID); err == nil && p.Lead != "" {
			coord = p.Lead
		}
	}
	if scope.Kind == ScopeWorkbench {
		coord = "claude-code"
	}
	devLim := s.admission.DeviceLimits()
	def := ScopeSettings{
		ScopeKey:          scope.Key(),
		Revision:          1,
		PolicyVersion:     1,
		Autonomy:          AutonomyAuto, // REQ-OR-10: Auto is default
		Coordinator:       coord,
		Reviewer:          coord,
		Profiles:          []Profile{},
		Limits:            devLim,
		Git:               DefaultGitPolicy(),
		KnowledgeLearning: scope.Kind == ScopeProject, // project tasks only (REQ-OR-20)
		Sources: map[string]string{
			"autonomy":    "default",
			"coordinator": "default",
			"reviewer":    "default",
			"limits":      "device_default",
			"git":         "default",
		},
		UpdatedAt: s.now().UTC(),
	}
	if scope.Kind == ScopeWorkbench {
		def.DefaultStages = DefaultBoardStages()
	}
	return def, nil
}

// PatchSettings updates scoped orchestration settings through UI, chat or
// Markdown profile with optimistic concurrency, command idempotency and
// permission preservation (REQ-OR-09, AC-OR-16).
func (s *Service) PatchSettings(ctx context.Context, scope Scope, actor string, patch SettingsPatch) (ScopeSettings, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return ScopeSettings{}, err
	}
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()

	payloadHash := hashPayload(patch)
	if patch.CommandID != "" {
		if rec, found, err := s.store.GetCommand(ctx, scope.Key(), patch.CommandID); err != nil {
			return ScopeSettings{}, err
		} else if found {
			if rec.Actor != actor {
				return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "command_id belongs to another actor", nil)
			}
			if rec.PayloadHash != payloadHash {
				return ScopeSettings{}, codedErr(ErrCommandConflict, "command_conflict", "command_id already used with different payload", nil)
			}
			var saved ScopeSettings
			if err := json.Unmarshal(rec.Response, &saved); err == nil {
				return saved, nil
			}
		}
	}

	cur, err := s.loadOrDefaultSettings(ctx, scope)
	if err != nil {
		return ScopeSettings{}, err
	}
	if patch.ExpectedRevision > 0 && cur.Revision != patch.ExpectedRevision {
		return ScopeSettings{}, codedErr(ErrStaleRevision, "stale_revision", fmt.Sprintf("settings revision %d does not match expected %d", cur.Revision, patch.ExpectedRevision), map[string]any{
			"current_revision": cur.Revision,
		})
	}

	// Apply natural-language chat instruction if provided.
	if strings.TrimSpace(patch.ChatInstruction) != "" {
		nlPatch, _ := ApplyNaturalLanguageSettings(patch.ChatInstruction, cur)
		if patch.Autonomy == nil {
			patch.Autonomy = nlPatch.Autonomy
		}
		if patch.Coordinator == nil {
			patch.Coordinator = nlPatch.Coordinator
		}
		if patch.Reviewer == nil {
			patch.Reviewer = nlPatch.Reviewer
		}
		if patch.Limits == nil {
			patch.Limits = nlPatch.Limits
		}
		if patch.Git == nil {
			patch.Git = nlPatch.Git
		}
		if patch.Source == "" {
			patch.Source = "chat"
		}
	}

	source := patch.Source
	if source == "" {
		source = "ui"
	}
	if cur.Sources == nil {
		cur.Sources = map[string]string{}
	}

	// Prevent permission expansion by unprivileged callers (REQ-OR-09, AC-OR-02, AC-OR-16).
	if len(patch.CallerPermissions) > 0 && patch.Git != nil {
		if patch.Git.AutoPush && !cur.Git.AutoPush && !slices.Contains(patch.CallerPermissions, "git.push") {
			return ScopeSettings{}, codedErr(ErrPermissionDenied, "forbidden", "caller is not authorized to enable git auto_push", nil)
		}
		if patch.Git.CreatePR && !cur.Git.CreatePR && !slices.Contains(patch.CallerPermissions, "git.pr") {
			return ScopeSettings{}, codedErr(ErrPermissionDenied, "forbidden", "caller is not authorized to enable PR/MR creation", nil)
		}
	}

	if patch.Git != nil && patch.Git.pushes() && !cur.Git.pushes() && !ownerAction(actor) {
		return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "only the owner turns on push, in the task settings", nil)
	}
	// With push on, Full auto sends results out without a question. An agent must
	// not turn that on, also not from an instruction in a chat.
	if patch.Autonomy != nil && *patch.Autonomy == AutonomyFullAuto && cur.Autonomy != AutonomyFullAuto && cur.Git.pushes() &&
		(len(patch.CallerPermissions) > 0 && !slices.Contains(patch.CallerPermissions, "git.push") || !ownerAction(actor)) {
		return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "Full auto pushes without asking here, so the owner turns it on in the task settings, not in chat", nil)
	}
	if patch.Autonomy != nil {
		if !ValidAutonomy(*patch.Autonomy) {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_autonomy", fmt.Sprintf("approval mode must be ask_first, auto or full_auto, got %q", *patch.Autonomy), nil)
		}
		cur.Autonomy = *patch.Autonomy
		cur.Sources["autonomy"] = source
	}
	if patch.Questions != nil {
		mode, err := questionsMode(*patch.Questions)
		if err != nil {
			return ScopeSettings{}, err
		}
		cur.Questions = cmp.Or(mode, QuestionsAuto)
		cur.Sources["questions"] = source
	}
	if patch.Coordinator != nil {
		v := strings.TrimSpace(*patch.Coordinator)
		if v == "" {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_coordinator", "coordinator cannot be empty", nil)
		}
		cur.Coordinator = v
		cur.Sources["coordinator"] = source
	}
	if patch.Reviewer != nil {
		v := strings.TrimSpace(*patch.Reviewer)
		if v == "" {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_reviewer", "reviewer cannot be empty", nil)
		}
		cur.Reviewer = v
		cur.Sources["reviewer"] = source
	}
	if patch.Limits != nil {
		lim := *patch.Limits
		if lim.ProgressWindow > 10000 {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_limits", "the progress window cannot exceed 10000 rounds", nil)
		}
		if lim.ProgressWindow < 0 || lim.MaxScopeConcurrent < 0 || lim.MaxDeviceConcurrent < 0 || lim.DefaultRetryLimit < 0 || lim.MaxRuntimeSeconds < 0 || lim.MaxTokens < 0 || (lim.MaxCostUSD != nil && *lim.MaxCostUSD < 0) {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_limits", "limits and budgets must be non-negative", nil)
		}
		if lim.CPUHighWatermark < 0 || lim.CPUHighWatermark > 1.0 || lim.CPULowWatermark < 0 || lim.CPULowWatermark > 1.0 {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_limits", "CPU watermarks must be in (0, 1]", nil)
		}
		if lim.CPUHighWatermark > 0 && lim.CPULowWatermark > 0 && lim.CPULowWatermark >= lim.CPUHighWatermark {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_limits", "cpu_low_watermark must be strictly less than cpu_high_watermark", nil)
		}
		if lim.MinAvailRAMMB > 0 && lim.ResumeAvailRAMMB > 0 && lim.ResumeAvailRAMMB < lim.MinAvailRAMMB {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_limits", "resume_avail_ram_mb must be >= min_avail_ram_mb", nil)
		}
		// Device-wide concurrency limits require owner authority (api-contract.md).
		isOwnerActor := actor == "owner" || strings.HasPrefix(actor, "owner:")
		if lim.MaxDeviceConcurrent > 0 && lim.MaxDeviceConcurrent != cur.Limits.MaxDeviceConcurrent && !isOwnerActor {
			return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "changing device-wide concurrency limits requires owner authority", nil)
		}
		if scope.Kind == ScopeProject && lim.MaxTokens > cur.Limits.MaxTokens {
			return ScopeSettings{}, codedErr(ErrInvalidInput, "token_limit_retired", "a project has no token limit for its tasks any more. An older limit can only be removed, with 0", map[string]any{"max_tokens": cur.Limits.MaxTokens})
		}
		if lim.MaxScopeConcurrent > 0 {
			cur.Limits.MaxScopeConcurrent = lim.MaxScopeConcurrent
		}
		if lim.MaxDeviceConcurrent > 0 {
			cur.Limits.MaxDeviceConcurrent = lim.MaxDeviceConcurrent
			s.admission.SetDeviceLimits(lim)
		}
		if lim.CPUHighWatermark > 0 {
			cur.Limits.CPUHighWatermark = lim.CPUHighWatermark
		}
		if lim.CPULowWatermark > 0 {
			cur.Limits.CPULowWatermark = lim.CPULowWatermark
		}
		if lim.MinAvailRAMMB > 0 {
			cur.Limits.MinAvailRAMMB = lim.MinAvailRAMMB
		}
		if lim.ResumeAvailRAMMB > 0 {
			cur.Limits.ResumeAvailRAMMB = lim.ResumeAvailRAMMB
		}
		if lim.ProgressWindow > 0 {
			cur.Limits.ProgressWindow = lim.ProgressWindow
		}
		if lim.DefaultRetryLimit > 0 {
			cur.Limits.DefaultRetryLimit = lim.DefaultRetryLimit
		}
		if lim.MaxHandoffs > 0 {
			cur.Limits.MaxHandoffs = lim.MaxHandoffs
		}
		switch { // Without a word about it an older limit stays.
		case lim.MaxRuntimeSeconds > 0:
			cur.Limits.MaxRuntimeSeconds = lim.MaxRuntimeSeconds
			cur.Limits.clearRuntime = false
		case lim.clearRuntime:
			cur.Limits.MaxRuntimeSeconds = 0
			cur.Limits.clearRuntime = true
		}
		switch { // Without a word about it an older limit stays.
		case lim.MaxTokens > 0:
			cur.Limits.MaxTokens = lim.MaxTokens
		case lim.clearTokens && cur.Limits.MaxTokens > 0:
			if !isOwnerActor {
				return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "removing the token limit requires owner authority", nil)
			}
			cur.Limits.MaxTokens = 0
		}
		cur.Limits.MaxCostUSD = lim.MaxCostUSD
		cur.Limits.HardBudget = lim.HardBudget
		cur.Sources["limits"] = source
		s.admission.SetScopeLimits(scope.Key(), cur.Limits)
	}
	if patch.Git != nil {
		cur.Git = *patch.Git
		cur.Sources["git"] = source
	}
	if patch.Profiles != nil {
		for _, p := range *patch.Profiles {
			if strings.TrimSpace(p.Executor) == "" {
				return ScopeSettings{}, codedErr(ErrInvalidInput, "invalid_profile", "every profile must specify an executor", nil)
			}
		}
		cur.Profiles = *patch.Profiles
		cur.Sources["profiles"] = source
	}
	if strings.TrimSpace(patch.MarkdownProfile) != "" {
		prof, err := ImportProfileMarkdown(patch.MarkdownProfile)
		if err != nil {
			return ScopeSettings{}, err
		}
		replaced := false
		for i := range cur.Profiles {
			if cur.Profiles[i].ID == prof.ID {
				cur.Profiles[i] = prof
				replaced = true
				break
			}
		}
		if !replaced {
			cur.Profiles = append(cur.Profiles, prof)
		}
		cur.Sources["profiles"] = "markdown"
	}
	if err := s.checkSettingsAgents(ctx, scope, patch, cur); err != nil {
		return ScopeSettings{}, err
	}
	if patch.DoneWhen != nil {
		if err := validateDefaults(patch.DoneWhen, nil); err != nil {
			return ScopeSettings{}, err
		}
		cur.DoneWhen = patch.DoneWhen
		cur.PolicyVersion++
		cur.Sources["done_when"] = source
	}
	if patch.EvidenceRequests != nil {
		if err := validateEvidenceRequests(patch.EvidenceRequests); err != nil {
			return ScopeSettings{}, err
		}
		cur.EvidenceRequests = patch.EvidenceRequests
	}
	if patch.DefaultStages != nil {
		if err := validateDefaults(nil, *patch.DefaultStages); err != nil {
			return ScopeSettings{}, err
		}
		catalog, _ := s.ListChoices(ctx, scope, "", "")
		for i := range *patch.DefaultStages {
			if err := validateEvidenceRequests((*patch.DefaultStages)[i].EvidenceRequests); err != nil {
				return ScopeSettings{}, err
			}
			for _, rp := range (*patch.DefaultStages)[i].RolePolicies {
				if err := ValidateRolePolicy(rp, catalog, s.LocalDeviceID()); err != nil {
					return ScopeSettings{}, err
				}
			}
		}
		cur.DefaultStages = *patch.DefaultStages
		cur.PolicyVersion++
		cur.Sources["stages"] = source
	}
	if patch.DeviceMappings != nil {
		cur.DeviceMappings = *patch.DeviceMappings
		cur.Sources["device_mappings"] = source
	}
	if patch.KnowledgeLearning != nil {
		// Standalone Workbench tasks never publish to Project Knowledge (REQ-OR-20, REQ-OR-35).
		if scope.Kind == ScopeWorkbench && *patch.KnowledgeLearning {
			return ScopeSettings{}, codedErr(ErrForbidden, "forbidden", "project knowledge learning is only available in project scope", nil)
		}
		cur.KnowledgeLearning = *patch.KnowledgeLearning
		cur.Sources["knowledge_learning"] = source
	}

	prevRev := cur.Revision
	// First write if settings didn't exist yet has expectedRevision 0 in store.
	_, existed, _ := s.store.GetSettings(ctx, scope.Key())
	storeExpected := prevRev
	if !existed {
		storeExpected = 0
	}
	cur.Revision = prevRev + 1
	cur.PolicyVersion++
	cur.UpdatedAt = s.now().UTC()

	respBytes, _ := json.Marshal(cur)
	var cmd *CommandRecord
	if patch.CommandID != "" {
		cmd = &CommandRecord{
			ScopeKey:    scope.Key(),
			CommandID:   patch.CommandID,
			Actor:       actor,
			PayloadHash: payloadHash,
			StatusCode:  200,
			Response:    respBytes,
			CreatedAt:   cur.UpdatedAt,
		}
	}
	ev := &Event{
		ID:        newID("ev"),
		ScopeKey:  scope.Key(),
		Type:      "settings.updated",
		Actor:     actor,
		Revision:  cur.Revision,
		Data:      map[string]any{"source": source, "autonomy": string(cur.Autonomy)},
		CreatedAt: cur.UpdatedAt,
	}
	if err := s.store.SaveSettings(ctx, cur, storeExpected, ev, cmd); err != nil {
		return ScopeSettings{}, err
	}
	return cur, nil
}

// ListChoices builds the live, scope-authorized choice catalog for UI pickers,
// stage policies and lead selection (REQ-OR-27..29, api-contract.md).
// Account credentials are NEVER exposed — only safe labels and availability.
func (s *Service) ListChoices(ctx context.Context, scope Scope, role, deviceFilter string) ([]ChoiceCatalogItem, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return nil, err
	}
	localDev := s.LocalDeviceID()
	onlineDevices := []string{localDev}
	if s.catalog != nil {
		for _, d := range s.catalog.OnlineDevices(ctx) {
			if d != "" && !slices.Contains(onlineDevices, d) {
				onlineDevices = append(onlineDevices, d)
			}
		}
	}
	if deviceFilter != "" && !slices.Contains(onlineDevices, deviceFilter) {
		return []ChoiceCatalogItem{}, nil
	}

	var choices []ChoiceCatalogItem
	// 1. Native Lana Harness agents authorized in this scope (REQ-OR-28).
	if s.catalog != nil {
		lanaAdapter, hasLana := s.adapters.Get("lana")
		var lanaCaps AdapterCapabilities
		lanaAvail := true
		lanaReason := ""
		if hasLana {
			lanaCaps = lanaAdapter.Capabilities()
			lanaAvail, lanaReason = lanaAdapter.Available(ctx)
		} else {
			lanaCaps = AdapterCapabilities{
				Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
				StructuredDelegation: true,
				Start:                true,
				Observe:              true,
				Stop:                 true,
			}
		}
		for _, ag := range s.catalog.NativeAgents(ctx, scope) {
			if role != "" && !lanaCaps.SupportsRole(role) {
				continue
			}
			models := s.catalog.ModelsForExecutor(ctx, "lana", ag.ProviderID)
			if len(models) == 0 && ag.ModelID != "" {
				models = []ChoiceModelInfo{{
					ID:         ag.ModelID,
					ProviderID: ag.ProviderID,
					Name:       ag.ModelID,
					Available:  true,
				}}
			}
			if scope.Kind != ScopeProject { // Only a project keeps apart what costs money.
				models = slices.Clone(models)
				for i := range models {
					models[i].Paid = false
				}
			}
			available, reason := lanaAvail, lanaReason
			if available && ag.Unavailable != "" {
				available, reason = false, ag.Unavailable
			}
			choices = append(choices, ChoiceCatalogItem{
				Skills:          ag.Skills,
				Tools:           ag.Tools,
				Paid:            ag.Paid && scope.Kind == ScopeProject,
				ID:              "lana-" + ag.Name,
				ProfileID:       "lana-" + ag.Name,
				Kind:            "native_agent",
				Name:            ag.Name,
				Executor:        "lana",
				Available:       available,
				Reason:          reason,
				Roles:           lanaCaps.Roles,
				Capabilities:    lanaCaps,
				DefaultProvider: ag.ProviderID,
				DefaultModel:    ag.ModelID,
				Models:          models,
				AccountModes:    []string{AccountModeAuto},
				Accounts:        []ChoiceAccountInfo{},
				Devices:         onlineDevices,
			})
		}
	}

	// 2. Registered tool/executor adapters (REQ-OR-08, REQ-OR-27, REQ-OR-29).
	for _, adapter := range s.adapters.List() {
		caps := adapter.Capabilities()
		if role != "" && !caps.SupportsRole(role) {
			continue
		}
		avail, reason := adapter.Available(ctx)
		noWork := cannotWork(adapter)
		if role == RoleWorker && noWork != "" {
			avail, reason = false, noWork
		}
		var models []ChoiceModelInfo
		var accounts []ChoiceAccountInfo
		if s.catalog != nil {
			models = s.catalog.ModelsForExecutor(ctx, adapter.ID(), "")
			for _, acct := range s.catalog.AccountsForExecutor(ctx, adapter.ID()) {
				if deviceFilter != "" && acct.DeviceID != "" && acct.DeviceID != deviceFilter {
					continue
				}
				acctAvail := !acct.Disabled && acct.SignedIn && !acct.Cooling && acct.Compatible
				acctReason := acct.Reason
				if !acctAvail && acctReason == "" {
					switch {
					case acct.Disabled:
						acctReason = "account is disabled"
					case !acct.SignedIn:
						acctReason = "account is signed out"
					case acct.Cooling:
						acctReason = "account is cooling down"
					case !acct.Compatible:
						acctReason = "account is incompatible"
					}
				}
				var resetAt *time.Time
				if !acct.CoolingUntil.IsZero() {
					resetAt = &acct.CoolingUntil
				}
				accounts = append(accounts, ChoiceAccountInfo{
					Paid:      acct.Paid && scope.Kind == ScopeProject,
					ResetAt:   resetAt,
					Ref:       acct.Ref,
					Label:     acct.Label,
					DeviceID:  acct.DeviceID,
					Available: acctAvail,
					InPool:    acct.InPool,
					Priority:  acct.Priority,
					Reason:    acctReason,
				})
			}
		}
		if models == nil {
			models = []ChoiceModelInfo{}
		}
		if accounts == nil {
			accounts = []ChoiceAccountInfo{}
		}
		accountModes := []string{AccountModePinned}
		if caps.SupportsAccountPool {
			accountModes = []string{AccountModeAuto, AccountModePinned}
		}
		choices = append(choices, ChoiceCatalogItem{
			ID:           adapter.ID(),
			ProfileID:    adapter.ID(),
			Kind:         "tool",
			Paid:         adapter.ID() == "dsh" && scope.Kind == ScopeProject, // It has only its API key.
			Name:         adapter.Name(),
			Executor:     adapter.ID(),
			Available:    avail,
			Reason:       reason,
			Roles:        caps.Roles,
			Capabilities: caps,
			Models:       models,
			AccountModes: accountModes,
			Accounts:     accounts,
			Devices:      onlineDevices,
			CannotWork:   noWork,
		})
	}
	// 3. Saved & Markdown-imported scoped profiles (Item 5c).
	if settings, serr := s.loadOrDefaultSettings(ctx, scope); serr == nil && len(settings.Profiles) > 0 {
		seenIDs := make(map[string]bool, len(choices))
		byExec := make(map[string]ChoiceCatalogItem, len(choices))
		for _, ch := range choices {
			seenIDs[ch.ProfileID] = true
			seenIDs[ch.ID] = true
			if ch.Kind == "tool" {
				byExec[ch.Executor] = ch
			}
		}
		for _, prof := range settings.Profiles {
			if strings.TrimSpace(prof.ID) == "" || seenIDs[prof.ID] {
				continue
			}
			base, hasBase := byExec[prof.Executor]
			if !hasBase {
				if ad, ok := s.adapters.Get(prof.Executor); ok {
					avail, reason := ad.Available(ctx)
					base = ChoiceCatalogItem{
						Executor:     ad.ID(),
						Available:    avail,
						Reason:       reason,
						Roles:        ad.Capabilities().Roles,
						Capabilities: ad.Capabilities(),
						Models:       []ChoiceModelInfo{},
						AccountModes: []string{AccountModeAuto, AccountModePinned},
						Accounts:     []ChoiceAccountInfo{},
						Devices:      onlineDevices,
					}
				} else {
					base = ChoiceCatalogItem{
						Executor:  prof.Executor,
						Available: false,
						Reason:    fmt.Sprintf("executor %q is not registered", prof.Executor),
						Roles:     []string{RoleWorker},
						Models:    []ChoiceModelInfo{},
						Accounts:  []ChoiceAccountInfo{},
						Devices:   onlineDevices,
					}
				}
			}
			if role != "" && !base.Capabilities.SupportsRole(role) {
				continue
			}
			kind := prof.Kind
			if kind == "" {
				if prof.Executor == "lana" || prof.AgentName != "" {
					kind = "native_agent"
				} else {
					kind = "tool"
				}
			}
			models := slices.Clone(base.Models)
			if prof.ModelID != "" {
				found := false
				for _, m := range models {
					if m.ID == prof.ModelID || m.Address == prof.ModelID {
						found = true
						break
					}
				}
				if !found {
					models = append(models, ChoiceModelInfo{
						ID:         prof.ModelID,
						ProviderID: prof.ProviderID,
						Name:       prof.ModelID,
						Available:  base.Available,
					})
				}
			}
			if models == nil {
				models = []ChoiceModelInfo{}
			}
			accounts := slices.Clone(base.Accounts)
			if accounts == nil {
				accounts = []ChoiceAccountInfo{}
			}
			devs := prof.AllowedDevices
			if len(devs) == 0 {
				devs = onlineDevices
			}
			if deviceFilter != "" && !slices.Contains(devs, deviceFilter) {
				continue
			}
			name := prof.Name
			if kind == "native_agent" && prof.AgentName != "" {
				name = prof.AgentName
			}
			if name == "" {
				name = prof.ID
			}
			choices = append(choices, ChoiceCatalogItem{
				Skills:          prof.Skills,
				ID:              prof.ID,
				ProfileID:       prof.ID,
				Kind:            kind,
				Name:            name,
				Executor:        prof.Executor,
				Available:       base.Available,
				Reason:          base.Reason,
				Roles:           base.Roles,
				Capabilities:    base.Capabilities,
				DefaultProvider: prof.ProviderID,
				DefaultModel:    prof.ModelID,
				Models:          models,
				AccountModes:    base.AccountModes,
				Accounts:        accounts,
				Devices:         devs,
				CannotWork:      base.CannotWork,
			})
			seenIDs[prof.ID] = true
		}
	}

	if choices == nil {
		choices = []ChoiceCatalogItem{}
	}
	if scope.Kind == ScopeProject {
		s.projectAccounts(ctx, choices)
	}
	return choices, nil
}

// AssignmentPreviewRequest evaluates a sample brief or task against a saved or
// draft stage policy without launching any worker (REQ-OR-30, AC-OR-23).
type AssignmentPreviewRequest struct {
	BoardID          string      `json:"board_id,omitempty"`
	StageID          string      `json:"stage_id,omitempty"`
	Role             string      `json:"role,omitempty"`
	TaskID           string      `json:"task_id,omitempty"`
	Brief            string      `json:"brief,omitempty"`
	OverrideChoiceID string      `json:"override_choice_id,omitempty"`
	DraftPolicy      *RolePolicy `json:"draft_policy,omitempty"`
}

// PreviewAssignment returns a recommendation, reason, availability and
// alternatives without reserving compute slots or starting any executor.
func (s *Service) PreviewAssignment(ctx context.Context, scope Scope, req AssignmentPreviewRequest) (AssignmentPreviewResult, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return AssignmentPreviewResult{}, err
	}
	role := req.Role
	if role == "" {
		role = RoleWorker
	}
	brief := req.Brief
	if req.TaskID != "" {
		task, err := s.store.GetTask(ctx, scope.Key(), req.TaskID)
		if err != nil {
			return AssignmentPreviewResult{}, err
		}
		if brief == "" {
			brief = task.Brief
		}
		if req.BoardID == "" {
			req.BoardID = task.BoardID
		}
		if req.StageID == "" {
			req.StageID = task.StageID
		}
	}

	catalog, err := s.ListChoices(ctx, scope, role, "")
	if err != nil {
		return AssignmentPreviewResult{}, err
	}

	var policy *RolePolicy
	policyRev := 1
	if req.DraftPolicy != nil {
		if err := ValidateRolePolicy(req.DraftPolicy, catalog, s.LocalDeviceID()); err != nil {
			return AssignmentPreviewResult{}, err
		}
		policy = req.DraftPolicy
	} else {
		stages, rev, err := s.resolveStagesForScope(ctx, scope, req.BoardID)
		if err != nil {
			return AssignmentPreviewResult{}, err
		}
		policyRev = rev
		stageID := req.StageID
		if stageID == "" {
			stageID = StageInProgress
		}
		for _, st := range stages {
			if st.ID == stageID && st.RolePolicies != nil {
				policy = st.RolePolicies[role]
				break
			}
		}
	}

	settings, _ := s.loadOrDefaultSettings(ctx, scope)
	fallback := settings.Coordinator
	if role == RoleReviewer && settings.Reviewer != "" {
		fallback = settings.Reviewer
	}
	if scope.Kind == ScopeProject {
		if stages, _, err := s.resolveStagesForScope(ctx, scope, req.BoardID); err == nil {
			st, _ := stagePolicy(stages, cmp.Or(req.StageID, StageInProgress), role)
			catalog = fitCatalog(catalog, st, role)
		}
	}
	resolved, alts, err := ResolveStageAssignment(policy, catalog, s.LocalDeviceID(), brief, req.OverrideChoiceID, "", "", fallback)
	if err != nil {
		return AssignmentPreviewResult{}, err
	}
	reason := resolved.Reason
	if !resolved.Available && resolved.Unavailable != "" {
		reason = resolved.Unavailable
	}
	return AssignmentPreviewResult{
		RecommendedChoiceID: resolved.ChoiceID,
		ProfileID:           resolved.ProfileID,
		Executor:            resolved.Executor,
		ProviderID:          resolved.ProviderID,
		ModelID:             resolved.ModelID,
		AccountMode:         resolved.AccountMode,
		AccountLabel:        resolved.AccountLabel,
		DeviceID:            resolved.DeviceID,
		Available:           resolved.Available,
		Reason:              reason,
		PolicyRevision:      policyRev,
		Alternatives:        alts,
	}, nil
}

// ActivationRequest is the authenticated request from Claude Code's
// lana_task_start tool or manual Workbench "Make this a task" conversion
// (REQ-OR-31..35, AC-OR-24..28).
type ActivationRequest struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests,omitempty"`
	Scope            Scope             `json:"scope"`
	SourceSessionID  string            `json:"source_session_id"`
	OwnerTurnID      string            `json:"owner_turn_id,omitempty"`
	OwnerMessage     string            `json:"owner_message"`
	Title            string            `json:"title,omitempty"`
	Goal             string            `json:"goal"`
	Constraints      []string          `json:"constraints,omitempty"`
	ArtifactRefs     []string          `json:"artifact_refs,omitempty"`
	Workspace        string            `json:"workspace,omitempty"`
	BoardID          string            `json:"board_id,omitempty"` // explicit project origin only
	Autonomy         AutonomyMode      `json:"autonomy,omitempty"`
	Questions        string            `json:"questions,omitempty"`
	Coordinator      string            `json:"coordinator,omitempty"`
	Reviewer         string            `json:"reviewer,omitempty"`
	ManualConvert    bool              `json:"manual_convert,omitempty"`
	SeparateTask     bool              `json:"separate_task,omitempty"`
	Actor            string            `json:"actor,omitempty"`
	CommandID        string            `json:"command_id,omitempty"`
	Plan             *Plan             `json:"plan,omitempty"`
	Steps            []ActivationStep  `json:"steps,omitempty"`
	ReuseInFlight    bool              `json:"reuse_in_flight,omitempty"`
	ContextRefs      map[string]string `json:"context_refs,omitempty"`
	DoneWhen         []DoneWhenItem    `json:"done_when,omitempty"`
}

// ActivateFromSession creates, reuses or updates a managed task bound to an
// authenticated Workbench/Claude Code session. Racing manual conversion,
// POST /tasks with source_session_id, repeated requests and lost responses
// converge atomically on ONE task (REQ-OR-33, AC-OR-24, AC-OR-25, AC-OR-26, AC-OR-28).
func (s *Service) ActivateFromSession(ctx context.Context, req ActivationRequest) (ActivationReceipt, error) {
	if err := s.verifyScope(ctx, req.Scope); err != nil {
		return ActivationReceipt{}, err
	}
	if req.Scope.Kind == ScopeWorkbench && strings.TrimSpace(req.BoardID) != "" {
		return ActivationReceipt{}, codedErr(ErrBoardOnlyProject, "invalid_request", "standalone Workbench tasks cannot bind a project board", nil)
	}
	if req.Autonomy != "" && !ValidAutonomy(req.Autonomy) {
		return ActivationReceipt{}, codedErr(ErrInvalidInput, "invalid_autonomy", fmt.Sprintf("invalid autonomy mode %q", req.Autonomy), nil)
	}
	sessionID := strings.TrimSpace(req.SourceSessionID)
	if sessionID == "" {
		return ActivationReceipt{}, codedErr(ErrInvalidInput, "invalid_request", "source_session_id is required", nil)
	}
	actor := req.Actor
	if actor == "" {
		actor = "owner"
	}

	// Serialize chat activation, POST /tasks with source_session_id and manual
	// conversion for the same session!
	smu := s.sessionMutex(req.Scope.Key(), sessionID)
	smu.Lock()
	defer smu.Unlock()

	// Check existing association for this exact owner turn (idempotent replay / lost ack).
	if req.OwnerTurnID != "" && !req.SeparateTask {
		if assoc, ok, err := s.store.GetSourceAssociation(ctx, req.Scope.Key(), sessionID, req.OwnerTurnID); err == nil && ok {
			if task, err := s.store.GetTask(ctx, req.Scope.Key(), assoc.TaskID); err == nil {
				return s.buildReceipt(ctx, task, true, pendingDecisionID(task)), nil
			}
		}
	}

	activeAssoc, hasActive, _ := s.store.FindActiveSourceAssociation(ctx, req.Scope.Key(), sessionID)
	rememberTurn := func(taskID string) { // A replay of the turn gets the same receipt.
		if req.OwnerTurnID != "" {
			_ = s.store.SaveSourceAssociation(ctx, SourceAssociation{
				ScopeKey:        req.Scope.Key(),
				SourceSessionID: sessionID,
				OwnerTurnID:     req.OwnerTurnID,
				TaskID:          taskID,
				Workspace:       req.Workspace,
				CreatedAt:       s.now().UTC(),
			})
		}
	}

	// Intent classification for non-manual Claude Code chat activations (REQ-OR-31, AC-OR-26).
	if !req.ManualConvert {
		intent := ClassifyActivationIntent(req.OwnerMessage, req.Goal, hasActive && !req.SeparateTask)
		suggest := req.Scope.Kind == ScopeProject && intent.canSuggest()
		if req.Scope.Kind == ScopeProject {
			key := req.Scope.Key() + "|" + sessionID
			if turn, ok := s.suggested.Load(key); ok && !intent.Activate && turn != req.OwnerTurnID && isConsent(req.OwnerMessage) {
				intent, suggest = startIntent(req.Goal), false // The owner agreed to the suggested task.
			}
			if intent.Activate {
				s.suggested.Delete(key)
			} else if suggest {
				s.suggested.Store(key, req.OwnerTurnID)
			}
		}
		if intent.ClarificationNeeded != "" {
			return ActivationReceipt{
				Scope:               req.Scope,
				State:               "clarification_needed",
				ClarificationNeeded: intent.ClarificationNeeded,
				NextAction:          "clarify_goal",
			}, nil
		}
		if !intent.Activate {
			msg := intent.Reason
			if suggest {
				msg += ". Go on in chat. For complex work you may suggest a Lana task in one sentence; call this again only after the owner says yes"
			}
			return ActivationReceipt{}, codedErr(ErrForbidden, "activation_declined", msg, nil)
		}
		if intent.Action == "cancel" && hasActive && !req.SeparateTask {
			task, err := s.store.GetTask(ctx, req.Scope.Key(), activeAssoc.TaskID)
			if err == nil {
				canceled, cerr := s.PerformTaskAction(ctx, req.Scope, task.ID, actor, TaskActionRequest{
					CommandID:        deriveActivationCommandID(sessionID, req.OwnerTurnID, "cancel"),
					ExpectedRevision: task.Revision,
					Action:           "cancel",
					Reason:           "Canceled by owner in conversation",
				})
				if cerr != nil {
					return ActivationReceipt{}, cerr
				}
				return s.buildReceipt(ctx, canceled, true, ""), nil
			}
		}
		if rs := activationEvidence(req); len(rs) > 0 && hasActive && !req.SeparateTask {
			task, err := s.PerformTaskAction(ctx, req.Scope, activeAssoc.TaskID, actor, TaskActionRequest{CommandID: deriveActivationCommandID(sessionID, req.OwnerTurnID, "request_evidence"), Action: "request_evidence", EvidenceRequests: rs})
			if err != nil {
				return ActivationReceipt{}, err
			}
			return s.buildReceipt(ctx, task, true, pendingDecisionID(task)), nil
		}
		if intent.Action == "followup" && hasActive && !req.SeparateTask {
			task, err := s.store.GetTask(ctx, req.Scope.Key(), activeAssoc.TaskID)
			if err == nil {
				goal := cmp.Or(strings.TrimSpace(req.Goal), strings.TrimSpace(req.OwnerMessage))
				updated, uerr := s.PerformTaskAction(ctx, req.Scope, task.ID, actor, TaskActionRequest{
					CommandID:        deriveActivationCommandID(sessionID, req.OwnerTurnID, "followup"),
					ExpectedRevision: task.Revision,
					Action:           "edit_plan",
					Edits:            []PlanEdit{{Op: "add_after", Step: &ActivationStep{ID: task.freeStepID("followup"), Title: capRunes(firstLine(goal, 0), 72), Goal: goal}}},
					Reason:           "Follow-up added from conversation",
				})
				if uerr != nil {
					return ActivationReceipt{}, uerr
				}
				rememberTurn(task.ID)
				return s.buildReceipt(ctx, updated, true, pendingDecisionID(updated)), nil
			}
		}
	}

	// Converge repeated requests or manual conversion onto the active session task
	// unless explicitly distinct work was requested (REQ-OR-33, AC-OR-25).
	if hasActive && !req.SeparateTask {
		if task, err := s.store.GetTask(ctx, req.Scope.Key(), activeAssoc.TaskID); err == nil {
			rememberTurn(task.ID)
			return s.buildReceipt(ctx, task, true, pendingDecisionID(task)), nil
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = firstLine(req.Goal, 72)
	}
	if title == "" {
		title = "Managed task"
	}
	if req.Scope.Kind == ScopeProject && wantsPlanFirst(req.OwnerMessage) {
		req.Autonomy = AutonomyAskFirst
	}

	// Transfer only scoped brief, constraints and permitted artifact refs —
	// never unrelated chat, raw terminal output or credentials (REQ-OR-34, AC-OR-26).
	var briefBuilder strings.Builder
	briefBuilder.WriteString(RedactSensitive(strings.TrimSpace(req.Goal)))
	if len(req.Constraints) > 0 {
		briefBuilder.WriteString("\nConstraints: ")
		briefBuilder.WriteString(RedactSensitive(strings.Join(req.Constraints, "; ")))
	}
	if len(req.ArtifactRefs) > 0 {
		briefBuilder.WriteString("\nReferences: ")
		briefBuilder.WriteString(RedactSensitive(strings.Join(req.ArtifactRefs, ", ")))
	}

	// Round 2 Item F: if optional caller steps were supplied via lana_task_start,
	// build and validate a multi-step Plan against the scope's authorized choices
	// and graph rules (falling back to the simple two-step plan when omitted).
	planToUse := req.Plan
	if planToUse == nil && len(req.Steps) > 0 {
		built, berr := s.buildPlanFromActivationSteps(ctx, req, title, briefBuilder.String())
		if berr != nil {
			return ActivationReceipt{}, berr
		}
		planToUse = &built
	} else if planToUse == nil && req.ReuseInFlight {
		// Simple two-step plan from Claude Code pane: mark the single work step
		// as AdoptedCallerSession when its executor matches the caller pane so
		// it can work in-session and report via lana_task_report_step.
		settings, _ := s.loadOrDefaultSettings(ctx, req.Scope)
		stages, _, _ := s.resolveStagesForScope(ctx, req.Scope, req.BoardID)
		coord := strings.TrimSpace(req.Coordinator)
		if coord == "" {
			coord = settings.Coordinator
		}
		if coord == "" {
			coord = "claude-code"
		}
		rev := strings.TrimSpace(req.Reviewer)
		if rev == "" {
			rev = settings.Reviewer
		}
		if rev == "" {
			rev = coord
		}
		if catalog, cerr := s.ListChoices(ctx, req.Scope, "", ""); cerr == nil && len(catalog) > 0 {
			if m, ok := canonicalProfileMatch(catalog, coord); ok {
				coord = m.ID
			}
			if m, ok := canonicalProfileMatch(catalog, rev); ok {
				rev = m.ID
			}
		}
		defPlan := s.buildDefaultPlan(ctx, req.Scope, stages, title, briefBuilder.String(), "", coord, rev, nil, actor, s.now().UTC())
		for i := range defPlan.Nodes {
			if defPlan.Nodes[i].Kind == "work" {
				defPlan.Nodes[i].AdoptedCallerSession = true
				break
			}
		}
		planToUse = &defPlan
	}

	cmdID := req.CommandID
	if cmdID == "" {
		cmdID = deriveActivationCommandID(sessionID, req.OwnerTurnID, title)
	}

	created, err := s.createTaskSessionLocked(ctx, req.Scope, actor, CreateTaskRequest{
		EvidenceRequests: activationEvidence(req),
		Title:            title,
		Brief:            briefBuilder.String(),
		BoardID:          req.BoardID,
		SourceSessionID:  sessionID,
		OwnerTurnID:      req.OwnerTurnID,
		SeparateTask:     req.SeparateTask,
		Autonomy:         req.Autonomy,
		Questions:        req.Questions,
		Coordinator:      req.Coordinator,
		Reviewer:         req.Reviewer,
		Workspace:        req.Workspace,
		Plan:             planToUse,
		CommandID:        cmdID,
		DoneWhen:         req.DoneWhen,
	})
	if err != nil {
		return ActivationReceipt{}, err
	}

	return s.buildReceipt(ctx, created, true, pendingDecisionID(created)), nil
}

// buildPlanFromActivationSteps constructs a validated multi-step DAG from
// lana_task_start's optional steps parameter (Round 2 Item F), validating every
// requested agent/profile against the scope's authorized catalog and appending
// an independent review node if none was specified.
func (s *Service) buildPlanFromActivationSteps(ctx context.Context, req ActivationRequest, title, brief string) (Plan, error) {
	catalog, err := s.ListChoices(ctx, req.Scope, "", "")
	if err != nil {
		return Plan{}, err
	}
	settings, _ := s.loadOrDefaultSettings(ctx, req.Scope)
	stages, _, _ := s.resolveStagesForScope(ctx, req.Scope, req.BoardID)
	reviewStage := findStageByKind(stages, StageReview, StageReview)

	defaultCoord := strings.TrimSpace(req.Coordinator)
	if defaultCoord == "" {
		defaultCoord = settings.Coordinator
	}
	if defaultCoord == "" {
		defaultCoord = "claude-code"
	}

	var laptops []Laptop
	nodes := make([]PlanNode, 0, len(req.Steps)+1)
	inputs := []PlanEdge{}
	hasReview := false
	workAssignees := map[string]bool{}
	callerAdoptedAssigned := false

	for i, st := range req.Steps {
		if laptops == nil && st.Laptop != "" {
			laptops = s.Laptops(ctx)
		}
		node, serr := s.planNodeFromActivationStep(laptops, catalog, settings, stages, defaultCoord, req.Reviewer, st, i, req.ReuseInFlight && !callerAdoptedAssigned, workAssignees)
		if serr != nil {
			return Plan{}, serr
		}
		if node.AdoptedCallerSession {
			callerAdoptedAssigned = true
		}
		if node.Kind == "review" {
			hasReview = true
		}
		nodes = append(nodes, node)
		inputs = append(inputs, inputEdges(node.ID, st.Inputs)...)
	}

	// Automatically append an independent review step if none was supplied!
	if !hasReview {
		var leafWorkIDs []string
		hasDepOn := map[string]bool{}
		for _, n := range nodes {
			for _, d := range n.DependsOn {
				hasDepOn[d] = true
			}
		}
		for _, n := range nodes {
			if n.Kind == "work" && !hasDepOn[n.ID] {
				leafWorkIDs = append(leafWorkIDs, n.ID)
			}
		}
		if len(leafWorkIDs) == 0 {
			for _, n := range nodes {
				if n.Kind == "work" {
					leafWorkIDs = append(leafWorkIDs, n.ID)
				}
			}
		}

		revID := ""
		revProfile := ""
		if strings.TrimSpace(req.Reviewer) != "" {
			if m, ok := canonicalProfileMatch(catalog, req.Reviewer); ok {
				revID, revProfile = m.ID, m.ProfileID
			} else if len(catalog) == 0 {
				revID = req.Reviewer
			}
		}
		named := revID != ""
		if revID == "" {
			for _, ch := range catalog {
				if !ch.Available || !ch.Capabilities.SupportsRole(RoleReviewer) {
					continue
				}
				if !workAssignees[ch.ID] && !workAssignees[ch.ProfileID] {
					revID, revProfile = ch.ID, ch.ProfileID
					break
				}
			}
		}
		if revID == "" && settings.Reviewer != "" {
			if m, ok := canonicalProfileMatch(catalog, settings.Reviewer); ok {
				revID, revProfile = m.ID, m.ProfileID
			} else {
				revID = settings.Reviewer
			}
			named = settings.namesReviewer()
		}
		if revID == "" {
			revID = defaultCoord
		}
		reason := ""
		if req.Scope.Kind == ScopeProject && !named {
			reason = inheritedAssignment // Nobody chose this agent, so the owner is asked.
		}
		nodes = append(nodes, PlanNode{
			ID:              "review",
			Title:           "Review",
			Kind:            "review",
			StageID:         reviewStage,
			State:           NodePending,
			Assignee:        revID,
			ProfileID:       revProfile,
			ChoiceID:        revID,
			Role:            RoleReviewer,
			DeviceID:        stageLaptop(stages, reviewStage, RoleReviewer, revProfile),
			SameAgentReview: workAssignees[revID] || (revProfile != "" && workAssignees[revProfile]),

			AssignmentReason: reason,

			Goal:      "Independently verify combined candidate changes for: " + title,
			DependsOn: leafWorkIDs,
		})
	}

	plan := Plan{
		Revision: 1,
		Goal:     brief,
		Nodes:    nodes,
		Edges:    inputs,
	}
	if err := ValidatePlan(&plan); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// planNodeFromActivationStep validates one caller-supplied ActivationStep
// against the scope catalog and stages and converts it into a pending PlanNode.
// Both lana_task_start and revise_plan use it so step parsing stays identical.
func (s *Service) planNodeFromActivationStep(
	laptops []Laptop,
	catalog []ChoiceCatalogItem,
	settings ScopeSettings,
	stages []Stage,
	defaultCoord, reviewer string,
	st ActivationStep,
	index int,
	allowAdoptCaller bool,
	workAssignees map[string]bool,
) (PlanNode, error) {
	stepID := strings.TrimSpace(st.ID)
	if stepID == "" {
		stepID = fmt.Sprintf("step-%d", index+1)
	}
	stepTitle := strings.TrimSpace(st.Title)
	if stepTitle == "" {
		stepTitle = firstLine(st.Goal, 72)
	}
	if stepTitle == "" {
		return PlanNode{}, codedErr(ErrInvalidGraph, "invalid_step", fmt.Sprintf("step %d requires a title or goal", index+1), nil)
	}
	kind := strings.ToLower(strings.TrimSpace(st.Kind))
	if kind == "" {
		kind = "work"
	}
	if kind != "work" && kind != "review" {
		return PlanNode{}, codedErr(ErrInvalidGraph, "invalid_step", fmt.Sprintf("step %q has unsupported kind %q", stepID, kind), nil)
	}

	reqChoice := strings.TrimSpace(st.Profile)
	if reqChoice == "" {
		reqChoice = strings.TrimSpace(st.Agent)
	}
	var resolvedID, resolvedProfile, resolvedExecutor string
	model, effort := strings.TrimSpace(st.Model), strings.TrimSpace(st.Effort)
	provider := ""
	if reqChoice != "" {
		if len(catalog) > 0 {
			m, ok := canonicalProfileMatch(catalog, reqChoice)
			if !ok {
				return PlanNode{}, codedErr(ErrIncompatibleChoice, "unknown_agent", fmt.Sprintf("step %q requested unauthorized or unknown agent/profile %q", stepID, reqChoice), map[string]any{"step_id": stepID, "agent": reqChoice})
			}
			resolvedID = m.ID
			resolvedProfile = m.ProfileID
			resolvedExecutor = m.Executor
			if err := validateChoiceModelAndAccount(StageChoice{ID: m.ID, ProfileID: m.ProfileID, ModelID: model}, m, s.LocalDeviceID()); err != nil {
				return PlanNode{}, err
			}
			if err := validateChoiceEffort(m, "", model, effort); err != nil {
				return PlanNode{}, err
			}
			if info, ok := choiceModel(m, "", model); ok && model != "" {
				model, provider = info.ID, info.ProviderID
			}
		} else {
			resolvedID = reqChoice
			resolvedProfile = reqChoice
			resolvedExecutor = reqChoice
		}
	} else if kind == "review" {
		resolvedID = strings.TrimSpace(reviewer)
		if resolvedID == "" {
			resolvedID = settings.Reviewer
		}
		if resolvedID == "" {
			resolvedID = defaultCoord
		}
		if m, ok := canonicalProfileMatch(catalog, resolvedID); ok {
			resolvedID = m.ID
			resolvedProfile = m.ProfileID
			resolvedExecutor = m.Executor
		}
	} else {
		resolvedID = defaultCoord
		if m, ok := canonicalProfileMatch(catalog, defaultCoord); ok {
			resolvedID = m.ID
			resolvedProfile = m.ProfileID
			resolvedExecutor = m.Executor
		}
	}

	role := RoleWorker
	stageID := findStageByKind(stages, StageInProgress, StageInProgress)
	if kind == "review" {
		role = RoleReviewer
		stageID = findStageByKind(stages, StageReview, StageReview)
	} else if workAssignees != nil {
		workAssignees[resolvedID] = true
		if resolvedProfile != "" {
			workAssignees[resolvedProfile] = true
		}
	}
	if name := strings.TrimSpace(st.Stage); name != "" && kind == "work" {
		i := slices.IndexFunc(stages, func(s Stage) bool {
			return s.worksOn() && (strings.EqualFold(s.ID, name) || strings.EqualFold(s.Name, name))
		})
		if i < 0 {
			return PlanNode{}, codedErr(ErrInvalidGraph, "unknown_stage", fmt.Sprintf("step %q names %q, which is no work stage of this board", stepID, name), map[string]any{"step_id": stepID, "stage": name})
		}
		stageID = stages[i].ID
	}

	// Mark at most ONE compatible work step (matching the calling Claude/pane
	// executor) as AdoptedCallerSession so the owner's pane keeps that part
	// while other steps run in separate Lana agent sessions!
	// A step with a model or effort of its own runs apart: the pane keeps the
	// model it was started with.
	adoptedCaller := allowAdoptCaller && kind == "work" && resolvedExecutor != "lana" && model == "" && effort == ""

	device, err := s.laptopFor(laptops, st.Laptop, resolvedExecutor, resolvedID, role)
	if err != nil {
		return PlanNode{}, err
	}
	if device == "" && st.Laptop == "" && resolvedProfile != "" {
		// The owner can place an agent of a stage on a laptop.
		device = stageLaptop(stages, stageID, role, resolvedProfile)
	}
	adoptedCaller = adoptedCaller && device == "" && st.Account == ""
	var account ChoiceAccountInfo
	if label := strings.TrimSpace(st.Account); label != "" && !strings.EqualFold(label, "auto") {
		item, ok := canonicalProfileMatch(catalog, resolvedProfile)
		if !ok || reqChoice == "" || device != "" && device != "local" && device != s.LocalDeviceID() {
			return PlanNode{}, codedErr(ErrInvalidInput, "account_profile", "choose a local profile for a step account", nil)
		}
		account, err = item.stepAccount(label, s.LocalDeviceID())
		if err != nil {
			return PlanNode{}, err
		}
		device = s.LocalDeviceID()
	}

	goal := strings.TrimSpace(st.Goal)
	if goal == "" {
		goal = stepTitle
	}
	reason := ""
	if reqChoice == "" && strings.HasPrefix(settings.ScopeKey, "project:") {
		reason = inheritedAssignment
	}
	deps := slices.Clone(st.DependsOn)
	if deps == nil {
		deps = []string{}
	}
	for _, in := range st.Inputs {
		if !slices.Contains(deps, in.Step) {
			deps = append(deps, in.Step)
		}
	}
	checks := slices.Clone(st.Checks)
	if ask := strings.TrimSpace(st.Approval); ask != "" && kind == "work" {
		checks = append(checks, StageGate{ID: "owner_approval", Kind: "human_approval", Name: capRunes(ask, 300), Required: true})
	}
	return PlanNode{
		ID:                   stepID,
		Title:                stepTitle,
		Kind:                 kind,
		StageID:              stageID,
		State:                NodePending,
		Assignee:             resolvedID,
		ProfileID:            resolvedProfile,
		ChoiceID:             resolvedID,
		AssignmentReason:     reason,
		Role:                 role,
		DeviceID:             device,
		Goal:                 goal,
		ScopePaths:           slices.Clone(st.ScopePaths),
		ExpectedOutputs:      slices.Clone(st.ExpectedOutputs),
		DependsOn:            deps,
		AdoptedCallerSession: adoptedCaller,
		AccountLabel:         account.Label,
		AccountRef:           account.Ref,
		Pinned:               account.Ref != "",
		Checks:               checks,
		ProviderID:           provider,
		ModelID:              model,
		Effort:               effort,
		Group:                strings.TrimSpace(st.Group),
		Contracts:            slices.Clone(st.Contracts),
		SideEffectRisk:       st.External,
	}, nil
}

// inputEdges are the edges of the named outputs that a step needs.
func inputEdges(to string, inputs []StepInput) []PlanEdge {
	var out []PlanEdge
	for _, in := range inputs {
		out = append(out, PlanEdge{From: strings.TrimSpace(in.Step), To: to, Kind: EdgeInput, ArtifactName: strings.TrimSpace(in.Name), Required: true})
	}
	return out
}

func pendingDecisionID(task Task) string {
	for _, d := range task.Decisions {
		if d.Status == "pending" {
			return d.ID
		}
	}
	return ""
}

func (s *Service) buildReceipt(ctx context.Context, task Task, reused bool, pendingDecision string) ActivationReceipt {
	var projID any = nil
	var boardID any = nil
	if task.Scope.Kind == ScopeProject {
		projID = task.ProjectID
		if task.BoardID != "" {
			boardID = task.BoardID
		}
	}
	var nextAction any = nil
	if pendingDecision != "" {
		nextAction = map[string]any{
			"kind":        "approve_plan",
			"decision_id": pendingDecision,
		}
	}
	var avail []ActivationChoiceSummary
	if catalog, err := s.ListChoices(ctx, task.Scope, "", ""); err == nil && len(catalog) > 0 {
		avail = make([]ActivationChoiceSummary, 0, len(catalog))
		for _, ch := range catalog {
			avail = append(avail, ActivationChoiceSummary{
				ID:        ch.ID,
				Name:      ch.Name,
				Executor:  ch.Executor,
				Roles:     slices.Clone(ch.Roles),
				Available: ch.Available,
			})
		}
	}
	tCopy := task
	s.addPaneEvidenceInstructions(&tCopy)
	return ActivationReceipt{
		TaskID:              task.ID,
		TaskKey:             task.Key,
		Scope:               task.Scope,
		ProjectID:           projID,
		BoardID:             boardID,
		State:               string(task.State),
		PlanRevision:        task.PlanRevision,
		SourceSessionReused: reused,
		NextAction:          nextAction,
		DecisionID:          pendingDecision,
		AvailableChoices:    avail,
		Task:                &tCopy,
	}
}

// CreateTrigger registers a manual, one-shot, recurring or event-based task trigger (REQ-OR-19).
func (s *Service) CreateTrigger(ctx context.Context, scope Scope, trig Trigger) (Trigger, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Trigger{}, err
	}
	if strings.TrimSpace(trig.Name) == "" {
		return Trigger{}, codedErr(ErrInvalidInput, "invalid_trigger", "trigger name is required", nil)
	}
	if trig.Kind == "" {
		trig.Kind = "manual"
	}
	switch trig.Kind {
	case "manual", "one_shot", "recurring", "event", "workflow":
	default:
		return Trigger{}, codedErr(ErrInvalidInput, "invalid_trigger", fmt.Sprintf("unsupported trigger kind %q", trig.Kind), nil)
	}
	if trig.Kind == "recurring" {
		if _, err := workflow.ParseCron(trig.Cron); err != nil {
			return Trigger{}, codedErr(ErrInvalidInput, "invalid_cron", err.Error(), nil)
		}
	}
	if trig.Kind == "one_shot" && trig.RunAt == nil {
		return Trigger{}, codedErr(ErrInvalidInput, "invalid_trigger", "one_shot trigger requires run_at", nil)
	}
	if scope.Kind == ScopeWorkbench && trig.BoardID != "" {
		return Trigger{}, codedErr(ErrBoardOnlyProject, "invalid_request", "workbench trigger cannot bind a project board", nil)
	}
	now := s.now().UTC()
	if trig.ID == "" {
		trig.ID = newID("trg")
	}
	trig.ScopeKey = scope.Key()
	trig.CreatedAt = now
	trig.UpdatedAt = now
	if err := s.store.SaveTrigger(ctx, trig); err != nil {
		return Trigger{}, err
	}
	return trig, nil
}

// ListTriggers lists triggers configured for scope.
func (s *Service) ListTriggers(ctx context.Context, scope Scope) ([]Trigger, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return nil, err
	}
	list, err := s.store.ListTriggers(ctx, scope.Key())
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []Trigger{}
	}
	return list, nil
}

// DeleteTrigger removes a trigger from scope.
func (s *Service) DeleteTrigger(ctx context.Context, scope Scope, triggerID string) error {
	if err := s.verifyScope(ctx, scope); err != nil {
		return err
	}
	return s.store.DeleteTrigger(ctx, scope.Key(), triggerID)
}

// FireTriggerRequest triggers a task with occurrence deduplication and cause-chain
// recursion protection (REQ-OR-19, AC-OR-18).
type FireTriggerRequest struct {
	OccurrenceKey string   `json:"occurrence_key,omitempty"`
	EventID       string   `json:"event_id,omitempty"`
	Source        string   `json:"source,omitempty"`
	WorkflowRunID string   `json:"workflow_run_id,omitempty"`
	CauseChain    []string `json:"cause_chain,omitempty"`
	Title         string   `json:"title,omitempty"`
	Brief         string   `json:"brief,omitempty"`
	Actor         string   `json:"actor,omitempty"`
}

// FireTrigger fires triggerID once per occurrence key and prevents recursive
// workflow <-> task call chains (AC-OR-18).
func (s *Service) FireTrigger(ctx context.Context, scope Scope, triggerID string, req FireTriggerRequest) (Task, bool, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return Task{}, false, err
	}
	trig, err := s.store.GetTrigger(ctx, scope.Key(), triggerID)
	if err != nil {
		return Task{}, false, err
	}

	// Guard against recursive call chains (api-contract.md, AC-OR-18).
	selfAnchor := "trigger:" + trig.ID
	if slices.Contains(req.CauseChain, selfAnchor) {
		return Task{}, false, codedErr(ErrRecursiveTrigger, "recursive_trigger", fmt.Sprintf("recursive trigger chain detected for %s", trig.ID), map[string]any{"cause_chain": req.CauseChain})
	}
	if trig.WorkflowID != "" && slices.Contains(req.CauseChain, "workflow:"+trig.WorkflowID) {
		return Task{}, false, codedErr(ErrRecursiveTrigger, "recursive_trigger", fmt.Sprintf("recursive call chain between task trigger %s and workflow %s", trig.ID, trig.WorkflowID), map[string]any{"cause_chain": req.CauseChain})
	}

	occKey := req.OccurrenceKey
	if occKey == "" {
		switch {
		case req.Source != "" && req.EventID != "":
			occKey = fmt.Sprintf("event:%s:%s:%s", trig.ID, req.Source, req.EventID)
		case req.WorkflowRunID != "":
			occKey = fmt.Sprintf("workflow:%s:%s", trig.ID, req.WorkflowRunID)
		default:
			occKey = fmt.Sprintf("manual:%s:%d", trig.ID, s.now().UTC().UnixNano())
		}
	}

	// Reserve occurrence key atomically before creating task; replays return existing task!
	tentativeID := newID("task")
	inserted, existingTaskID, err := s.store.RecordTriggerOccurrence(ctx, occKey, tentativeID, s.now().UTC())
	if err != nil {
		return Task{}, false, err
	}
	if !inserted {
		existing, gerr := s.store.GetTask(ctx, scope.Key(), existingTaskID)
		if gerr != nil {
			return Task{}, false, gerr
		}
		return existing, false, nil
	}

	title := req.Title
	if title == "" {
		title = trig.TitleTemplate
	}
	if title == "" {
		title = trig.Name
	}
	brief := req.Brief
	if brief == "" {
		brief = trig.BriefTemplate
	}
	actor := req.Actor
	if actor == "" {
		actor = "trigger:" + trig.ID
	}
	chain := append(slices.Clone(req.CauseChain), selfAnchor)
	if req.WorkflowRunID != "" {
		chain = append(chain, "workflow_run:"+req.WorkflowRunID)
	}
	task, err := s.CreateTask(ctx, scope, actor, CreateTaskRequest{
		ID:            tentativeID,
		Title:         title,
		Brief:         brief,
		BoardID:       trig.BoardID,
		Autonomy:      trig.Autonomy,
		WorkflowRunID: req.WorkflowRunID,
		CauseChain:    chain,
		CommandID:     "occ:" + occKey,
	})
	if err != nil {
		return Task{}, false, err
	}
	now := s.now().UTC()
	trig.LastFiredAt = &now
	if trig.Kind == "one_shot" {
		trig.Enabled = false
	}
	trig.UpdatedAt = now
	_ = s.store.SaveTrigger(ctx, trig)
	return task, true, nil
}

// InvokeWorkflowFromTask calls a published Workflow from a task with cause-chain
// propagation and recursive cycle protection (REQ-OR-19, AC-OR-18).
func (s *Service) InvokeWorkflowFromTask(ctx context.Context, scope Scope, taskID, workflowID string, input json.RawMessage) (string, error) {
	if err := s.verifyScope(ctx, scope); err != nil {
		return "", err
	}
	task, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return "", err
	}
	wfAnchor := "workflow:" + workflowID
	if slices.Contains(task.CauseChain, wfAnchor) {
		return "", codedErr(ErrRecursiveTrigger, "recursive_trigger", fmt.Sprintf("recursive task->workflow call rejected for %s", workflowID), map[string]any{"cause_chain": task.CauseChain})
	}
	s.mu.RLock()
	bridge := s.workflows
	s.mu.RUnlock()
	if bridge == nil {
		return "", codedErr(ErrNotFound, "workflows_unavailable", "workflow bridge is not configured", nil)
	}
	payload := map[string]any{
		"task_id":     task.ID,
		"scope":       task.Scope,
		"cause_chain": append(slices.Clone(task.CauseChain), "task:"+task.ID, wfAnchor),
	}
	if len(input) > 0 {
		var raw any
		if json.Unmarshal(input, &raw) == nil {
			payload["input"] = raw
		}
	}
	b, _ := json.Marshal(payload)
	return bridge.StartWorkflow(ctx, workflowID, "task:"+task.ID, b)
}

// TickTriggers evaluates all enabled one_shot and recurring triggers at s.now().
func (s *Service) TickTriggers(ctx context.Context) error {
	triggers, err := s.store.ListAllTriggers(ctx)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	for _, trig := range triggers {
		if !trig.Enabled {
			continue
		}
		scope, ok := parseScopeKey(trig.ScopeKey)
		if !ok {
			continue
		}
		switch trig.Kind {
		case "one_shot":
			if trig.RunAt != nil && !now.Before(*trig.RunAt) {
				occ := fmt.Sprintf("oneshot:%s:%d", trig.ID, trig.RunAt.UTC().Unix())
				_, _, _ = s.FireTrigger(ctx, scope, trig.ID, FireTriggerRequest{OccurrenceKey: occ, Actor: "scheduler"})
			}
		case "recurring":
			cron, err := workflow.ParseCron(trig.Cron)
			if err != nil {
				continue
			}
			slot := now.Truncate(time.Minute)
			if cron.Matches(slot) {
				if trig.LastFiredAt != nil && !trig.LastFiredAt.Before(slot) {
					continue
				}
				occ := fmt.Sprintf("cron:%s:%d", trig.ID, slot.Unix())
				_, _, _ = s.FireTrigger(ctx, scope, trig.ID, FireTriggerRequest{OccurrenceKey: occ, Actor: "scheduler"})
			}
		}
	}
	return nil
}

func (s *Service) verifyScope(ctx context.Context, scope Scope) error {
	if err := scope.Validate(); err != nil {
		return err
	}
	// Standalone Workbench scope NEVER touches ProjectResolver (REQ-OR-35).
	if scope.Kind == ScopeWorkbench {
		return nil
	}
	if s.projects != nil {
		if _, err := s.projects.GetProject(ctx, scope.ProjectID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return codedErr(ErrNotFound, "project_not_found", "project not found", nil)
			}
			return codedErr(ErrNotFound, "project_not_found", err.Error(), nil)
		}
	}
	return nil
}

func (s *Service) resolveStagesForScope(ctx context.Context, scope Scope, boardID string) ([]Stage, int, error) {
	if scope.Kind == ScopeWorkbench {
		st, err := s.loadOrDefaultSettings(ctx, scope)
		if err != nil {
			return nil, 0, err
		}
		stages := st.DefaultStages
		if len(stages) == 0 {
			stages = DefaultBoardStages()
		}
		return stages, st.PolicyVersion, nil
	}
	var board Board
	var err error
	if boardID != "" {
		board, err = s.store.GetBoard(ctx, scope.ProjectID, boardID)
		if err != nil {
			return nil, 0, err
		}
		return board.Stages, board.Version, nil
	}
	// Never call EnsureDefaultBoard here because callers may already hold
	// scopeMutex(scope.Key()); read persisted boards lock-free and fall back
	// to DefaultBoardStages() when none exists yet.
	boards, err := s.store.ListBoards(ctx, scope.ProjectID)
	if err != nil {
		return nil, 0, err
	}
	for _, b := range boards {
		if b.IsDefault {
			return b.Stages, b.Version, nil
		}
	}
	if len(boards) > 0 {
		return boards[0].Stages, boards[0].Version, nil
	}
	return DefaultBoardStages(), 1, nil
}

func parseScopeKey(key string) (Scope, bool) {
	if strings.HasPrefix(key, "project:") {
		id := strings.TrimPrefix(key, "project:")
		if id != "" {
			return Scope{Kind: ScopeProject, ProjectID: id}, true
		}
	}
	if strings.HasPrefix(key, "workbench:") {
		id := strings.TrimPrefix(key, "workbench:")
		if id != "" {
			return Scope{Kind: ScopeWorkbench, SpaceID: id}, true
		}
	}
	return Scope{}, false
}

func newID(prefix string) string {
	return prefix + "_" + id.New()
}

func hashPayload(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func deriveActivationCommandID(sessionID, turnID, salt string) string {
	h := sha256.Sum256([]byte(sessionID + "|" + turnID + "|" + salt))
	return "act_" + hex.EncodeToString(h[:12])
}

func firstLine(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if len(s) > maxLen && maxLen > 3 {
		return s[:maxLen-3] + "..."
	}
	return s
}
