package orchestration

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Finding struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	ReportedKind string `json:"reported_kind,omitempty"`
	Status       string `json:"status"`
	DoneWhenID   string `json:"done_when_id,omitempty"`
	Title        string `json:"title"`
	File         string `json:"file,omitempty"`
	Line         int    `json:"line,omitempty"`
	Trigger      string `json:"trigger,omitempty"`
	Severity     string `json:"severity,omitempty"`
	Category     string `json:"category,omitempty"`
	FirstRound   int    `json:"first_round"`
	LastRound    int    `json:"last_round"`
	Reason       string `json:"reason,omitempty"`
}

func (f Finding) blocks() bool {
	return f.Status == "open" && (f.Kind == "bug" || f.Kind == "unrequested")
}
func (f Finding) reportedKind() string {
	if f.ReportedKind != "" {
		return f.ReportedKind
	}
	return f.Kind
}
func (f Finding) key() string {
	return f.File + "\x00" + f.reportedKind() + "\x00" + strings.Join(strings.Fields(strings.ToLower(f.Title)), " ")
}
func (f Finding) rank() int {
	switch f.Severity {
	case "critical":
		return 0
	case "major", "high":
		return 1
	case "minor", "medium":
		return 2
	}
	return 3
}

var changedHunk = regexp.MustCompile(`(?m)^@@ -[0-9,]+ \+([0-9]+)(?:,([0-9]+))? @@`)

func (m *WorkspaceManager) lineChanged(dir, from, to string, f Finding) bool {
	if dir == "" || f.File == "" || from == "" || to == "" {
		return false
	}
	diff, err := m.gitCmd(context.Background(), dir, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "-U0", from, to, "--", f.File)
	return err == nil && lineInDiff(diff, f.Line)
}

// lineInDiff reports whether a diff without context changes the line. Line 0 is
// the whole file.
func lineInDiff(diff []byte, line int) bool {
	if len(diff) == 0 || line == 0 {
		return len(diff) > 0
	}
	for _, match := range changedHunk.FindAllSubmatch(diff, -1) {
		start, _ := strconv.Atoi(string(match[1]))
		count := 1
		if len(match[2]) > 0 {
			count, _ = strconv.Atoi(string(match[2]))
		}
		if line >= start && line < start+count {
			return true
		}
	}
	return false
}

// changedSinceReview reports whether the file of a finding changed after the
// previous review. Without commits it compares the kept copies. A file that Lana
// does not know counts as changed, so that a real problem is not hidden.
func (s *Service) changedSinceReview(t *Task, dir, ref string, f Finding) bool {
	if !t.project() || !strings.HasPrefix(ref, "nogit-") && !strings.Contains(ref, "-dirty-") {
		return s.workspace.lineChanged(dir, t.PreviousCandidate, ref, f)
	}
	name := path.Clean(filepath.ToSlash(f.File))
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return true
	}
	es := &s.evidence
	now, err := es.fileDigestCached(dir, name)
	reviewed := es.loadFolder(t.ID).Owner[name]
	for _, a := range t.Artifacts {
		if digest := es.versionFiles(t.ID, a)[name]; digest != "" && a.Validation == ArtifactVerified && a.CreatedAt.Before(t.previousReview()) {
			reviewed = digest
		}
	}
	if err != nil || reviewed == "" || !es.hasCopy(t.ID, reviewed) {
		return err != nil || now != reviewed
	}
	if now == reviewed {
		return false
	}
	// Git compares two files also outside a repository. It ends with 1 for a difference.
	_, err = s.workspace.gitCmd(context.Background(), dir, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "-U0", "--", es.copyPath(t.ID, reviewed), filepath.Join(dir, filepath.FromSlash(name)))
	var diff *gitError
	return !errors.As(err, &diff) || diff.code != 1 || lineInDiff(diff.stdout, f.Line)
}

// previousReview is the time when the review of the previous candidate started.
func (t *Task) previousReview() (at time.Time) {
	for _, a := range t.Attempts {
		if i := findNodeIndex(t.Plan.Nodes, a.NodeID); i >= 0 && t.Plan.Nodes[i].Kind == "review" && a.CandidateRef == t.PreviousCandidate && a.StartedAt.After(at) {
			at = a.StartedAt
		}
	}
	return at
}

