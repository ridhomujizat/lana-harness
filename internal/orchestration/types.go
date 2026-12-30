// Package orchestration implements Spec 99: durable project and standalone
// Workbench task orchestration, board versioning, DAG planning, agent routing,
// verification gates, resource admission, automation triggers and distributed
// execution.
package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ScopeKind identifies whether an orchestration scope belongs to a Project or
// a standalone Workbench space (REQ-OR-35).
type ScopeKind string

const (
	ScopeProject   ScopeKind = "project"
	ScopeWorkbench ScopeKind = "workbench"
)

// Scope identifies an isolated task/event/policy boundary. Cross-scope
// references are strictly forbidden.
type Scope struct {
	Kind      ScopeKind `json:"kind"`
	ProjectID string    `json:"project_id,omitempty"`
	SpaceID   string    `json:"space_id,omitempty"`
}

// Key returns a unique canonical string key for persistence and indexing.
func (s Scope) Key() string {
	switch s.Kind {
	case ScopeProject:
		return "project:" + strings.TrimSpace(s.ProjectID)
	case ScopeWorkbench:
		return "workbench:" + strings.TrimSpace(s.SpaceID)
	default:
		return ""
	}
}

// Validate checks that the scope is well-formed and never mixes project and
// standalone Workbench identifiers.
func (s Scope) Validate() error {
	switch s.Kind {
	case ScopeProject:
		if strings.TrimSpace(s.ProjectID) == "" {
			return fmt.Errorf("%w: project_id is required for project scope", ErrInvalidInput)
		}
		if strings.TrimSpace(s.SpaceID) != "" {
			return fmt.Errorf("%w: space_id must be empty for project scope", ErrInvalidInput)
		}
		return nil
	case ScopeWorkbench:
		if strings.TrimSpace(s.SpaceID) == "" {
			return fmt.Errorf("%w: space_id is required for workbench scope", ErrInvalidInput)
		}
		if strings.TrimSpace(s.ProjectID) != "" {
			return fmt.Errorf("%w: project_id must be empty for workbench scope", ErrInvalidInput)
		}
		return nil
	default:
		return fmt.Errorf("%w: invalid scope kind %q", ErrInvalidInput, s.Kind)
	}
}

// Equal reports whether two scopes refer to the exact same boundary.
func (s Scope) Equal(other Scope) bool {
	return s.Kind == other.Kind &&
		strings.TrimSpace(s.ProjectID) == strings.TrimSpace(other.ProjectID) &&
		strings.TrimSpace(s.SpaceID) == strings.TrimSpace(other.SpaceID)
}

// AutonomyMode controls approval gating on task creation and execution
// (REQ-OR-10).
type AutonomyMode string

const (
	AutonomyAskFirst AutonomyMode = "ask_first"
	AutonomyAuto     AutonomyMode = "auto"
	AutonomyFullAuto AutonomyMode = "full_auto"
)

// ValidAutonomy reports whether mode is a valid approval mode.
func ValidAutonomy(mode AutonomyMode) bool {
	switch mode {
	case AutonomyAskFirst, AutonomyAuto, AutonomyFullAuto:
		return true
	}
	return false
}

// TaskState is the lifecycle state of a task (api-contract.md).
type TaskState string

const (
	TaskTodo       TaskState = "todo"
	TaskQueued     TaskState = "queued"
	TaskRunning    TaskState = "running"
	TaskReviewing  TaskState = "reviewing"
	TaskNeedsInput TaskState = "needs_input"
	TaskCanceling  TaskState = "canceling"
	TaskCanceled   TaskState = "canceled"
	TaskFailed     TaskState = "failed"
	TaskDone       TaskState = "done"
)

// IsTerminal reports whether the task state is terminal.
func (s TaskState) IsTerminal() bool {
	return s == TaskDone || s == TaskCanceled
}

// IsActive reports whether the task still holds unresolved work.
func (s TaskState) IsActive() bool {
	return !s.IsTerminal()
}

// NodeState is the lifecycle state of a plan node (api-contract.md).
type NodeState string

const (
	NodePending    NodeState = "pending"
	NodeQueued     NodeState = "queued"
	NodeRunning    NodeState = "running"
	NodeReviewing  NodeState = "reviewing"
	NodeNeedsInput NodeState = "needs_input"
	NodePassed     NodeState = "passed"
	NodeSkipped    NodeState = "skipped"
	NodeFailed     NodeState = "failed"
	NodeCanceling  NodeState = "canceling"
	NodeCanceled   NodeState = "canceled"
)

// IsTerminal reports whether the node state is finished.
func (s NodeState) IsTerminal() bool {
	switch s {
	case NodePassed, NodeSkipped, NodeCanceled:
		return true
	}
	return false
}

// Default stage IDs and exact required labels (REQ-OR-01).
const (
	StageTodo       = "todo"
	StageInProgress = "in_progress"
	StageReview     = "review"
	StageNeedYou    = "need_you"
	StageDone       = "done"
)

// Role names for orchestration assignments.
const (
	RoleCoordinator = "coordinator"
	RoleWorker      = "worker"
	RoleReviewer    = "reviewer"
)

// StagePolicyMode controls how an assignee is chosen at a stage (REQ-OR-27).
const (
	StagePolicyLeadChooses = "lead_chooses"
	StagePolicyFixed       = "fixed"
)

// AccountMode controls account resolution for a choice (REQ-OR-29).
const (
	AccountModeAuto   = "auto"
	AccountModePinned = "pinned"
)

// EdgeKind distinguishes ordering dependencies from required artifact inputs.
const (
	EdgeOrder = "order"
	EdgeInput = "input"
)

// InputOwner tracks who currently holds input control of a running attempt
// (REQ-OR-26).
const (
	InputOwnerCoordinator = "coordinator"
	InputOwnerOwner       = "owner"
)

// MigrationScope controls how live board edits affect existing tasks
// (REQ-OR-06).
const (
	MigrationFuture   = "future"
	MigrationActive   = "active"
	MigrationSelected = "selected"
)

// Error sentinels mapped to HTTP status codes by web/orchestration.go.
var (
	ErrNotFound           = errors.New("orchestration: resource not found")
	ErrForbidden          = errors.New("orchestration: action forbidden")
	ErrInvalidInput       = errors.New("orchestration: invalid input")
	ErrInvalidGraph       = errors.New("orchestration: invalid graph")
	ErrCycleDetected      = errors.New("orchestration: dependency cycle detected")
	ErrInvalidPolicy      = errors.New("orchestration: invalid policy")
	ErrIncompatibleChoice = errors.New("orchestration: incompatible choice")
	ErrStaleRevision      = errors.New("orchestration: stale revision")
	ErrStalePreview       = errors.New("orchestration: stale preview")
	ErrCommandConflict    = errors.New("orchestration: command_id reused with different payload")
	ErrGatePending        = errors.New("orchestration: required gate has not passed")
	ErrControlConflict    = errors.New("orchestration: conflicting input control")
	ErrCrossScope         = errors.New("orchestration: cross-scope reference is forbidden")
	ErrActiveTasksExist   = errors.New("orchestration: project has active unresolved tasks")
	ErrDeviceOffline      = errors.New("orchestration: target device is offline or incompatible")
	ErrStaleGeneration    = errors.New("orchestration: stale remote assignment generation")
	ErrRecursiveTrigger   = errors.New("orchestration: recursive workflow/task cause chain detected")
	ErrAlreadyResolved    = errors.New("orchestration: decision already resolved")
	ErrBoardOnlyProject   = errors.New("orchestration: boards are only supported for project scopes")
	ErrPermissionDenied   = errors.New("orchestration: permission expansion is not allowed")
)

