package orchestration

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Before quota fallback saved ResumeRef, a paused worker could have a sibling
// snapshot on the failed account's branch. Only consider contiguous attempts
// of the same assignment and inputs, ending at this exact paused checkpoint.
func (s *Service) recoverQuotaWork(ctx context.Context, t Task, n PlanNode, alloc *WorktreeAllocation) (string, error) {
	if !t.project() || n.Kind != "work" || n.SideEffectRisk || !alloc.TaskOwned || n.ResumeRef == "" {
		return "", nil
	}
	dir := alloc.WorktreePath
	var paused *Attempt
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		a := &t.Attempts[i]
		if a.NodeID != n.ID || a.State == "running" || a.State == "queued" {
			continue
		}
		if !a.TaskOwnedWorktree || a.InputKey == "" || a.StartRef == "" {
			break
		}
		if paused == nil {
			if a.Checkpoint != n.ResumeRef || a.Error != pausedAttempt || a.State != "canceled" {
				break
			}
			paused = a
			continue
		}
		if a.State != "failed" || a.ErrorCode != CodeQuotaExhausted || a.Checkpoint != "" || a.InputKey != paused.InputKey || a.DeviceID != paused.DeviceID || a.PlanRevision != paused.PlanRevision || !strings.HasPrefix(a.WorktreeBranch, "lana/") {
			break
		}
		ref := s.workspace.CommitRef(ctx, dir, "refs/heads/"+a.WorktreeBranch)
		if ref == "" || ref == a.StartRef {
			continue
		}
		out, err := s.workspace.gitCmd(ctx, dir, "show", "-s", "--format=%P%n%s", ref)
		if err != nil || strings.TrimSpace(string(out)) != a.StartRef+"\nLana candidate: "+t.ID+"/"+n.ID {
			break
		}
		if !s.sameCandidate(dir, paused.StartRef, a.StartRef) || !s.sameCandidate(dir, alloc.StartRef, n.ResumeRef) {
			break
		}
		base := a.StartRef
		// A repair may have restored the reviewed tree in both attempts.
		if t.PreviousCandidate != "" && strings.Contains(n.Goal, t.PreviousCandidate[:min(8, len(t.PreviousCandidate))]) {
			base = t.PreviousCandidate
		}
		diff := func(from, to string) ([]string, error) {
			files, err := s.workspace.gitCmd(ctx, dir, "diff", "--no-renames", "--name-only", "-z", from, to, "--")
			return parseNullSeparated(files), err
		}
		files, err := diff(base, ref)
		if err != nil {
			return "", err
		}
		pausedFiles, err := diff(base, n.ResumeRef)
		if err != nil {
			return "", err
		}
		different, err := diff(ref, n.ResumeRef)
		if err != nil {
			return "", err
		}
		changed := map[string]bool{}
		for _, file := range different {
			changed[file] = true
		}
		for _, file := range pausedFiles {
			delete(changed, file)
		}
		var restore []string
		for _, file := range files {
			if changed[file] {
				restore = append(restore, file)
			} else if slices.Contains(different, file) {
				return "", fmt.Errorf("quota checkpoint %s and paused checkpoint %s both changed %s", ref, n.ResumeRef, file)
			}
		}
		if len(restore) == 0 {
			continue
		}
		if outside := InspectScope(restore, n.ScopePaths); len(outside) > 0 {
			return "", fmt.Errorf("quota checkpoint %s changes files outside the step: %s", ref, limitedPathList(outside))
		}
		if err := s.workspace.restoreFiles(ctx, dir, ref, restore); err != nil {
			return "", err
		}
		sha, err := s.workspace.SnapshotTaskWorktree(ctx, dir, t.ID, n.ID)
		if err != nil {
			return "", err
		}
		if sha == "" || sha == alloc.StartRef || sha != s.workspace.CommitSHA(ctx, dir) {
			return "", fmt.Errorf("could not save the combined quota checkpoint %s", ref)
		}
		alloc.StartRef = sha
		return ref, nil
	}
	return "", nil
}

func (s *Service) checkpointReport(ctx context.Context, t Task, n PlanNode, a WorktreeAllocation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nContinue from checkpoint %s already in this folder. Keep completed changes. Verify remaining blockers with focused regression tests. Read only relevant ranges and avoid repeating successful reads.", n.ResumeRef)
	base := a.BaseRef
	for i := len(t.Attempts) - 1; i >= 0; i-- {
		prev := t.Attempts[i]
		if prev.NodeID != n.ID || prev.StartRef == "" || prev.StartRef == prev.Checkpoint || prev.Checkpoint == "" {
			continue
		}
		base = prev.StartRef
		if prev.ID != "" {
			if hint := checkHints(s.evidence.path("output", prev.ID)); hint != "" {
				fmt.Fprintf(&b, "\nLast observed test output (unverified, recheck after changes):\n%s", hint)
			}
		}
		if p := prev.Progress; p != nil {
			fmt.Fprintf(&b, "\nLast measured progress: %d/%d %s", p.Done, p.Total, p.Unit)
		}
		break
	}
	if base != "" {
		if out, err := s.workspace.gitCmd(ctx, a.WorktreePath, "diff", "--name-only", "-z", base, "HEAD", "--"); err == nil {
			files := parseNullSeparated(out)
			if len(files) > 0 {
				fmt.Fprintf(&b, "\nCheckpoint changes (%d files): %s", len(files), shorten(strings.Join(files[:min(40, len(files))], ", "), 1800))
			}
		}
	}
	return RedactSensitive(b.String())
}

// Pass only test identifiers, never shell commands or raw tool output.
var testResultLine = regexp.MustCompile(`(?m)^[ \t]*(?:--- (?:PASS|FAIL):[ \t]+[a-zA-Z0-9_./-]+|(?:ok|FAIL)[ \t]+[a-zA-Z0-9_./-]+)`)

func checkHints(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxWorkerLog))
	if err != nil {
		return ""
	}
	matches := testResultLine.FindAllString(string(data), -1)
	return shorten(strings.Join(matches[max(0, len(matches)-10):], "\n"), 800)
}
