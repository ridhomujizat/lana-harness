package orchestration

// UsageTotal sums the use of some attempts. Unknown counts the ones whose tool
// did not report any, so that a sum never looks complete when it is not.
type UsageTotal struct {
	Attempts     int      `json:"attempts"`
	Unknown      int      `json:"unknown"`
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"` // nil means no tool reported a cost
}

// TaskUsage is the use of a task, also by step and by agent.
type TaskUsage struct {
	UsageTotal
	Steps  map[string]UsageTotal `json:"steps"`
	Agents map[string]UsageTotal `json:"agents"`
}

func (u *UsageTotal) add(m UsageMetrics) {
	u.Attempts++
	// A run that Lana stopped or lost reports nothing. That is not zero.
	if m.Unknown || m.InputTokens+m.OutputTokens == 0 && m.CostUSD == nil {
		u.Unknown++
	}
	u.InputTokens += m.InputTokens
	u.OutputTokens += m.OutputTokens
	if m.CostUSD != nil {
		sum := *m.CostUSD
		if u.CostUSD != nil {
			sum += *u.CostUSD
		}
		u.CostUSD = &sum
	}
}

// trackUsage sums what the ended attempts of a Project task used.
func (t *Task) trackUsage() {
	if !t.project() {
		return
	}
	u := TaskUsage{Steps: map[string]UsageTotal{}, Agents: map[string]UsageTotal{}}
	for _, a := range t.Attempts {
		if a.State == "running" || a.State == "queued" || a.Executor == ownerExecutor {
			continue
		}
		u.add(a.Usage)
		step, agent := u.Steps[a.NodeID], u.Agents[a.ProfileID]
		step.add(a.Usage)
		agent.add(a.Usage)
		u.Steps[a.NodeID], u.Agents[a.ProfileID] = step, agent
	}
	t.Usage = &u
}