// CodedError carries a structured API error code, HTTP status hint and safe
// details for recovery options.
type CodedError struct {
	Err     error
	Code    string
	Message string
	Details map[string]any
}

func (e *CodedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}

func (e *CodedError) Unwrap() error { return e.Err }

func codedErr(base error, code, msg string, details map[string]any) error {
	return &CodedError{Err: base, Code: code, Message: msg, Details: details}
}

// AccountBinding configures auto vs pinned account selection (REQ-OR-29).
type AccountBinding struct {
	Mode     string `json:"mode"` // "auto" | "pinned"
	DeviceID string `json:"device_id,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Label    string `json:"label,omitempty"`
}

// StageChoice is one eligible agent/tool choice in a stage role policy.
type StageChoice struct {
	ID         string          `json:"id"`
	ProfileID  string          `json:"profile_id"`
	ProviderID string          `json:"provider_id,omitempty"`
	ModelID    string          `json:"model_id,omitempty"`
	Effort     string          `json:"effort,omitempty"`
	Account    *AccountBinding `json:"account,omitempty"`
	DeviceID   string          `json:"device_id,omitempty"`
	UseFor     string          `json:"use_for,omitempty"`
}

// RolePolicy configures who can work or review at a stage (REQ-OR-27).
type RolePolicy struct {
	StageID       string        `json:"stage_id,omitempty"`
	Role          string        `json:"role"` // worker | reviewer | coordinator
	Mode          string        `json:"mode"` // lead_chooses | fixed
	FixedChoiceID string        `json:"fixed_choice_id,omitempty"`
	Choices       []StageChoice `json:"choices"`
}

// ApplicabilityRule declares when a stage may be skipped or required (REQ-OR-04).
type ApplicabilityRule struct {
	ID             string   `json:"id"`
	Description    string   `json:"description,omitempty"`
	MatchTaskTypes []string `json:"match_task_types,omitempty"`
	SkipWhen       string   `json:"skip_when,omitempty"` // e.g. "non_visual_bug", "no_visual_change", "code_only"
	RequireWhen    string   `json:"require_when,omitempty"`
	AllowSkip      bool     `json:"allow_skip"`
}

// StageGate defines automated checks, agent reviews or human approvals at a stage.
type StageGate struct {
	// CacheKey opts deterministic review commands into reuse. Change it with external dependencies.
	CacheKey          string   `json:"cache_key,omitempty"`
	ID                string   `json:"id"`
	Kind              string   `json:"kind"` // "automated_check" | "agent_review" | "human_approval" | "publication_receipt"
	Name              string   `json:"name"`
	Required          bool     `json:"required"`
	Command           string   `json:"command,omitempty"` // optional shell command for automated checks
	ReviewerRole      string   `json:"reviewer_role,omitempty"`
	RequireFreshAsset bool     `json:"require_fresh_asset,omitempty"`
	Criteria          []string `json:"criteria,omitempty"`
}

// Stage is one ordered column/stage of a Board or Workbench policy.
type Stage struct {
	EvidenceRequests     []EvidenceRequest      `json:"evidence_requests,omitempty"`
	DoneWhen             []DoneWhenItem         `json:"done_when,omitempty"`
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	Kind                 string                 `json:"kind,omitempty"` // todo|in_progress|review|needs_input|done|custom
	Order                int                    `json:"order"`
	ApplicabilityRules   []ApplicabilityRule    `json:"applicability_rules,omitempty"`
	TransitionConditions []string               `json:"transition_conditions,omitempty"`
	Gates                []StageGate            `json:"gates,omitempty"`
	RolePolicies         map[string]*RolePolicy `json:"role_policies,omitempty"`
	Skills               []string               `json:"skills,omitempty"`
	Instructions         string                 `json:"instructions,omitempty"`
	Tools                []string               `json:"tools,omitempty"`
}

// Board is a project-scoped board with versioned stages (REQ-OR-01, REQ-OR-06).
type Board struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests,omitempty"`
	ID               string            `json:"id"`
	ProjectID        string            `json:"project_id"`
	Name             string            `json:"name"`
	IsDefault        bool              `json:"is_default"`
	Revision         int               `json:"revision"`
	Version          int               `json:"version"`
	Stages           []Stage           `json:"stages"`
	Template         string            `json:"template,omitempty"`
	Inactive         bool              `json:"inactive,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	DoneWhen         []DoneWhenItem    `json:"done_when,omitempty"`
}

// BoardVersion is an immutable snapshot of a board at a version number.
type BoardVersion struct {
	EvidenceRequests []EvidenceRequest `json:"evidence_requests,omitempty"`
	BoardID          string            `json:"board_id"`
	ProjectID        string            `json:"project_id"`
	Version          int               `json:"version"`
	Name             string            `json:"name"`
	Stages           []Stage           `json:"stages"`
	Actor            string            `json:"actor,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	DoneWhen         []DoneWhenItem    `json:"done_when,omitempty"`
}

// Progress reports applicable work progress (counting leaves once, excluding skipped).
type Progress struct {
	Completed         int  `json:"completed"`
	Total             int  `json:"total"`
	NoApplicableSteps bool `json:"no_applicable_steps,omitempty"`
}

// PlanEdge connects two nodes in a task graph.
type PlanEdge struct {
	From         string `json:"from"`
	To           string `json:"to"`
	Kind         string `json:"kind,omitempty"` // "order" (default) | "input"
	ArtifactName string `json:"artifact_name,omitempty"`
	Required     bool   `json:"required,omitempty"`
}

