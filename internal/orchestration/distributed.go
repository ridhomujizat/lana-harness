package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// RemoteCapabilities advertises a linked device's orchestration capabilities,
// current load and authorized workspaces (REQ-OR-18, AC-OR-19).
type RemoteCapabilities struct {
	DeviceID         string           `json:"device_id"`
	DeviceName       string           `json:"device_name"`
	Online           bool             `json:"online"`
	AllowInbound     bool             `json:"allow_inbound"`
	Executors        []string         `json:"executors"`
	MaxConcurrent    int              `json:"max_concurrent"`
	ActiveSlots      int              `json:"active_slots"`
	Resources        ResourceSnapshot `json:"resources"`
	MappedWorkspaces []string         `json:"mapped_workspaces,omitempty"`
}

// RemoteDispatchRequest is sent from the authority device to a linked device
// over authenticated Lana-Peer transport (REQ-OR-18, AC-OR-19, AC-OR-20).
type RemoteDispatchRequest struct {
	EvidenceRequests   []EvidenceRequest `json:"evidence_requests,omitempty"`
	ReviewEvidence     []Evidence        `json:"review_evidence,omitempty"`
	Role               string            `json:"role,omitempty"`
	Checks             []StageGate       `json:"checks,omitempty"`
	StructuredReview   bool              `json:"structured_review,omitempty"`
	AttemptID          string            `json:"attempt_id"`
	TaskID             string            `json:"task_id"`
	Scope              Scope             `json:"scope"`
	NodeID             string            `json:"node_id"`
	AuthorityDevice    string            `json:"authority_device"`
	DispatchKey        string            `json:"dispatch_key"`
	Generation         int64             `json:"generation"`
	Executor           string            `json:"executor"`
	ProfileID          string            `json:"profile_id"`
	ProviderID         string            `json:"provider_id,omitempty"`
	ModelID            string            `json:"model_id,omitempty"`
	Effort             string            `json:"effort,omitempty"`
	WorkspacePath      string            `json:"workspace_path"`
	BaseRef            string            `json:"base_ref,omitempty"`
	RequiredInputs     map[string]string `json:"required_inputs,omitempty"`
	Title              string            `json:"title"`
	Goal               string            `json:"goal"`
	Instructions       string            `json:"instructions,omitempty"`
	ScopePaths         []string          `json:"scope_paths,omitempty"`
	AcceptanceCriteria []string          `json:"acceptance_criteria,omitempty"`
	Permissions        []string          `json:"permissions,omitempty"`
}

// RemoteCancelRequest cancels a remote attempt fenced by generation (AC-OR-20).
type RemoteCancelRequest struct {
	AttemptID       string `json:"attempt_id"`
	AuthorityDevice string `json:"authority_device"`
	Generation      int64  `json:"generation"`
	Reason          string `json:"reason,omitempty"`
}

// PeerTransport communicates with linked Lana daemons for Phase 7 distributed
// execution. Production wires this to internal/devices.Client over authenticated
// Lana-Peer HTTP/TLS; tests can wire two isolated Services directly or via httptest!
type PeerTransport interface {
	Capabilities(ctx context.Context, deviceID string) (RemoteCapabilities, error)
	Dispatch(ctx context.Context, deviceID string, req RemoteDispatchRequest) (RemoteAttemptReceipt, error)
	AttemptStatus(ctx context.Context, deviceID, attemptID string) (RemoteAttemptReceipt, error)
	Cancel(ctx context.Context, deviceID string, req RemoteCancelRequest) (RemoteAttemptReceipt, error)
}

// RemoteExecutor handles inbound authenticated peer orchestration requests on a
// destination device (REQ-OR-18, AC-OR-19, AC-OR-20). It enforces destination
// permissions, workspace mappings, resource limits, generation fencing and
// durable receipts, and strips credentials/raw transcripts from results.
type RemoteExecutor struct {
	svc        *Service
	mu         sync.Mutex
	activeRuns map[string]context.CancelFunc
}

// NewRemoteExecutor creates a destination handler bound to svc.
func NewRemoteExecutor(svc *Service) *RemoteExecutor {
	return &RemoteExecutor{
		svc:        svc,
		activeRuns: map[string]context.CancelFunc{},
	}
}

// Close cancels all active remote executions on this destination device cleanly.
func (r *RemoteExecutor) Close() {
	r.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(r.activeRuns))
	for _, c := range r.activeRuns {
		cancels = append(cancels, c)
	}
	r.activeRuns = map[string]context.CancelFunc{}
	r.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// Capabilities reports this device's real orchestration capabilities and load.
