package orchestration

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type DoneWhenCheck struct {
	// CacheKey opts deterministic review commands into reuse. Change it with external dependencies.
	CacheKey     string `json:"cache_key,omitempty"`
	Kind         string `json:"kind"`
	Command      string `json:"command,omitempty"`
	RequestID    string `json:"request_id,omitempty"`
	EvidenceKind string `json:"evidence_kind,omitempty"`
}

func (c DoneWhenCheck) reviewerDecides() bool {
	return c.Kind == "review" || (c.Kind == "command" && strings.TrimSpace(c.Command) == "")
}

func (c DoneWhenCheck) runtimeCommand() bool {
	return c.Kind == "command" && strings.TrimSpace(c.Command) != ""
}

type DoneWhenItem struct {
	ID           string        `json:"id"`
	Text         string        `json:"text"`
	Source       string        `json:"source"`
	Check        DoneWhenCheck `json:"check"`
	NodeID       string        `json:"node_id,omitempty"`
	Status       string        `json:"status"`
	Reason       string        `json:"reason,omitempty"`
	CandidateRef string        `json:"candidate_ref,omitempty"`
	Prior        string        `json:"prior,omitempty"` // status before a recheck; it holds again when nothing changed
}

func ownerAction(actor string) bool {
	return actor == "owner" || strings.HasPrefix(actor, "owner:") && !strings.HasPrefix(actor, "owner:workbench-pane:")
}

func validEvidenceKind(kind string) bool {
	switch kind {
	case "", "text", "image", "video", "file", "link":
		return true
	}
	return false
}

func normalizeEvidenceKind(kind string) string {
	if kind == "" {
		return "image"
	}
	return kind
}

func evidenceRequestKind(reqs []EvidenceRequest, id, fallback string) string {
	for _, r := range reqs {
		if r.ID == id && r.Kind != "" {
			return r.Kind
		}
	}
	return normalizeEvidenceKind(fallback)
}

func sameDoneWhenItem(prior, incoming DoneWhenItem, reqs []EvidenceRequest) bool {
	if prior.Text != incoming.Text || prior.NodeID != incoming.NodeID || prior.Check.Kind != incoming.Check.Kind {
		return false
	}
	if prior.Check.Kind == "evidence" {
		if strings.TrimSpace(incoming.Check.RequestID) != "" {
			if prior.Check.RequestID != incoming.Check.RequestID {
				return false
			}
			if incoming.Check.EvidenceKind != "" && incoming.Check.EvidenceKind != evidenceRequestKind(reqs, prior.Check.RequestID, prior.Check.EvidenceKind) {
				return false
			}
			return true
		}
		return prior.Check.RequestID != "" && evidenceRequestKind(reqs, prior.Check.RequestID, prior.Check.EvidenceKind) == normalizeEvidenceKind(incoming.Check.EvidenceKind)
	}
	return prior.Check == incoming.Check
}

func (t Task) validateTaskDoneWhen(items []DoneWhenItem) error {
	if err := validateDoneWhen(items, &t.Plan); err != nil {
		return err
	}
	reqs := map[string]bool{}
	for _, r := range t.EvidenceRequests {
		if r.ID != "" {
			reqs[r.ID] = true
		}
	}
	for _, d := range items {
		if d.Check.Kind == "evidence" && strings.TrimSpace(d.Check.RequestID) != "" && !reqs[d.Check.RequestID] {
			return codedErr(ErrInvalidInput, "invalid_done_when", "Unknown evidence request "+d.Check.RequestID, nil)
		}
	}
	return nil
}

func validateDoneWhen(items []DoneWhenItem, plan *Plan) error {
	bad := func(reason string) error { return codedErr(ErrInvalidInput, "invalid_done_when", reason, nil) }
	if len(items) < 1 || len(items) > 20 {
		return bad("Supply one to twenty items")
	}
	seen := map[string]bool{}
	for _, d := range items {
		if strings.TrimSpace(d.Text) == "" || utf8.RuneCountInString(d.Text) > 500 {
			return bad("Each item needs one to 500 characters")
		}
		if d.Source != "" && !slices.Contains([]string{"owner", "agent", "default"}, d.Source) {
			return bad("Invalid item source")
		}
		if d.ID != "" && (strings.TrimSpace(d.ID) == "" || seen[d.ID]) {
			return bad("Item IDs must be unique and nonblank")
		}
		seen[d.ID] = true
		if plan != nil && d.NodeID != "" && findNodeIndex(plan.Nodes, d.NodeID) < 0 {
			return bad("Unknown node " + d.NodeID)
		}
		c := d.Check
		switch {
		case c.Kind == "command" && c.RequestID == "" && c.EvidenceKind == "":
		case c.Kind == "evidence" && c.Command == "" && validEvidenceKind(c.EvidenceKind):
		case (c.Kind == "review" || c.Kind == "owner") && c.Command == "" && c.RequestID == "" && c.EvidenceKind == "":
		default:
			return bad("Each item needs exactly one valid check")
		}
	}
	return nil
}