// PlanNode is a single accountable execution/review/check unit in a task graph.
type PlanNode struct {
	ID                   string         `json:"id"`
	Title                string         `json:"title"`
	Kind                 string         `json:"kind,omitempty"` // "work" | "check" | "review" | "decision" | "plan" | "answer"
	StageID              string         `json:"stage_id,omitempty"`
	State                NodeState      `json:"state"`
	Assignee             string         `json:"assignee"` // string per shared wire contract
	Role                 string         `json:"role,omitempty"`
	ChoiceID             string         `json:"choice_id,omitempty"`
	ProfileID            string         `json:"profile_id,omitempty"`
	ProviderID           string         `json:"provider_id,omitempty"`
	ModelID              string         `json:"model_id,omitempty"`
	Effort               string         `json:"effort,omitempty"`
	AccountLabel         string         `json:"account_label,omitempty"`
	AccountRef           string         `json:"-"` // never leak local ref in public task snapshots
	DeviceID             string         `json:"device_id,omitempty"`
	AssignmentReason     string         `json:"assignment_reason,omitempty"`
	Pinned               bool           `json:"pinned,omitempty"`
	Reason               string         `json:"reason,omitempty"`
	RuleID               string         `json:"rule_id,omitempty"`
	Actor                string         `json:"actor,omitempty"`
	PlanRevision         int            `json:"plan_revision,omitempty"`
	At                   string         `json:"at,omitempty"`
	DependsOn            []string       `json:"depends_on"`
	Goal                 string         `json:"goal,omitempty"`
	Instructions         string         `json:"instructions,omitempty"`
	ScopePaths           []string       `json:"scope_paths,omitempty"`
	ExpectedOutputs      []string       `json:"expected_outputs,omitempty"`
	AcceptanceCriteria   []string       `json:"acceptance_criteria,omitempty"`
	Checks               []StageGate    `json:"checks,omitempty"`
	WritePaths           []string       `json:"write_paths,omitempty"`
	RetryCount           int            `json:"retry_count,omitempty"`
	RetryLimit           int            `json:"retry_limit,omitempty"`
	InputOwner           string         `json:"input_owner,omitempty"`
	Disconnected         bool           `json:"disconnected,omitempty"`
	WorktreePath         string         `json:"worktree_path,omitempty"`
	WorktreeBranch       string         `json:"worktree_branch,omitempty"`
	TaskOwnedWorktree    bool           `json:"task_owned_worktree,omitempty"`
	AdoptedCallerSession bool           `json:"adopted_caller_session,omitempty"`
	SameAgentReview      bool           `json:"same_agent_review,omitempty"`
	CandidateRef         string         `json:"candidate_ref,omitempty"`
	ResumeRef            string         `json:"resume_ref,omitempty"` // earlier candidate a reopened step continues from
	RetryNote            string         `json:"retry_note,omitempty"` // owner/leader note carried to the next retry attempt
	Outputs              map[string]any `json:"outputs,omitempty"`
	SideEffectRisk       bool           `json:"side_effect_risk,omitempty"` // publish/push needs reconcile before retry
	Group                string         `json:"group,omitempty"`            // a view of related steps; it adds no work and no dependency
	Contracts            []string       `json:"contracts,omitempty"`        // names of the shared contracts this step works from
	InputProblems        int            `json:"input_problems,omitempty"`   // times a consumer rejected an output of this step
	StrategyChanges      int            `json:"strategy_changes,omitempty"` // recoveries that changed the worker or the instructions
	StrategyCause        string         `json:"strategy_cause,omitempty"`   // short cause of the last strategy change
	Recovery             string         `json:"recovery,omitempty"`         // what the current try reuses and why it runs again
	DeviceAuto           bool           `json:"device_auto,omitempty"`      // Lana picked the device and may pick another
	OutputDigest         string         `json:"output_digest,omitempty"`    // content of the whole result; empty is unknown
	RetryAt              *time.Time     `json:"retry_at,omitempty"`         // a lost connection is tried again then
	AccountAuto          bool           `json:"account_auto,omitempty"`     // Lana picked the account and may pick another
	QueuedAt             *time.Time     `json:"queued_at,omitempty"`        // since when it waits for a free slot
	Recheck              bool           `json:"recheck,omitempty"`          // an input may have changed: compare before running again
	ExternalAllowed      string         `json:"external_allowed,omitempty"` // permit of the external action that the owner allowed
}

// Plan is the versioned DAG for a task.
type Plan struct {
	DoneWhen []DoneWhenItem `json:"done_when,omitempty"`

	Revision int        `json:"revision"`
	Goal     string     `json:"goal,omitempty"`
	Nodes    []PlanNode `json:"nodes"`
	Edges    []PlanEdge `json:"edges"`
}

// UsageMetrics records token/cost/duration usage (unknown if unavailable).
type UsageMetrics struct {
	InputTokens  int64    `json:"input_tokens,omitempty"`
	OutputTokens int64    `json:"output_tokens,omitempty"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	DurationMS   int64    `json:"duration_ms,omitempty"`
	Unknown      bool     `json:"unknown,omitempty"`
}

// Attempt records one execution attempt of a node.
type Attempt struct {
	Metrics              *AttemptMetrics   `json:"metrics,omitempty"`
	ReviewInputs         map[string]string `json:"review_inputs,omitempty"`
	EvidenceErrors       []string          `json:"evidence_errors,omitempty"`
	ReviewStale          bool              `json:"review_stale,omitempty"`
	ID                   string            `json:"id"`
	TaskID               string            `json:"task_id"`
	PlanRevision         int               `json:"plan_revision"`
	NodeID               string            `json:"node_id"`
	Sequence             int               `json:"sequence"`
	State                string            `json:"state"` // queued|running|completed|failed|canceling|canceled|superseded|uncertain
	DeviceID             string            `json:"device_id,omitempty"`
	Executor             string            `json:"executor"`
	ProfileID            string            `json:"profile_id,omitempty"`
	ChoiceID             string            `json:"choice_id,omitempty"`
	ProviderID           string            `json:"provider_id,omitempty"`
	ModelID              string            `json:"model_id,omitempty"`
	Effort               string            `json:"effort,omitempty"`
	AccountLabel         string            `json:"account_label,omitempty"`
	AccountRef           string            `json:"-"` // never serialize sensitive account binding
	AssignmentReason     string            `json:"assignment_reason,omitempty"`
	ExternalSessionID    string            `json:"external_session_id,omitempty"`
	ReusedSourceSession  bool              `json:"reused_source_session,omitempty"`
	AdoptedBaseline      map[string]string `json:"adopted_baseline,omitempty"`
	HasAdoptedBaseline   bool              `json:"has_adopted_baseline,omitempty"`
	InputOwner           string            `json:"input_owner"`
	Workspace            string            `json:"workspace,omitempty"`
	WorktreePath         string            `json:"worktree_path,omitempty"`
	WorktreeBranch       string            `json:"worktree_branch,omitempty"`
	TaskOwnedWorktree    bool              `json:"task_owned_worktree,omitempty"`
	BaseRef              string            `json:"base_ref,omitempty"`
	StartRef             string            `json:"start_ref,omitempty"` // the base with the work of the earlier steps
	CandidateRef         string            `json:"candidate_ref,omitempty"`
	ChangedFiles         []string          `json:"changed_files,omitempty"`
	DispatchKey          string            `json:"dispatch_key"`
	LeaseGeneration      int64             `json:"lease_generation"`
	Usage                UsageMetrics      `json:"usage"`
	ReconciliationStatus string            `json:"reconciliation_status,omitempty"` // clean|pending|uncertain|reconciled
	Summary              string            `json:"summary,omitempty"`
	Error                string            `json:"error,omitempty"`
	Disconnected         bool              `json:"disconnected,omitempty"`
	StartedAt            time.Time         `json:"started_at"`
	EndedAt              *time.Time        `json:"ended_at,omitempty"`
	Inputs               []ConsumedInput   `json:"inputs,omitempty"`          // the exact versions this attempt worked from
	InputKey             string            `json:"input_key,omitempty"`       // digest of the instructions, criteria and inputs
	Result               *StepResult       `json:"result,omitempty"`          // the structured answer; nil from an older adapter
	ErrorCode            string            `json:"error_code,omitempty"`      // stable reason of a failure, one of the Code constants
	Recovery             string            `json:"recovery,omitempty"`        // what this attempt reused of the one before it
	Progress             *StepProgress     `json:"progress,omitempty"`        // only what the worker measured
	Checkpoint           string            `json:"checkpoint,omitempty"`      // commit with the files of a try that did not finish
	StepKey              string            `json:"step_key,omitempty"`        // digest of the assignment alone
	Auto                 []string          `json:"auto,omitempty"`            // what Lana chose by itself: model, effort, account, device
	Paid                 bool              `json:"paid,omitempty"`            // its calls cost money, apart from a plan
	QuotaBack            *time.Time        `json:"quota_back,omitempty"`      // it stopped without quota; when the quota is back
	ConversationID       string            `json:"conversation_id,omitempty"` // conversation of the tool, which a later try can continue
	ReleasedAt           *time.Time        `json:"released_at,omitempty"`     // when its temporary files were cleaned up
	NotActed             bool              `json:"not_acted,omitempty"`       // the worker of an external step asked or refused before it acted
}

// ConsumedInput is one version of an output or contract that an attempt used.
type ConsumedInput struct {
	Name         string `json:"name,omitempty"`
	ProducerNode string `json:"producer_node,omitempty"`
	ArtifactID   string `json:"artifact_id,omitempty"`
	Version      int    `json:"version,omitempty"`
	Digest       string `json:"digest,omitempty"` // empty means unknown, never unchanged
}

// StepProgress is measured progress, such as 12 of 40 rendered scenes.
type StepProgress struct {
	Done  int       `json:"done"`
	Total int       `json:"total"`
	Unit  string    `json:"unit,omitempty"`
	At    time.Time `json:"at"`
}

// Outcomes of a structured step result.
const (
	OutcomeDone         = "done"
	OutcomeFailed       = "failed"
	OutcomeInvalidInput = "invalid_input"
)

// Stable error codes of an attempt.
const (
	CodeOutputMissing      = "output_missing"
	CodeInvalidInput       = "invalid_input"
	CodeOutOfScope         = "out_of_scope"
	CodeVerificationFailed = "verification_failed"
	CodeQuotaExhausted     = "quota_exhausted"
	CodeConnectionLost     = "connection_lost"
	CodeTimeout            = "timeout"
	CodeRunTimeLimit       = "run_time_limit"
	CodeInterrupted        = "interrupted"
	CodeUncertain          = "uncertain"
	CodeNoProgress         = "no_progress"
	CodeWorkerFailed       = "worker_failed"
)

// StepResult is what a worker reports in its lana-result block, after Lana
// checked the claimed outputs.
type StepResult struct {
	Outcome      string        `json:"outcome"`
	Summary      string        `json:"summary,omitempty"`
	Outputs      []StepOutput  `json:"outputs,omitempty"`
	Checks       []StepCheck   `json:"checks,omitempty"` // the worker's own claim, never a passed gate
	Progress     *StepProgress `json:"progress,omitempty"`
	ErrorCode    string        `json:"error_code,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	InputProblem *InputProblem `json:"input_problem,omitempty"`
	Learned      []Learning    `json:"learned,omitempty"`
	Acted        *bool         `json:"acted,omitempty"` // an external step: whether it acted before it stopped
}

