package agentcontrol

import (
	"context"
	"path/filepath"

	"github.com/ridhomujizat/lana-harness/internal/pathguard"
)

// folderClaim is one coding agent's resolved working folder and the root of the
// git checkout it works in (its own worktree when Worktree is true).
type folderClaim struct {
	Folder   string
	Checkout string
	Worktree bool
}

func (s *Service) claimForFolder(ctx context.Context, folder string, worktree bool) folderClaim {
	raw := s.expandHome(folder)
	resolved, err := pathguard.Resolve(filepath.Clean(raw))
	if err != nil {
		resolved = filepath.Clean(raw)
	}
	claim := folderClaim{Folder: resolved, Checkout: resolved, Worktree: worktree}
	if s.git != nil {
		if info, rerr := s.git.Resolve(ctx, resolved); rerr == nil && info.Worktree != "" {
			root := info.Worktree
			if r, err := pathguard.Resolve(root); err == nil {
				root = r
			}
			claim.Checkout = root
		}
	}
	return claim
}

func (s *Service) claimForRecordLocked(ctx context.Context, rec *Record) folderClaim {
	if rec == nil {
		return folderClaim{}
	}
	return s.claimForFolder(ctx, rec.Folder, rec.Worktree)
}

// claimsOverlap reports whether two coding agents work on the same resolved
// folder or a folder inside the other, or in the same git checkout. Two own
// worktrees have different checkout roots and do not overlap.
func claimsOverlap(a, b folderClaim) bool {
	if a.Folder == "" || b.Folder == "" {
		return false
	}
	if pathguard.Inside(a.Folder, b.Folder) || pathguard.Inside(b.Folder, a.Folder) {
		return true
	}
	return a.Checkout != "" && a.Checkout == b.Checkout
}

// overlappingRecordLocked returns the active record that overlaps claim. The
// caller holds s.mu.
func (s *Service) overlappingRecordLocked(ctx context.Context, claim folderClaim, excludeID string) *Record {
	for _, other := range s.records {
		if other == nil || other.ID == excludeID || !Active(other.State) {
			continue
		}
		if claimsOverlap(claim, s.claimForRecordLocked(ctx, other)) {
			return other
		}
	}
	return nil
}

func folderBusyRefusal(other *Record) error {
	return Refuse(CodeFolderBusy, "another coding agent (%s) is already working in %s", other.Name, other.Folder)
}