func validateDefaults(items []DoneWhenItem, stages []Stage) error {
	if len(items) > 0 {
		if err := validateDoneWhen(items, nil); err != nil {
			return err
		}
	}
	for _, st := range stages {
		if len(st.DoneWhen) > 0 {
			if err := validateDoneWhen(st.DoneWhen, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *Task) initDoneWhen(items []DoneWhenItem, b Board, settings ScopeSettings, stages []Stage) error {
	source := "owner"
	if len(items) == 0 {
		items = t.Plan.DoneWhen
	}
	if len(items) == 0 {
		source = "default"
		items = slices.Clone(b.DoneWhen)
		if t.Scope.Kind == ScopeWorkbench || len(items) == 0 {
			items = slices.Clone(settings.DoneWhen)
		}
		for _, st := range stages {
			for _, n := range t.Plan.Nodes {
				if n.StageID != st.ID || n.State == NodeSkipped {
					continue
				}
				for _, d := range st.DoneWhen {
					if d.NodeID == "" {
						d.NodeID = n.ID
					}
					items = append(items, d)
				}
				break
			}
		}
		if len(items) == 0 {
			source = "agent"
			goal := []rune(strings.TrimSpace(t.Brief))
			items = []DoneWhenItem{{Text: string(goal[:min(500, len(goal))]), Check: DoneWhenCheck{Kind: "review"}}}
		}
	}
	limit := settings.Limits.DefaultRetryLimit
	for _, n := range t.Plan.Nodes {
		if n.Kind == "work" && n.RetryLimit > 0 {
			limit = n.RetryLimit
			break
		}
	}
	t.ReviewLimit = 1 + max(1, limit)
	return t.replaceDoneWhen(items, source, time.Time{})
}

func (t *Task) replaceDoneWhen(items []DoneWhenItem, source string, now time.Time) error {
	if err := t.validateTaskDoneWhen(items); err != nil {
		return err
	}
	old := map[string]DoneWhenItem{}
	for _, d := range t.DoneWhen {
		old[d.ID] = d
	}
	claimed := map[string]bool{}
	for _, d := range items {
		if d.ID != "" {
			claimed[d.ID] = true
		}
	}
	next := slices.Clone(items)
	var newReqs []EvidenceRequest
	for i, d := range next {
		if d.ID == "" && i < len(t.DoneWhen) {
			prior := t.DoneWhen[i]
			if sameDoneWhenItem(prior, d, t.EvidenceRequests) && !claimed[prior.ID] {
				d.ID = prior.ID
				claimed[prior.ID] = true
			}
		}
		if d.ID == "" {
			for _, prior := range t.DoneWhen {
				if _, ok := old[prior.ID]; ok && !claimed[prior.ID] && sameDoneWhenItem(prior, d, t.EvidenceRequests) {
					d.ID = prior.ID
					claimed[prior.ID] = true
					break
				}
			}
		}
		if d.ID == "" {
			d.ID = newID("dw")
		}
		if p, ok := old[d.ID]; ok && sameDoneWhenItem(p, d, t.EvidenceRequests) {
			next[i] = p
			delete(old, d.ID)
			continue
		}
		if d.Check.Kind == "evidence" && strings.TrimSpace(d.Check.RequestID) == "" {
			kind := normalizeEvidenceKind(d.Check.EvidenceKind)
			reqID := newID("evr")
			newReqs = append(newReqs, EvidenceRequest{
				ID:          reqID,
				Kind:        kind,
				Description: strings.TrimSpace(d.Text),
				NodeID:      d.NodeID,
				Required:    true,
				Source:      source,
			})
			d.Check.RequestID = reqID
			d.Check.EvidenceKind = kind
		}
		next[i] = DoneWhenItem{ID: d.ID, NodeID: d.NodeID, Text: d.Text, Check: d.Check, Source: source, Status: "open"}
	}
	if len(newReqs) > 0 {
		if err := t.addRequests(newReqs, source); err != nil {
			return err
		}
	}
	for i := range t.Checks {
		c := &t.Checks[i]
		if _, ok := old[c.GateID]; ok && c.InvalidatedAt == nil {
			c.Status = "invalidated"
			c.InvalidatedAt = &now
		}
	}
	t.DoneWhen = next
	t.syncDoneWhen()
	if now.IsZero() {
		return nil
	}
	if t.ReviewLimit == 0 {
		t.ReviewLimit = 2
	}
	t.PlanRevision++
	t.Plan.Revision = t.PlanRevision
	for i := range t.Attempts {
		a := &t.Attempts[i]
		if a.PlanRevision == t.PlanRevision-1 && (a.State == "running" || a.State == "queued") {
			// A list edit does not supersede work. Discard in-flight reviews of the old list.
			a.PlanRevision = t.PlanRevision
			if j := findNodeIndex(t.Plan.Nodes, a.NodeID); j >= 0 && t.Plan.Nodes[j].Kind == "review" {
				a.ReviewStale = true
			}
		}
	}
	for i := range t.Decisions {
		d := &t.Decisions[i]
		if d.Status != "pending" {
			continue
		}
		switch d.Kind {
		case "plan_approval":
			d.DoneWhen = slices.Clone(next)
		case "done_when_change":
			d.Status = "invalidated"
		case "review_not_converging", "review_unclear", "done_when_owner":
			d.Status = "invalidated"
			if j := findNodeIndex(t.Plan.Nodes, d.NodeID); j >= 0 {
				t.Plan.Nodes[j].State = NodePending
			}
			t.State = TaskQueued
		}
	}
	return nil
}

func (t *Task) reopenDoneWhen(affected map[string]bool, resetNotMet bool) {
	if len(t.DoneWhen) == 0 || len(affected) == 0 {
		return
	}
	evNode := map[string]string{}
	for _, r := range t.EvidenceRequests {
		evNode[r.ID] = r.NodeID
	}
	changed := false
	for i := range t.DoneWhen {
		d := &t.DoneWhen[i]
		depends := d.NodeID == "" || affected[d.NodeID]
		if !depends && d.Check.Kind == "evidence" && d.Check.RequestID != "" {
			if rn, ok := evNode[d.Check.RequestID]; ok && (rn == "" || affected[rn]) {
				depends = true
			}
		}
		if !depends || d.Status == "open" || (!resetNotMet && d.Status == "not_met") {
			continue
		}
		if t.project() {
			d.Prior = d.Status
		}
		d.Status = "open"
		d.Reason = ""
		d.CandidateRef = ""
		changed = true
	}
	if changed {
		t.syncDoneWhen()
	}
}

func (t *Task) syncDoneWhen() {
	t.Plan.DoneWhen = slices.Clone(t.DoneWhen)
	if len(t.DoneWhen) == 0 {
		return
	}
	for i := range t.Plan.Nodes {
		n := &t.Plan.Nodes[i]
		n.AcceptanceCriteria = nil
		for _, d := range t.DoneWhen {
			if d.NodeID == n.ID || n.Kind == "review" || d.NodeID == "" && n.Kind == "work" {
				n.AcceptanceCriteria = append(n.AcceptanceCriteria, d.Text)
			}
		}
	}
}

func (t *Task) editDoneWhen(req TaskActionRequest, actor string, now time.Time) error {
	if t.State.IsTerminal() {
		return ErrControlConflict
	}
	if req.Action == "set_done_when" {
		if !ownerAction(actor) {
			return ErrForbidden
		}
		if req.ExpectedRevision != t.Revision {
			return ErrStaleRevision
		}
		return t.replaceDoneWhen(req.DoneWhen, "owner", now)
	}
	if err := t.validateTaskDoneWhen(req.DoneWhen); err != nil {
		return err
	}
	proposed := slices.Clone(req.DoneWhen)
	for i := range proposed {
		d := &proposed[i]
		d.Status = "open"
		d.Source = "agent"
		d.Reason = ""
		d.CandidateRef = ""
	}
	t.Decisions = append(t.Decisions, Decision{ID: newID("dec"), TaskID: t.ID, Kind: "done_when_change", Action: req.Action, Reason: req.Reason, Choices: []string{"accept", "reject"}, CreatedAt: now, Status: "pending", DoneWhen: proposed})
	return nil
}