// StepOutput is one claimed output.
type StepOutput struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"` // relative to the work folder
	URL  string `json:"url,omitempty"`
	Kind string `json:"kind,omitempty"`
	Note string `json:"note,omitempty"`

	Digest string `json:"digest,omitempty"` // set by Lana
}

// StepCheck is a check that the worker says it ran.
type StepCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // passed|failed|not_run
	Detail string `json:"detail,omitempty"`
}

// InputProblem names an input that a consumer cannot work with.
type InputProblem struct {
	Name     string `json:"name"`
	Version  int    `json:"version,omitempty"`
	Reason   string `json:"reason"`
	Evidence string `json:"evidence,omitempty"`
}

// Learning is a fact or decision that later tasks of the project can use.
type Learning struct {
	Topic     string `json:"topic"` // short and stable, so that an update replaces the old version
	Statement string `json:"statement"`
	Kind      string `json:"kind,omitempty"`   // decision|state
	Source    string `json:"source,omitempty"` // file or command that shows it
}

// Artifact tracks a versioned output produced by a node or supplied externally.
type Artifact struct {
	ID            string         `json:"id"`
	TaskID        string         `json:"task_id"`
	ScopeKey      string         `json:"scope_key,omitempty"`
	Name          string         `json:"name"`
	Kind          string         `json:"kind,omitempty"` // code|design|video|script|report|receipt
	ProducerNode  string         `json:"producer_node,omitempty"`
	AttemptID     string         `json:"attempt_id,omitempty"`
	Version       int            `json:"version"`
	CandidateRef  string         `json:"candidate_ref,omitempty"`
	Path          string         `json:"path,omitempty"`
	Summary       string         `json:"summary,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	Valid         bool           `json:"valid"`
	SupersededBy  string         `json:"superseded_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	InvalidatedAt *time.Time     `json:"invalidated_at,omitempty"`
	Digest        string         `json:"digest,omitempty"`     // sha256:, tree: or a provider revision; empty is unknown
	Validation    string         `json:"validation,omitempty"` // verified|reported
}

// Validation states of an artifact.
const (
	ArtifactVerified = "verified" // Lana saw the file or commit
	ArtifactReported = "reported" // only the worker says so
	KindContract     = "contract" // an artifact that the lead or a step wrote as a shared agreement
)

// CheckRecord records an automated check or independent review bound to a candidate version.
type CheckRecord struct {
	ID            string         `json:"id"`
	TaskID        string         `json:"task_id"`
	NodeID        string         `json:"node_id"`
	AttemptID     string         `json:"attempt_id,omitempty"`
	GateID        string         `json:"gate_id,omitempty"`
	Kind          string         `json:"kind"` // automated_check|agent_review|human_approval|publication_receipt
	Name          string         `json:"name"`
	Reviewer      string         `json:"reviewer"`
	Status        string         `json:"status"` // pending|passed|failed|invalidated
	CandidateRef  string         `json:"candidate_ref"`
	ArtifactID    string         `json:"artifact_id,omitempty"`
	Expected      string         `json:"expected,omitempty"`
	Observed      string         `json:"observed,omitempty"`
	Diagnostic    string         `json:"diagnostic,omitempty"`
	Prior         string         `json:"prior,omitempty"` // status before a recheck
	EvidenceRef   string         `json:"evidence_ref,omitempty"`
	Details       map[string]any `json:"details,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	InvalidatedAt *time.Time     `json:"invalidated_at,omitempty"`
}

// Decision represents a pending or resolved owner/gate decision (REQ-OR-26).
type Decision struct {
	OpenItemIDs []string       `json:"open_item_ids,omitempty"`
	DoneWhen    []DoneWhenItem `json:"done_when,omitempty"`

	ID               string     `json:"id"`
	TaskID           string     `json:"task_id"`
	NodeID           string     `json:"node_id,omitempty"`
	AttemptID        string     `json:"attempt_id,omitempty"`
	Kind             string     `json:"kind"` // plan_approval|gate_approval|publish_approval|push_approval|dependency_lost|budget_exhausted|reconcile_uncertain|tool_unavailable|escalation|scope_expansion|no_applicable_steps|worker_question
	Action           string     `json:"action"`
	Reason           string     `json:"reason"`
	AffectedOutput   string     `json:"affected_output,omitempty"`
	CandidateRef     string     `json:"candidate_ref,omitempty"`
	ArtifactID       string     `json:"artifact_id,omitempty"`
	ArtifactVersion  int        `json:"artifact_version,omitempty"`
	UncommittedFiles int        `json:"uncommitted_files,omitempty"`
	GateID           string     `json:"gate_id,omitempty"`  // the gate that this decision settles
	StageID          string     `json:"stage_id,omitempty"` // the stage of that gate
	Choices          []string   `json:"choices"`
	Status           string     `json:"status"` // pending|with_lead|resolved|invalidated
	Resolution       string     `json:"resolution,omitempty"`
	Prior            string     `json:"prior,omitempty"` // status before a recheck
	Actor            string     `json:"actor,omitempty"`
	Comment          string     `json:"comment,omitempty"`
	Topic            string     `json:"topic,omitempty"` // of a worker question, for the note about its answer
	CreatedAt        time.Time  `json:"created_at"`
	ResumeAt         *time.Time `json:"resume_at,omitempty"` // Lana continues by itself at this time
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`

	Missing     []MissingAssignment `json:"missing,omitempty"`     // for stage_assignment
	Assignments []StageAssignment   `json:"assignments,omitempty"` // the answer to it

	Allows map[string]string `json:"allows,omitempty"` // external step to the exact action that this question shows

	Plan *Plan              `json:"plan,omitempty"` // for plan_change: the proposed plan
	Edit *TaskActionRequest `json:"edit,omitempty"` // for plan_change: the request that leads to it
}

