package orchestration

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// deviceAuto as a device lets Lana pick a laptop for every try of a step.
const deviceAuto = "auto"

// placeOption is one laptop that could run a step.
type placeOption struct {
	ID, Name string
	Refused  string // why it cannot run the step at all
	Local    bool
	Busy     bool // no free slot, or too little CPU or RAM
	Inputs   bool // it already has the work that the step starts from
	Free     int
	Load     float64
}

// bestPlace picks a laptop: one with room first, then one that has the inputs,
// then this one, because nothing must travel, then the one with the most room.
// It gives the reason too. ok is false when no laptop can run the step.
func bestPlace(options []placeOption) (best placeOption, reason string, ok bool) {
	yes := func(b bool) int {
		if b {
			return 0
		}
		return 1
	}
	open := slices.DeleteFunc(slices.Clone(options), func(o placeOption) bool { return o.Refused != "" })
	if len(open) == 0 {
		var why []string
		for _, o := range options {
			why = append(why, strings.TrimSuffix(o.Refused, "."))
		}
		return placeOption{}, strings.Join(why, ". "), false
	}
	if i := slices.IndexFunc(open, func(o placeOption) bool { return o.Local }); i >= 0 && !slices.ContainsFunc(open, func(o placeOption) bool { return !o.Busy }) {
		return open[i], "every laptop is busy", true // It waits here, where nothing must travel.
	}
	slices.SortStableFunc(open, func(a, b placeOption) int {
		return cmp.Or(
			cmp.Compare(yes(!a.Busy), yes(!b.Busy)),
			cmp.Compare(yes(a.Inputs), yes(b.Inputs)),
			cmp.Compare(yes(a.Local), yes(b.Local)),
			cmp.Compare(b.Free, a.Free),
			cmp.Compare(a.Load, b.Load),
			cmp.Compare(a.ID, b.ID),
		)
	})
	best = open[0]
	switch {
	case best.Local:
		reason = "this laptop has room and the inputs"
	case best.Inputs:
		reason = "it has room and the inputs"
	default:
		reason = "it has the most room"
	}
	return best, reason, true
}

// busy tells whether a linked laptop has no room for one more step. sent is
// what this laptop already gave it, which its last answer may not show yet.
func (c RemoteCapabilities) busy(sent int) (free int, busy bool) {
	free = max(c.MaxConcurrent, 1) - max(c.ActiveSlots, sent)
	return free, free <= 0 || c.Resources.CPULoadRatio >= 0.85 || c.Resources.AvailRAMMB > 0 && c.Resources.AvailRAMMB < 512
}

// placeStep picks the laptop of a step with the device Auto. A fixed laptop is
// not touched. A new try can go to another laptop or come back to this one.
func (s *Service) placeStep(ctx context.Context, t *Task, n *PlanNode, r *ResolvedAssignment) {
	if r.deviceAuto && !n.Pinned {
		n.DeviceAuto = true
	}
	if !t.project() || !n.DeviceAuto {
		return
	}
	local := placeOption{ID: s.LocalDeviceID(), Local: true, Inputs: true, Busy: s.admission.busy()}
	if !r.Available {
		local.Refused = cmp.Or(r.Unavailable, "The agent cannot run on this laptop")
	}
	options := []placeOption{local}
	peers := s.commitPeers()
	// The other laptop does not tell whether its account costs money, so a plan
	// that is empty or missing here is no reason to go there.
	noPlan := !r.Available && (r.ResumeAt != nil || r.noPlan)
	// A pin of a local account, an agent of Lana and a step without a commit stay.
	if peers != nil && !noPlan && r.AccountMode != AccountModePinned && r.Executor != "lana" && !r.unfit && s.canSendWork(ctx, t.Workspace) {
		role := executionRole(*n)
		for _, c := range peers.Laptops(ctx) {
			l := Laptop{ID: c.DeviceID, Name: c.DeviceName, Reason: c.refusal(), Tools: c.Executors, CannotWork: c.CannotWork}
			o := placeOption{ID: c.DeviceID, Name: cmp.Or(c.DeviceName, c.DeviceID), Refused: l.cannotRun(r.Executor, r.Executor, role), Load: c.Resources.CPULoadRatio}
			if !c.Online {
				o.Refused = o.Name + " is offline"
			}
			o.Free, o.Busy = c.busy(s.admission.usedOn(c.DeviceID))
			o.Inputs = t.madeOn(n.DependsOn, c.DeviceID)
			options = append(options, o)
		}
	}
	best, reason, ok := bestPlace(options)
	if !ok {
		if len(options) > 1 {
			r.Unavailable = reason
		}
		return
	}
	n.DeviceID, r.DeviceID = best.ID, best.ID
	if best.Local {
		return
	}
	// The accounts of this laptop say nothing about the other one.
	r.Available, r.Unavailable, r.ResumeAt = true, "", nil
	r.AccountRef, r.AccountLabel = "", ""
	r.Reason += "; on " + best.Name + ": " + reason
}

// madeOn tells whether the laptop made the results that a step starts from.
func (t *Task) madeOn(steps []string, device string) bool {
	made := false
	for _, id := range steps {
		last := ""
		for _, a := range t.Attempts {
			if a.NodeID == id && a.State == "completed" {
				last = a.DeviceID
			}
		}
		if last == "" {
			continue // It made no files.
		}
		if last != device {
			return false
		}
		made = true
	}
	return made
}
