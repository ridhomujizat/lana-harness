package orchestration

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// quotaDecision asks the owner what to do when the plan of an agent ran out.
// Another try fails the same way, so Lana does not use its tries on it.
const quotaDecision = "quota"

var (
	quotaText = regexp.MustCompile(`(?i)resource_exhausted|quota (?:is )?(?:reached|exceeded|exhausted|used up)|insufficient[_ ](?:quota|credits?|balance)|usage[_ ]limit[_ ](?:reached|exceeded)|(?:hit|reached) your (?:[\w-]+ ){0,3}limit|(?:5-hour|weekly|session) limit reached|out of (?:credits|(?:extra )?usage)`)
	quotaIn   = regexp.MustCompile(`(?i)(?:resets?|try again) in ((?:~?\d+ ?(?:days?|hours?|hrs?|minutes?|mins?|seconds?|secs?|d|h|m|s)\b[ ,]*|\d+[dhms])+)`)
	quotaPart = regexp.MustCompile(`(?i)(\d+) ?([dhms])`)
	quotaUnix = regexp.MustCompile(`(?i)limit reached\|(\d{10})\b`)
	quotaAt   = regexp.MustCompile(`(?i)(?:resets?|try again)(?: at)? (?:([a-z]{3})[a-z]* (\d{1,2})(?:st|nd|rd|th)?,?(?: (\d{4}))?,?(?: at)? )?(\d{1,2})(?::(\d{2}))? ?([ap]m)(?: \(([\w/+-]+)\))?`)
)

// quotaReached says whether a coding tool stopped because its plan ran out,
// and when the plan works again. The time is zero when the tool did not say it.
func quotaReached(diag string, now time.Time) (bool, time.Time) {
	// Only the message of the tool itself counts, not a test that talks about a quota.
	if !strings.Contains(diag, " exited with error: ") && !strings.Contains(diag, " returned empty output: ") || !quotaText.MatchString(diag) {
		return false, time.Time{}
	}
	if m := quotaUnix.FindStringSubmatch(diag); m != nil {
		sec, _ := strconv.ParseInt(m[1], 10, 64)
		return true, time.Unix(sec, 0)
	}
	if m := quotaIn.FindStringSubmatch(diag); m != nil {
		var wait time.Duration
		for _, p := range quotaPart.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.Atoi(p[1])
			wait += time.Duration(n) * map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}[strings.ToLower(p[2])]
		}
		return true, now.Add(wait)
	}
	m := quotaAt.FindStringSubmatch(diag)
	if m == nil {
		return true, time.Time{}
	}
	zone := time.Local // The tool writes the clock of this laptop; the task keeps UTC.
	if m[7] != "" {
		if z, err := time.LoadLocation(m[7]); err == nil {
			zone = z
		}
	}
	local := now.In(zone)
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5])
	hour %= 12
	if strings.EqualFold(m[6], "pm") {
		hour += 12
	}
	year, month, day := local.Date()
	if m[1] == "" {
		at := time.Date(year, month, day, hour, minute, 0, 0, zone)
		if at.Before(now.Add(-10 * time.Minute)) {
			at = at.AddDate(0, 0, 1)
		}
		return true, at
	}
	named, err := time.Parse("Jan", strings.ToUpper(m[1][:1])+strings.ToLower(m[1][1:]))
	if err != nil {
		return true, time.Time{}
	}
	day, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		year, _ = strconv.Atoi(m[3])
	}
	at := time.Date(year, named.Month(), day, hour, minute, 0, 0, zone)
	if m[3] == "" && at.Before(now.AddDate(0, 0, -1)) {
		at = at.AddDate(1, 0, 0)
	}
	return true, at
}

// askQuota makes the question for a step whose agent has no quota left.
func askQuota(t *Task, node *PlanNode, attemptID, diag string, resume, now time.Time) Decision {
	tool, _, _ := strings.Cut(diag, " exited with error: ")
	tool, _, _ = strings.Cut(tool, " returned empty output: ")
	d := Decision{
		ID: newID("dec"), TaskID: t.ID, NodeID: node.ID, AttemptID: attemptID,
		Kind: quotaDecision, Action: "quota_reached",
		Reason:  fmt.Sprintf("%s has no quota left, so step %q stopped.", tool, node.Title),
		Choices: []string{"retry", "reassign", "cancel"}, Status: "pending", CreatedAt: now,
	}
	if !resume.IsZero() {
		// One minute more, so that the first try does not come too early.
		resume = resume.Add(time.Minute).Truncate(time.Minute)
		d.ResumeAt = &resume
		at := resume.Local()
		clock := at.Format("15:04")
		if at.Format(time.DateOnly) != now.Local().Format(time.DateOnly) {
			clock = at.Format("15:04 on 2 January")
		}
		d.Reason += fmt.Sprintf(" Lana continues it at %s, when the quota is back. Another agent can do it now.", clock)
	}
	return d
}

// resumeAfterQuota continues the steps whose agent has quota again.
func (s *Service) resumeAfterQuota(ctx context.Context) {
	tasks, err := s.store.ListAllActiveTasks(ctx)
	if err != nil || s.isPaused() {
		return
	}
	for _, t := range tasks {
		for _, d := range t.Decisions {
			if d.Kind != quotaDecision || d.Status != "pending" || d.ResumeAt == nil || s.now().Before(*d.ResumeAt) {
				continue
			}
			if _, err := s.ResolveDecision(ctx, t.Scope, t.ID, "system", ResolveDecisionRequest{DecisionID: d.ID, Response: "retry"}); err != nil {
				s.logger.Warn("orchestration: continue after quota", "task", t.ID, "error", err)
			}
		}
	}
}