// MissingAssignment is one stage of the plan that no agent may work in yet.
type MissingAssignment struct {
	StageID   string   `json:"stage_id"`
	StageName string   `json:"stage_name"`
	Role      string   `json:"role"`
	NodeIDs   []string `json:"node_ids"`
}

// Priorities of a task. Empty means normal.
const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
)

// Execution strategies of a task. Empty means auto.
const (
	StrategyAuto   = "auto"
	StrategySingle = "single"
	StrategySwarm  = "swarm"
)

// States of TaskPause.
const (
	PausePausing = "pausing" // some attempts did not confirm the stop yet
	PausePaused  = "paused"
)

// TaskPause holds a task until the owner resumes it.
type TaskPause struct {
	State  string    `json:"state"`
	By     string    `json:"by"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

// PlanChange is one entry of the revision history. Before holds the earlier
// definition of the changed and removed steps, which is enough to go back.
type PlanChange struct {
	Revision int        `json:"revision"`
	Actor    string     `json:"actor"`
	Reason   string     `json:"reason,omitempty"`
	Summary  string     `json:"summary"`
	Added    []string   `json:"added,omitempty"`
	Changed  []string   `json:"changed,omitempty"`
	Removed  []string   `json:"removed,omitempty"`
	Before   []PlanNode `json:"before,omitempty"`
	Edges    []PlanEdge `json:"edges,omitempty"` // input edges of those steps
	Restored int        `json:"restored,omitempty"`
	At       time.Time  `json:"at"`
}

// Task is the central durable task aggregate matching the shared wire contract.
type Task struct {
	// Existing marks a create that gave the open task of the chat instead of a new one.
	Existing bool `json:"-"`

	EvidenceRequests []EvidenceRequest `json:"evidence_requests"`
	Evidence         []Evidence        `json:"evidence"`
	ID               string            `json:"id"`
	Key              string            `json:"key,omitempty"`
	Title            string            `json:"title"`
	Brief            string            `json:"brief"`
	TaskType         string            `json:"task_type,omitempty"`
	State            TaskState         `json:"state"`
	StageID          string            `json:"stage_id"`
	ReturnStageID    string            `json:"return_stage_id,omitempty"`
	Revision         int               `json:"revision"`
	BoardID          string            `json:"board_id,omitempty"`
	BoardVersion     int               `json:"board_version,omitempty"`
	PolicyVersion    int               `json:"policy_version,omitempty"`
	ProjectID        string            `json:"project_id,omitempty"`
	SpaceID          string            `json:"space_id,omitempty"`
	Scope            Scope             `json:"scope"`
	SourceSessionID  string            `json:"source_session_id,omitempty"`
	ParentTaskID     string            `json:"parent_task_id,omitempty"`
	DependsOnTasks   []string          `json:"depends_on_tasks,omitempty"`
	Coordinator      string            `json:"coordinator"`
	// The model the owner picked for the coordinator of this task; empty keeps
	// the agent's own model.
	CoordinatorProviderID string         `json:"coordinator_provider_id,omitempty"`
	CoordinatorModelID    string         `json:"coordinator_model_id,omitempty"`
	CoordinatorEffort     string         `json:"coordinator_effort,omitempty"`
	Reviewer              string         `json:"reviewer,omitempty"`
	Autonomy              AutonomyMode   `json:"autonomy"`
	Questions             string         `json:"questions,omitempty"` // auto|lead|owner, before the setting of the project or space
	PlanRevision          int            `json:"plan_revision"`
	Plan                  Plan           `json:"plan"`
	Attempts              []Attempt      `json:"attempts"`
	Artifacts             []Artifact     `json:"artifacts"`
	Checks                []CheckRecord  `json:"checks"`
	Decisions             []Decision     `json:"decisions"`
	AllowedActions        []string       `json:"allowed_actions"`
	Progress              Progress       `json:"progress"`
	Cursor                int64          `json:"cursor"`
	AuthorityDevice       string         `json:"authority_device"`
	Workspace             string         `json:"workspace,omitempty"`
	IntegratedRef         string         `json:"integrated_ref,omitempty"` // commit that added the result to the project folder
	ResultPlace           string         `json:"result_place,omitempty"`   // project|branch: where the result of a Done task is
	ResultRepos           []ResultRepo   `json:"result_repos,omitempty"`   // the parts of a result in a folder with many repositories
	UndoneRef             string         `json:"undone_ref,omitempty"`     // commit that reverted the result
	ResultRemote          bool           `json:"result_remote,omitempty"`  // the result can be pushed
	Pushed                []PushedResult `json:"pushed,omitempty"`         // branches that Lana pushed for this task
	ResultRepairs         int            `json:"result_repairs,omitempty"` // times an agent combined the result with newer project files
	CandidateWorktree     string         `json:"candidate_worktree,omitempty"`
	CandidateBranch       string         `json:"candidate_branch,omitempty"`
	CandidateRef          string         `json:"candidate_ref,omitempty"`
	ChangedFiles          []string       `json:"changed_files,omitempty"`
	ChangedAdded          int            `json:"changed_added,omitempty"`
	ChangedDeleted        int            `json:"changed_deleted,omitempty"`
	Reason                string         `json:"reason,omitempty"`
	Outcome               string         `json:"outcome,omitempty"`
	CauseChain            []string       `json:"cause_chain,omitempty"`
	WorkflowRunID         string         `json:"workflow_run_id,omitempty"`
	CreatedBy             string         `json:"created_by,omitempty"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
	Findings              []Finding      `json:"findings,omitempty"`
	ReviewRound           int            `json:"review_round"`
	ReviewLimit           int            `json:"review_limit,omitempty"`
	PreviousCandidate     string         `json:"previous_candidate,omitempty"`
	RepairCount           int            `json:"repair_count,omitempty"`
	RepairPending         bool           `json:"repair_pending,omitempty"`
	ReopenReason          string         `json:"reopen_reason,omitempty"`
	DoneWhen              []DoneWhenItem `json:"done_when,omitempty"`

	Pause         *TaskPause   `json:"pause,omitempty"`
	Priority      string       `json:"priority,omitempty"`      // high|normal|low
	Strategy      string       `json:"strategy,omitempty"`      // auto|single|swarm
	Workers       int          `json:"workers,omitempty"`       // most workers at once; 0 leaves it to the limits
	WorkersExact  bool         `json:"workers_exact,omitempty"` // the owner wants exactly that many
	FollowUpOf    string       `json:"follow_up_of,omitempty"`  // the Done task that this one continues
	Inherited     string       `json:"inherited,omitempty"`     // what the worker needs to know of that task
	PlanHistory   []PlanChange `json:"plan_history,omitempty"`
	DoneAt        *time.Time   `json:"done_at,omitempty"`
	KeepWorkspace bool         `json:"keep_workspace,omitempty"` // no automatic cleanup
	CleanedAt     *time.Time   `json:"cleaned_at,omitempty"`
	Knowledge     []string     `json:"knowledge,omitempty"` // notes of the project that this task wrote
	Usage         *TaskUsage   `json:"usage,omitempty"`
}