func (r *RemoteExecutor) Capabilities(ctx context.Context, deviceName string, allowInbound bool) RemoteCapabilities {
	adapters := r.svc.adapters.List()
	execs := make([]string, 0, len(adapters))
	for _, a := range adapters {
		if ok, _ := a.Available(ctx); ok {
			execs = append(execs, a.ID())
		}
	}
	devActive, _ := r.svc.admission.ActiveCounts("")
	devLim := r.svc.admission.DeviceLimits()
	return RemoteCapabilities{
		DeviceID:      r.svc.LocalDeviceID(),
		DeviceName:    deviceName,
		Online:        true,
		AllowInbound:  allowInbound,
		Executors:     execs,
		MaxConcurrent: devLim.MaxDeviceConcurrent,
		ActiveSlots:   devActive,
		Resources:     r.svc.admission.sampler.Sample(),
	}
}

// HandleDispatch validates generation, workspace mapping, base ref, destination
// permissions and destination resource capacity, persists a durable receipt and
// launches the execution on this destination device.
func (r *RemoteExecutor) HandleDispatch(ctx context.Context, req RemoteDispatchRequest, allowInbound bool, allowedWorkspaces []string) (RemoteAttemptReceipt, error) {
	if !allowInbound {
		return RemoteAttemptReceipt{}, codedErr(ErrForbidden, "inbound_off", "this device does not allow inbound orchestrated execution", nil)
	}
	if err := req.Scope.Validate(); err != nil {
		return RemoteAttemptReceipt{}, err
	}
	if (req.TaskID != "" && !safeComponent(req.TaskID)) || ((len(req.EvidenceRequests) > 0 || len(req.ReviewEvidence) > 0) && !safeComponent(req.TaskID)) || !safeComponent(req.AttemptID) || strings.TrimSpace(req.DispatchKey) == "" || req.Generation <= 0 {
		return RemoteAttemptReceipt{}, codedErr(ErrInvalidInput, "invalid_request", "attempt_id, dispatch_key and positive generation are required", nil)
	}
	if strings.TrimSpace(req.WorkspacePath) == "" {
		return RemoteAttemptReceipt{}, codedErr(ErrForbidden, "workspace_unmapped", "explicitly mapped workspace_path is required for remote execution", nil)
	}
	cleanWS := filepath.Clean(req.WorkspacePath)
	if !filepath.IsAbs(cleanWS) || strings.Contains(req.WorkspacePath, "..") {
		return RemoteAttemptReceipt{}, codedErr(ErrForbidden, "workspace_unmapped", "remote workspace_path must be a clean absolute path without traversal", nil)
	}
	// The authority sends its mapping for this device. Scope IDs can differ
	// between devices, so compare against destination-owned folders.
	ws, err := filepath.EvalSymlinks(cleanWS)
	mapped := false
	if info, statErr := os.Stat(ws); err == nil && statErr == nil && info.IsDir() {
		for _, folder := range allowedWorkspaces {
			if !filepath.IsAbs(folder) {
				continue
			}
			base, err := filepath.EvalSymlinks(folder)
			if err != nil {
				continue
			}
			if base == ws {
				mapped = true
				break
			}
			parent := filepath.Join(filepath.Dir(base), ".lana-worktrees", filepath.Base(base))
			if filepath.Dir(ws) == parent {
				out, err := r.svc.workspace.gitCmd(ctx, base, "worktree", "list", "--porcelain", "-z")
				if err == nil && slices.Contains(strings.Split(string(out), "\x00"), "worktree "+ws) {
					mapped = true
					break
				}
			}
		}
	}
	if !mapped {
		return RemoteAttemptReceipt{}, codedErr(ErrForbidden, "workspace_unmapped", "workspace is not mapped on this device", nil)
	}
	req.WorkspacePath = ws
	if len(req.Permissions) != 0 {
		return RemoteAttemptReceipt{}, codedErr(ErrForbidden, "permission_denied", "peer cannot grant execution permissions", nil)
	}

	if req.BaseRef == "" && req.Role == RoleWorker {
		req.BaseRef = r.svc.workspace.CommitSHA(ctx, req.WorkspacePath)
	}
	// Verify base ref matches workspace if a Git base ref was supplied.
	if req.BaseRef != "" && r.svc.workspace != nil {
		head := r.svc.workspace.HeadSHA(ctx, req.WorkspacePath)
		mismatch := head != "" && !strings.HasPrefix(head, req.BaseRef) && !strings.HasPrefix(req.BaseRef, head)
		if mismatch || req.StructuredReview && head != req.BaseRef {
			return RemoteAttemptReceipt{}, codedErr(ErrControlConflict, "base_ref_mismatch", fmt.Sprintf("destination workspace ref %q does not match expected base %q", head, req.BaseRef), nil)
		}
	}

	adapter, ok := r.svc.adapters.Get(req.Executor)
	if !ok {
		return RemoteAttemptReceipt{}, codedErr(ErrIncompatibleChoice, "executor_unavailable", fmt.Sprintf("executor %q is not available on destination device", req.Executor), nil)
	}
	if avail, reason := adapter.Available(ctx); !avail {
		return RemoteAttemptReceipt{}, codedErr(ErrDeviceOffline, "executor_unavailable", reason, nil)
	}

	if req.Role == "" {
		req.Role = RoleWorker
	}
	// Serialize receipt reservation through installation of the cancel handle.
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, found, err := r.svc.store.GetRemoteReceipt(ctx, req.AttemptID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	if found {
		if existing.AuthorityDevice != req.AuthorityDevice {
			return RemoteAttemptReceipt{}, ErrForbidden
		}
		if req.Generation < existing.Generation {
			return RemoteAttemptReceipt{}, ErrStaleGeneration
		}
		if req.DispatchKey == existing.DispatchKey {
			return existing, nil
		}
		if req.Generation == existing.Generation || r.activeRuns[req.AttemptID] != nil ||
			(existing.State != "completed" && existing.State != "failed") {
			return RemoteAttemptReceipt{}, ErrControlConflict
		}
	}

	// Reserve destination compute capacity (REQ-OR-18, AC-OR-19).
	leaseKey := "remote:" + req.AttemptID
	admitted, qReason := r.svc.admission.TryAdmit(AdmissionLease{
		Key:          leaseKey,
		ScopeKey:     req.Scope.Key(),
		TaskID:       req.TaskID,
		NodeID:       req.NodeID,
		Role:         req.Role,
		WorkspaceKey: req.WorkspacePath,
		WritePaths:   req.ScopePaths,
	})
	if !admitted {
		return RemoteAttemptReceipt{}, codedErr(ErrControlConflict, "destination_capacity", qReason, nil)
	}

	now := r.svc.now().UTC()
	receipt := RemoteAttemptReceipt{
		AttemptID:       req.AttemptID,
		TaskID:          req.TaskID,
		ScopeKey:        req.Scope.Key(),
		NodeID:          req.NodeID,
		AuthorityDevice: req.AuthorityDevice,
		DestinationID:   r.svc.LocalDeviceID(),
		DispatchKey:     req.DispatchKey,
		Generation:      req.Generation,
		WorkspacePath:   req.WorkspacePath,
		BaseRef:         req.BaseRef,
		State:           "running",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := r.svc.store.SaveRemoteReceipt(ctx, receipt); err != nil {
		r.svc.admission.Release(leaseKey)
		return RemoteAttemptReceipt{}, err
	}

	runCtx, cancel := context.WithCancel(r.svc.rootContext())
	r.activeRuns[req.AttemptID] = cancel

	go func() {
		defer cancel()
		defer func() {
			r.svc.admission.Release(leaseKey)
			r.mu.Lock()
			delete(r.activeRuns, req.AttemptID)
			r.mu.Unlock()
		}()
		execReq := ExecutionRequest{
			StructuredReview:   req.StructuredReview,
			Scope:              req.Scope,
			TaskID:             req.TaskID,
			NodeID:             req.NodeID,
			AttemptID:          req.AttemptID,
			DispatchKey:        req.DispatchKey,
			Role:               req.Role,
			ProfileID:          req.ProfileID,
			ProviderID:         req.ProviderID,
			ModelID:            req.ModelID,
			Effort:             req.Effort,
			DeviceID:           r.svc.LocalDeviceID(),
			Title:              req.Title,
			Goal:               req.Goal,
			Instructions:       req.Instructions,
			ScopePaths:         req.ScopePaths,
			AcceptanceCriteria: req.AcceptanceCriteria,
			Workspace:          req.WorkspacePath,
			WorktreePath:       req.WorkspacePath,
			BaseRef:            req.BaseRef,
			ContextRefs:        req.RequiredInputs,
		}
		if err := r.svc.prepareRemoteEvidence(runCtx, req, &execReq); err != nil {
			r.finishReceipt(req.AttemptID, req.Generation, "failed", "", err.Error(), "", nil, UsageMetrics{})
			return
		}
		if req.Role == RoleReviewer {
			execReq.Role = RoleReviewer
		}
		inbox, err := os.OpenRoot(execReq.EvidenceDir)
		if err != nil {
			r.finishReceipt(req.AttemptID, req.Generation, "failed", "", err.Error(), "", nil, UsageMetrics{})
			return
		}
		defer func() { _ = inbox.Close() }()
		handle, err := adapter.Start(runCtx, execReq)
		if err != nil {
			r.finishReceipt(req.AttemptID, req.Generation, "failed", "", RedactSensitive(err.Error()), "", nil, UsageMetrics{})
			return
		}
		st, err := adapter.Wait(runCtx, handle)
		if err != nil || runCtx.Err() != nil {
			_ = adapter.Stop(context.Background(), handle)
			r.finishReceipt(req.AttemptID, req.Generation, "canceled", "", "canceled by authority", "", nil, st.Usage)
			return
		}
		// Strip credentials & raw transcripts from remote result (AC-OR-20).
		cleanOutputs := sanitizeOutputs(st.Outputs)
		candRef := st.CandidateRef
		if r.svc.workspace != nil {
			candRef = r.svc.workspace.HeadSHA(context.Background(), req.WorkspacePath)
		}
		state := st.State
		if state == "" {
			state = "completed"
		}
		st.State = state
		batch := r.svc.remoteEvidence(runCtx, req, &st, inbox)
		r.finishReceipt(req.AttemptID, req.Generation, st.State, RedactSensitive(st.Summary), RedactSensitive(st.Error), candRef, cleanOutputs, st.Usage, batch)
	}()

	return receipt, nil
}

func (r *RemoteExecutor) finishReceipt(attemptID string, generation int64, state, summary, errMsg, candidateRef string, outputs map[string]any, usage UsageMetrics, batch ...*evidenceBatch) {
	ctx := context.Background()
	cur, ok, err := r.svc.store.GetRemoteReceipt(ctx, attemptID)
	if err != nil || !ok {
		return
	}
	// Never overwrite a confirmed cancellation or newer generation (AC-OR-20)!
	if cur.State != "running" || generation != cur.Generation {
		return
	}
	if state == "completed" {
		cur.ChangedFiles, _ = r.svc.workspace.ChangedFiles(ctx, cur.WorkspacePath, cur.BaseRef)
	}
	cur.State = state
	cur.Summary = summary
	cur.Error = errMsg
	cur.CandidateRef = candidateRef
	cur.Outputs = outputs
	cur.Usage = usage
	if len(batch) > 0 {
		cur.Evidence = batch[0].Items
		cur.EvidenceErrors = batch[0].Errors
	}
	cur.UpdatedAt = r.svc.now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	latest, ok, err := r.svc.store.GetRemoteReceipt(ctx, attemptID)
	if err == nil && ok && latest.State == "running" && latest.Generation == generation {
		_ = r.svc.store.SaveRemoteReceipt(ctx, cur)
	}
}

// HandleStatus returns the durable destination receipt for attemptID.
func (r *RemoteExecutor) HandleStatus(ctx context.Context, attemptID string) (RemoteAttemptReceipt, error) {
	rec, ok, err := r.svc.store.GetRemoteReceipt(ctx, attemptID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	if !ok {
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	return rec, nil
}

// HandleCancel terminates an active remote attempt and fences late results.
func (r *RemoteExecutor) HandleCancel(ctx context.Context, req RemoteCancelRequest) (RemoteAttemptReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok, err := r.svc.store.GetRemoteReceipt(ctx, req.AttemptID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	if !ok {
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	if req.AuthorityDevice == "" || req.AuthorityDevice != rec.AuthorityDevice {
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	if req.Generation <= 0 || req.Generation != rec.Generation {
		return RemoteAttemptReceipt{}, codedErr(ErrStaleGeneration, "stale_generation", "cancel generation is stale", nil)
	}
	if rec.State != "running" && rec.State != "accepted" && rec.State != "canceling" {
		return rec, nil
	}
	rec.State = "canceled"
	if req.Reason != "" {
		rec.Error = RedactSensitive(req.Reason)
	}
	rec.UpdatedAt = r.svc.now().UTC()
	if err := r.svc.store.SaveRemoteReceipt(ctx, rec); err != nil {
		return RemoteAttemptReceipt{}, err
	}
	cancel := r.activeRuns[req.AttemptID]
	if cancel != nil {
		cancel()
	}
	return rec, nil
}

func sanitizeOutputs(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "transcript") ||
			strings.Contains(lower, "secret") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "credential") ||
			strings.Contains(lower, "password") ||
			strings.Contains(lower, "api_key") {
			continue
		}
		if s, ok := v.(string); ok {
			out[k] = RedactSensitive(s)
		} else {
			out[k] = v
		}
	}
	return out
}