func outsideAssignment(t Task, file string) bool {
	if file == "" {
		return false
	}
	var paths []string
	for _, n := range t.Plan.Nodes {
		if n.Kind != "work" || n.State == NodeSkipped {
			continue
		}
		scope := n.ScopePaths
		if len(scope) == 0 {
			scope = n.WritePaths
		}
		if len(scope) == 0 {
			return false
		}
		paths = append(paths, scope...)
	}
	return len(paths) > 0 && len(InspectScope([]string{file}, paths)) > 0
}

func (s *Service) classifyFinding(t *Task, f *Finding, dir, ref string) {
	reported := f.Kind
	f.Reason = ""
	f.ReportedKind = ""
	if f.Kind == "bug" && (strings.TrimSpace(f.Trigger) == "" || strings.TrimSpace(f.File) == "") {
		f.ReportedKind = reported
		f.Kind = "note"
		f.Reason = "A bug needs a file and a concrete trigger."
	}
	if f.Kind == "unrequested" && !outsideAssignment(*t, f.File) {
		f.ReportedKind = reported
		f.Kind = "note"
		f.Reason = "Outside scope was not established."
	}
	critical := f.Severity == "critical" && (f.Category == "security" || f.Category == "data_loss")
	if f.Kind != "note" && t.ReviewRound > 1 && !critical && !s.changedSinceReview(t, dir, ref, *f) {
		f.ReportedKind = reported
		f.Kind = "note"
		f.Reason = "These lines did not change since the previous candidate."
	}
}

// A complete review closes omitted blockers. Retain their identities so a
// later regression can be distinguished from a new observation.
func (s *Service) mergeFindings(t *Task, in []Finding, dir, ref string) bool {
	byID, byKey := map[string]int{}, map[string]int{}
	for i, f := range t.Findings {
		byID[f.ID] = i
		byKey[f.key()] = i
	}
	slices.SortStableFunc(in, func(a, b Finding) int { return a.rank() - b.rank() })
	seen := map[int]bool{}
	blocks, notes := 0, 0
	returned := false
	for _, f := range in {
		i, known := byID[f.ID]
		if !known {
			i, known = byKey[f.key()]
		}
		if known {
			if seen[i] || t.Findings[i].Status == "dismissed" {
				continue
			}
			seen[i] = true
			prior := t.Findings[i]
			if f.Status == "fixed" || f.Status == "dismissed" {
				t.Findings[i].Status = f.Status
				t.Findings[i].LastRound = t.ReviewRound
				continue
			}
			if prior.Kind == "note" && prior.ReportedKind != "" {
				f.ID = prior.ID
				f.FirstRound = prior.FirstRound
				f.Title = prior.Title
				if f.File == "" {
					f.File = prior.File
				}
				if f.Line == 0 {
					f.Line = prior.Line
				}
				if f.Kind == "note" {
					f.ReportedKind = prior.ReportedKind
					f.Reason = prior.Reason
				} else {
					s.classifyFinding(t, &f, dir, ref)
				}
			} else {
				f = prior
			}
		} else {
			if f.Status == "fixed" || f.Status == "dismissed" {
				continue
			}
			f.ID = newID("fnd")
			f.FirstRound = t.ReviewRound
			s.classifyFinding(t, &f, dir, ref)
		}
		f.Status = "open"
		f.LastRound = t.ReviewRound
		if f.blocks() {
			if blocks >= 6 {
				continue
			}
			blocks++
		} else {
			if notes >= 6 {
				continue
			}
			notes++
		}
		if known {
			wasBlocker := t.Findings[i].Kind == "bug" || t.Findings[i].Kind == "unrequested"
			returned = returned || (t.Findings[i].Status == "fixed" && wasBlocker && f.blocks())
			t.Findings[i] = f
		} else {
			seen[len(t.Findings)] = true
			byKey[f.key()] = len(t.Findings)
			t.Findings = append(t.Findings, f)
		}
	}
	for i := range t.Findings {
		f := &t.Findings[i]
		if f.blocks() && f.LastRound < t.ReviewRound {
			f.Status = "fixed"
			f.LastRound = t.ReviewRound
		}
	}
	return returned
}