// project reports whether the Project Task Graph rules apply to the task.
func (t *Task) project() bool { return t.Scope.Kind == ScopeProject }

// NormalizeSlices guarantees non-nil JSON arrays on Task for the wire contract.
func (t *Task) NormalizeSlices() {
	if t.Evidence == nil {
		t.Evidence = []Evidence{}
	}
	if t.EvidenceRequests == nil {
		t.EvidenceRequests = []EvidenceRequest{}
	}
	if t.Plan.Nodes == nil {
		t.Plan.Nodes = []PlanNode{}
	}
	for i := range t.Plan.Nodes {
		if t.Plan.Nodes[i].DependsOn == nil {
			t.Plan.Nodes[i].DependsOn = []string{}
		}
	}
	if t.Plan.Edges == nil {
		t.Plan.Edges = []PlanEdge{}
	}
	if t.Attempts == nil {
		t.Attempts = []Attempt{}
	}
	if t.Artifacts == nil {
		t.Artifacts = []Artifact{}
	}
	if t.Checks == nil {
		t.Checks = []CheckRecord{}
	}
	if t.Decisions == nil {
		t.Decisions = []Decision{}
	}
	if t.AllowedActions == nil {
		t.AllowedActions = []string{}
	}
	switch t.Scope.Kind {
	case ScopeWorkbench:
		t.BoardID = ""
		t.BoardVersion = 0
		t.ProjectID = ""
		t.SpaceID = t.Scope.SpaceID
	case ScopeProject:
		t.ProjectID = t.Scope.ProjectID
		t.SpaceID = ""
	}
}

// Event is one durable per-scope ordered event (api-contract.md).
type Event struct {
	Cursor    int64          `json:"cursor"`
	ID        string         `json:"id"`
	ScopeKey  string         `json:"scope_key"`
	TaskID    string         `json:"task_id,omitempty"`
	BoardID   string         `json:"board_id,omitempty"`
	Type      string         `json:"type"`
	Actor     string         `json:"actor,omitempty"`
	Revision  int            `json:"revision,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// CommandRecord stores an idempotent mutation receipt keyed by (scope, command_id).
type CommandRecord struct {
	ScopeKey    string          `json:"scope_key"`
	CommandID   string          `json:"command_id"`
	Actor       string          `json:"actor"`
	PayloadHash string          `json:"payload_hash"`
	StatusCode  int             `json:"status_code"`
	Response    json.RawMessage `json:"response"`
	CreatedAt   time.Time       `json:"created_at"`
}

// Preview binds a read-only impact preview to actor, scope, payload hash and
// affected revisions so apply rejects drift (api-contract.md).
type Preview struct {
	ID            string         `json:"preview_id"`
	ScopeKey      string         `json:"scope_key"`
	Kind          string         `json:"kind"` // "board_edit" | "task_action"
	TargetID      string         `json:"target_id"`
	Actor         string         `json:"actor"`
	PayloadHash   string         `json:"payload_hash"`
	Revisions     map[string]int `json:"revisions"`
	AffectedTasks []string       `json:"affected_tasks"`
	RemovedStages []string       `json:"removed_stages,omitempty"`
	NewPerms      []string       `json:"new_permissions,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
	Summary       string         `json:"summary"`
	Details       map[string]any `json:"details,omitempty"`
	Impact        *PlanImpact    `json:"impact,omitempty"`
	ExpiresAt     time.Time      `json:"expires_at"`
	CreatedAt     time.Time      `json:"created_at"`
}

// Profile defines a reusable agent or tool configuration (REQ-OR-09).
type Profile struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Kind             string          `json:"kind"` // "native_agent" | "tool"
	Executor         string          `json:"executor"`
	AgentName        string          `json:"agent_name,omitempty"`
	ProviderID       string          `json:"provider_id,omitempty"`
	ModelID          string          `json:"model_id,omitempty"`
	Account          *AccountBinding `json:"account,omitempty"`
	AllowedDevices   []string        `json:"allowed_devices,omitempty"`
	Instructions     string          `json:"instructions,omitempty"`
	Skills           []string        `json:"skills,omitempty"`
	ScopePaths       []string        `json:"scope_paths,omitempty"`
	Permissions      []string        `json:"permissions,omitempty"`
	AcceptanceChecks []string        `json:"acceptance_checks,omitempty"`
	RetryLimit       int             `json:"retry_limit,omitempty"`
	Provenance       string          `json:"provenance,omitempty"` // "default" | "ui" | "chat" | "markdown"
}

// ResourceLimits configures concurrency and budget guardrails (REQ-OR-17).
type ResourceLimits struct {
	ProgressWindow      int      `json:"progress_window,omitempty"`
	MaxScopeConcurrent  int      `json:"max_scope_concurrent"`
	MaxDeviceConcurrent int      `json:"max_device_concurrent"`
	CPUHighWatermark    float64  `json:"cpu_high_watermark"`
	CPULowWatermark     float64  `json:"cpu_low_watermark"`
	MinAvailRAMMB       int64    `json:"min_avail_ram_mb"`
	ResumeAvailRAMMB    int64    `json:"resume_avail_ram_mb"`
	DefaultRetryLimit   int      `json:"default_retry_limit"`
	MaxHandoffs         int      `json:"max_handoffs"`
	MaxRuntimeSeconds   int      `json:"max_runtime_seconds"`
	MaxTokens           int64    `json:"max_tokens,omitempty"`
	MaxCostUSD          *float64 `json:"max_cost_usd,omitempty"`
	HardBudget          bool     `json:"hard_budget,omitempty"`

	clearTokens  bool // a request names max_tokens and leaves it empty
	clearRuntime bool // a request names max_runtime_seconds and leaves it empty
}

// GitPolicy configures optional Git outcomes (REQ-OR-15).
type GitPolicy struct {
	IsolateWorktrees  bool   `json:"isolate_worktrees"`
	AutoCommit        bool   `json:"auto_commit"`
	AutoPush          bool   `json:"auto_push"`
	CreatePR          bool   `json:"create_pr"`
	DirectIntegrate   bool   `json:"direct_integrate"`  // always add a finished result, also with a remote
	Deliver           string `json:"deliver,omitempty"` // ""|ask|keep: what happens to a finished result
	TargetBranch      string `json:"target_branch,omitempty"`
	CleanupWorktrees  bool   `json:"cleanup_worktrees"`
	RequireAuthority  bool   `json:"require_authority"`
	AllowNoGitProject bool   `json:"allow_no_git_project"`
}

// DeviceWorkspaceMapping explicitly maps a scope to a workspace path on a linked device (REQ-OR-18).
type DeviceWorkspaceMapping struct {
	DeviceID         string   `json:"device_id"`
	WorkspacePath    string   `json:"workspace_path"`
	AllowedExecutors []string `json:"allowed_executors,omitempty"`
	AllowTransfer    bool     `json:"allow_transfer"`
}

