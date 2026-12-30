package orchestration

import (
	"context"
	"os"
	"slices"
	"time"
)

// Do not expose a stable fingerprint of the process environment across restarts.
var verificationSalt = newID("runtime")

func (s *Service) checkIdentity(ctx context.Context, dir, command, key string) string {
	if key == "" || dir == "" || ctx.Err() != nil {
		return ""
	}
	status, err := s.workspace.gitCmd(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil || len(status) != 0 {
		return ""
	}
	tree, err := s.workspace.gitCmd(ctx, dir, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil || len(tree) == 0 {
		return ""
	}
	env := os.Environ()
	slices.Sort(env)
	return hashPayload([]any{verificationSalt, tree, command, key, env})
}

func (s *Service) verify(ctx context.Context, t *Task, id, dir, command, key string) CheckExecutionResult {
	v, _ := s.meters.Load(id)
	m, _ := v.(*attemptMeter)
	finish := m.checking()
	started := time.Now()
	token := s.checkIdentity(ctx, dir, command, key)
	if token != "" && t != nil {
		for _, c := range slices.Backward(t.Checks) {
			if c.Reviewer != "runtime" || c.Kind != "automated_check" || c.Details["cache_id"] != token {
				continue
			}
			if c.Status != "passed" || c.InvalidatedAt != nil {
				break
			}
			finish(true)
			return CheckExecutionResult{Passed: true, Output: c.Observed, reused: true, cacheID: token}
		}
	}
	res := s.workspace.RunVerificationCommand(ctx, dir, command, checkTimeout)
	res.durationMS = time.Since(started).Milliseconds()
	if token != "" && token == s.checkIdentity(ctx, dir, command, key) {
		res.cacheID = token
	}
	finish(false)
	return res
}

func (r CheckExecutionResult) details() map[string]any {
	d := map[string]any{"exit_code": r.ExitCode, "duration_ms": r.durationMS, "reused": r.reused}
	if r.cacheID != "" {
		d["cache_id"] = r.cacheID
	}
	return d
}