// ScopeSettings is the persisted policy document for one project or Workbench space.
type ScopeSettings struct {
	EvidenceRequests  []EvidenceRequest        `json:"evidence_requests,omitempty"`
	DoneWhen          []DoneWhenItem           `json:"done_when,omitempty"`
	ScopeKey          string                   `json:"scope_key"`
	Revision          int                      `json:"revision"`
	PolicyVersion     int                      `json:"policy_version"`
	Autonomy          AutonomyMode             `json:"autonomy"`
	Questions         string                   `json:"questions,omitempty"` // auto|lead|owner: who answers the workers
	Coordinator       string                   `json:"coordinator"`
	Reviewer          string                   `json:"reviewer"`
	DefaultStages     []Stage                  `json:"stages,omitempty"`
	Profiles          []Profile                `json:"profiles"`
	Limits            ResourceLimits           `json:"limits"`
	Git               GitPolicy                `json:"git"`
	DeviceMappings    []DeviceWorkspaceMapping `json:"device_mappings,omitempty"`
	KnowledgeLearning bool                     `json:"knowledge_learning"`
	Sources           map[string]string        `json:"effective_sources,omitempty"`
	UpdatedAt         time.Time                `json:"updated_at"`
}

// Trigger defines a manual, one-shot, recurring or event-based task trigger (REQ-OR-19).
type Trigger struct {
	ID            string          `json:"id"`
	ScopeKey      string          `json:"scope_key"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"` // "manual" | "one_shot" | "recurring" | "event" | "workflow"
	Enabled       bool            `json:"enabled"`
	Cron          string          `json:"cron,omitempty"`
	RunAt         *time.Time      `json:"run_at,omitempty"`
	EventSource   string          `json:"event_source,omitempty"`
	BoardID       string          `json:"board_id,omitempty"`
	TitleTemplate string          `json:"title_template"`
	BriefTemplate string          `json:"brief_template"`
	Autonomy      AutonomyMode    `json:"autonomy,omitempty"`
	WorkflowID    string          `json:"workflow_id,omitempty"`
	LastFiredAt   *time.Time      `json:"last_fired_at,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// SourceAssociation links a Workbench/chat session and optional owner turn to a managed task.
type SourceAssociation struct {
	ScopeKey        string    `json:"scope_key"`
	SourceSessionID string    `json:"source_session_id"`
	OwnerTurnID     string    `json:"owner_turn_id,omitempty"`
	TaskID          string    `json:"task_id"`
	Workspace       string    `json:"workspace,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// ChoiceAccountInfo exposes safe account metadata without credentials.
type ChoiceAccountInfo struct {
	Ref       string `json:"ref"`
	Label     string `json:"label"`
	DeviceID  string `json:"device_id,omitempty"`
	Available bool   `json:"available"`
	InPool    bool   `json:"in_pool"`
	Priority  int    `json:"priority,omitempty"`
	Reason    string `json:"reason,omitempty"`

	Paid    bool       `json:"paid,omitempty"`     // each call costs money; Auto never switches to it
	ResetAt *time.Time `json:"reset_at,omitempty"` // when its quota is back
	Active  int        `json:"active,omitempty"`   // steps that use it now, in all tasks
	Tokens  int64      `json:"tokens,omitempty"`   // known use by the open tasks
}

// ChoiceModelInfo describes a compatible model for a choice.
type ChoiceModelInfo struct {
	ID         string `json:"id"`
	ProviderID string `json:"provider_id,omitempty"`
	Address    string `json:"address,omitempty"`
	Name       string `json:"name"`
	Available  bool   `json:"available"`

	// Efforts are the reasoning effort levels of the model, if it has any.
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"default_effort,omitempty"`

	Paid bool `json:"paid,omitempty"` // each call costs money
}

// ChoiceCatalogItem is returned by GET /orchestration/choices.
type ChoiceCatalogItem struct {
	ID              string              `json:"id"`
	ProfileID       string              `json:"profile_id"`
	Kind            string              `json:"kind"` // "native_agent" | "tool"
	Name            string              `json:"name"`
	Executor        string              `json:"executor"`
	Available       bool                `json:"available"`
	Reason          string              `json:"reason,omitempty"`
	Roles           []string            `json:"roles"`
	Capabilities    AdapterCapabilities `json:"capabilities"`
	DefaultProvider string              `json:"default_provider,omitempty"`
	DefaultModel    string              `json:"default_model,omitempty"`
	Models          []ChoiceModelInfo   `json:"models"`
	AccountModes    []string            `json:"account_modes"`
	Accounts        []ChoiceAccountInfo `json:"accounts"`
	Devices         []string            `json:"devices"`
	// CannotWork tells why this one may only review and lead on this laptop.
	CannotWork string `json:"cannot_work,omitempty"`

	Skills  []string   `json:"skills,omitempty"` // empty means no known limit
	Tools   []string   `json:"tools,omitempty"`  // empty means no known limit
	Paid    bool       `json:"paid,omitempty"`   // each call costs money
	ResetAt *time.Time `json:"reset_at,omitempty"`

	unfit string // why it cannot do the step that is being assigned
}

// AssignmentPreviewResult is returned by POST /orchestration/assignment-preview.
type AssignmentPreviewResult struct {
	RecommendedChoiceID string                  `json:"recommended_choice_id"`
	ProfileID           string                  `json:"profile_id"`
	Executor            string                  `json:"executor"`
	ProviderID          string                  `json:"provider_id,omitempty"`
	ModelID             string                  `json:"model_id,omitempty"`
	AccountMode         string                  `json:"account_mode,omitempty"`
	AccountLabel        string                  `json:"account_label,omitempty"`
	DeviceID            string                  `json:"device_id,omitempty"`
	Available           bool                    `json:"available"`
	Reason              string                  `json:"reason"`
	PolicyRevision      int                     `json:"policy_revision"`
	Alternatives        []AssignmentAlternative `json:"alternatives"`
}

// AssignmentAlternative describes another eligible choice in a preview.
type AssignmentAlternative struct {
	ChoiceID     string `json:"choice_id"`
	ProfileID    string `json:"profile_id"`
	Executor     string `json:"executor"`
	ModelID      string `json:"model_id,omitempty"`
	AccountLabel string `json:"account_label,omitempty"`
	Available    bool   `json:"available"`
	Reason       string `json:"reason,omitempty"`
}

// ActivationStep defines one optional caller-supplied step for lana_task_start
// (Round 2 Item F).
type ActivationStep struct {
	ID              string      `json:"id,omitempty"`
	Title           string      `json:"title"`
	Goal            string      `json:"goal,omitempty"`
	Kind            string      `json:"kind,omitempty"`  // "work" (default) | "review"
	Stage           string      `json:"stage,omitempty"` // id or name of the work stage of the board
	Agent           string      `json:"agent,omitempty"`
	Profile         string      `json:"profile,omitempty"`
	Laptop          string      `json:"laptop,omitempty"` // id or name of a linked laptop
	Model           string      `json:"model,omitempty"`
	Effort          string      `json:"effort,omitempty"`
	Account         string      `json:"account,omitempty"`
	Approval        string      `json:"approval,omitempty"` // what the owner approves before the next steps start
	Proof           []string    `json:"proof,omitempty"`    // ids of the proof requests that this step records
	DependsOn       []string    `json:"depends_on,omitempty"`
	ScopePaths      []string    `json:"scope_paths,omitempty"`
	ExpectedOutputs []string    `json:"expected_outputs,omitempty"`
	Checks          []StageGate `json:"checks,omitempty"`
	Group           string      `json:"group,omitempty"`     // phase, domain or deliverable; only a view
	Inputs          []StepInput `json:"inputs,omitempty"`    // named outputs that this step really needs
	Contracts       []string    `json:"contracts,omitempty"` // shared contracts that this step works from
	External        bool        `json:"external,omitempty"`  // acts outside the project, such as publishing; never repeated by itself
}

// StepInput names one output of an earlier step.
type StepInput struct {
	Step string `json:"step"`
	Name string `json:"name"`
}

// PlanEdit is one change of a plan. A list of them is one proposal.
type PlanEdit struct {
	Op        string          `json:"op"`                   // add_before|add_after|add_parallel|edit|reassign|set_dependencies|remove|skip|contract
	NodeID    string          `json:"node_id,omitempty"`    // the step that the change is about
	Step      *ActivationStep `json:"step,omitempty"`       // for add_* and edit
	DependsOn []string        `json:"depends_on,omitempty"` // for set_dependencies
	ChoiceID  string          `json:"choice_id,omitempty"`  // for reassign
	Contract  *PlanContract   `json:"contract,omitempty"`   // for contract
}

// PlanContract is a short agreement that several steps work from, such as an
// API or a storyboard.
type PlanContract struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// StepRef names a step in a preview.
type StepRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note,omitempty"`
}

// PlanImpact tells what a proposed plan change does. Nothing in it has happened yet.
type PlanImpact struct {
	Added        []StepRef `json:"added,omitempty"`
	Changed      []StepRef `json:"changed,omitempty"`
	Removed      []StepRef `json:"removed,omitempty"`
	Dependencies []StepRef `json:"dependencies,omitempty"` // steps that wait for other steps than before
	Stopped      []StepRef `json:"stopped,omitempty"`      // running work that stops
	Rechecked    []StepRef `json:"rechecked,omitempty"`    // finished steps whose inputs are compared again
	Checks       []StepRef `json:"checks,omitempty"`       // approvals and checks that no longer hold
	Kept         []StepRef `json:"kept,omitempty"`         // finished or running work that stays as it is
	NeedsOwner   []string  `json:"needs_owner,omitempty"`  // why only the owner can apply this
}

// StageAssignment is the owner's answer to one missing assignment.
type StageAssignment struct {
	StageID  string `json:"stage_id"`
	Role     string `json:"role"`
	ChoiceID string `json:"choice_id"`
	Persist  bool   `json:"persist,omitempty"` // also for later tasks; else for this task only
	Paid     bool   `json:"paid,omitempty"`    // the owner knows that this agent costs money for each call
}

// ActivationChoiceSummary is a compact safe choice summary included in
// ActivationReceipt so callers know which agents/tools are authorized.
type ActivationChoiceSummary struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Executor  string   `json:"executor"`
	Roles     []string `json:"roles"`
	Available bool     `json:"available"`
}

// StepReportRequest is submitted by an adopted Workbench session via the
// authenticated lana_task_report_step tool to report its own step result for
// runtime verification and independent review (Round 2 Item F).
type StepReportRequest struct {
	Evidence     []EvidenceInput `json:"evidence,omitempty"`
	AttemptID    string          `json:"attempt_id,omitempty"`
	NodeID       string          `json:"node_id,omitempty"`
	Summary      string          `json:"summary"`
	CandidateRef string          `json:"candidate_ref,omitempty"`
	ChangedFiles []string        `json:"changed_files,omitempty"`
	Outputs      map[string]any  `json:"outputs,omitempty"`
}

// ActivationReceipt is returned to Claude Code's lana_task_start tool (api-contract.md).
type ActivationReceipt struct {
	TaskID              string                    `json:"task_id"`
	TaskKey             string                    `json:"task_key,omitempty"`
	Scope               Scope                     `json:"scope"`
	ProjectID           any                       `json:"project_id"`
	BoardID             any                       `json:"board_id"`
	State               string                    `json:"state"`
	PlanRevision        int                       `json:"plan_revision"`
	SourceSessionReused bool                      `json:"source_session_reused"`
	NextAction          any                       `json:"next_action"`
	DecisionID          string                    `json:"decision_id,omitempty"`
	ClarificationNeeded string                    `json:"clarification_needed,omitempty"`
	AvailableChoices    []ActivationChoiceSummary `json:"available_choices,omitempty"`
	Task                *Task                     `json:"task,omitempty"`
}

// DefaultBoardStages returns the exact 5 default stages in REQ-OR-01 order:
// Todo -> In Progress -> Review -> Need You -> Done.
func DefaultBoardStages() []Stage {
	return []Stage{
		{
			ID:    StageTodo,
			Name:  "Todo",
			Kind:  StageTodo,
			Order: 0,
		},
		{
			ID:    StageInProgress,
			Name:  "In Progress",
			Kind:  StageInProgress,
			Order: 1,
		},
		{
			ID:    StageReview,
			Name:  "Review",
			Kind:  StageReview,
			Order: 2,
			Gates: []StageGate{
				{
					ID:           "independent_review",
					Kind:         "agent_review",
					Name:         "Independent review",
					Required:     true,
					ReviewerRole: RoleReviewer,
				},
			},
		},
		{
			ID:    StageNeedYou,
			Name:  "Need You",
			Kind:  StageNeedYou,
			Order: 3,
		},
		{
			ID:    StageDone,
			Name:  "Done",
			Kind:  StageDone,
			Order: 4,
			TransitionConditions: []string{
				"all_applicable_nodes_passed",
				"all_required_gates_passed",
			},
		},
	}
}

// DefaultMaxRuntimeSeconds is the longest run of one step when no limit is set.
const DefaultMaxRuntimeSeconds = 3 * 60 * 60

// DefaultResourceLimits returns sensible device-aware concurrency defaults.
func DefaultResourceLimits(cpus int) ResourceLimits {
	if cpus < 1 {
		cpus = 2
	}
	devMax := cpus
	if devMax > 6 {
		devMax = 6
	}
	if devMax < 2 {
		devMax = 2
	}
	scopeMax := devMax / 2
	if scopeMax < 2 {
		scopeMax = 2
	}
	return ResourceLimits{
		ProgressWindow:      defaultProgressWindow,
		MaxScopeConcurrent:  scopeMax,
		MaxDeviceConcurrent: devMax,
		CPUHighWatermark:    0.85,
		CPULowWatermark:     0.65,
		MinAvailRAMMB:       512,
		ResumeAvailRAMMB:    768,
		DefaultRetryLimit:   1,
		MaxHandoffs:         2,
		MaxRuntimeSeconds:   DefaultMaxRuntimeSeconds,
	}
}

// DefaultGitPolicy returns safe defaults: isolate parallel edits, add a verified
// result to a project without a remote, ask first with one, and never push or
// open a PR without explicit authority.
func DefaultGitPolicy() GitPolicy {
	return GitPolicy{
		IsolateWorktrees:  true,
		AutoCommit:        false,
		AutoPush:          false,
		CreatePR:          false,
		DirectIntegrate:   false,
		CleanupWorktrees:  false,
		RequireAuthority:  true,
		AllowNoGitProject: true,
	}
}
