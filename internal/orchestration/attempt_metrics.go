package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AttemptMetrics contains only aggregate observations. No inputs, filenames,
// tool output, environment variables or model messages enter the snapshot.
type AttemptMetrics struct {
	WaitMS       int64      `json:"wait_ms,omitempty"`
	WaitRounds   int        `json:"wait_rounds,omitempty"`
	Turns        int        `json:"turns,omitempty"`
	Tools        int        `json:"tools,omitempty"`
	Reads        int        `json:"reads,omitempty"`
	UniqueReads  int        `json:"unique_reads,omitempty"`
	Edits        int        `json:"edits,omitempty"`
	Commands     int        `json:"commands,omitempty"`
	Repeats      int        `json:"repeated_reads,omitempty"`
	Files        int        `json:"files,omitempty"`
	Context      int64      `json:"context_tokens,omitempty"`
	ToolMS       int64      `json:"tool_ms,omitempty"`
	ModelMS      int64      `json:"estimated_model_ms,omitempty"`
	CheckMS      int64      `json:"check_ms,omitempty"`
	Checks       int        `json:"checks,omitempty"`
	Reused       int        `json:"reused_checks,omitempty"`
	Stalled      int        `json:"stalled_turns,omitempty"`
	LastProgress *time.Time `json:"last_progress_at,omitempty"`
	Phase        string     `json:"phase,omitempty"`
	Warning      string     `json:"warning,omitempty"`
}

const defaultProgressWindow = 15

type attemptMeter struct {
	waiting                   bool
	toolTime, waitTime        time.Duration
	mu                        sync.Mutex
	data                      AttemptMetrics
	started, active, finished time.Time
	pending                   int
	seen, paths               map[[32]byte]bool
	advanced                  bool
	window                    int
	intervened                bool
	interrupt, lead           bool
	baseline                  string
	fingerprint               func() string
	stop                      func(string)
}

func (s *Service) beginMeter(id string, window int) *attemptMeter {
	if window <= 0 {
		window = defaultProgressWindow
	}
	m := &attemptMeter{window: window, seen: make(map[[32]byte]bool), paths: make(map[[32]byte]bool)}
	s.meters.Store(id, m)
	return m
}

func (s *Service) observeAttempt(a *Attempt) {
	if v, ok := s.meters.Load(a.ID); ok {
		m := v.(*attemptMeter)
		snap := m.snapshot(time.Now())
		if len(a.ChangedFiles) > 0 && snap.Files == 0 {
			snap.Files = len(a.ChangedFiles)
		}
		if snap != (AttemptMetrics{}) {
			a.Metrics = &snap
		}
	}
}

func (m *attemptMeter) snapshot(now time.Time) AttemptMetrics {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.data
	if !m.finished.IsZero() {
		now = m.finished
	}
	if !m.active.IsZero() {
		d.ToolMS = (m.toolTime + now.Sub(m.active)).Milliseconds()
		if m.waiting {
			d.WaitMS = (m.waitTime + now.Sub(m.active)).Milliseconds()
		}
	}
	if !m.started.IsZero() && d.Tools > 0 {
		d.ModelMS = max(0, now.Sub(m.started).Milliseconds()-d.ToolMS)
	}
	return d
}

func (m *attemptMeter) start(now time.Time, stop func(string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started.IsZero() {
		m.started = now
	}
	m.stop = stop
	m.finished = time.Time{}
	m.data.Phase = "Working"
}

func (m *attemptMeter) endTools(now time.Time) {
	elapsed := now.Sub(m.active)
	m.toolTime += elapsed
	m.data.ToolMS = m.toolTime.Milliseconds()
	if m.waiting {
		m.waitTime += elapsed
		m.data.WaitMS = m.waitTime.Milliseconds()
		m.data.WaitRounds++
	}
}

func (m *attemptMeter) finish(now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active.IsZero() {
		m.endTools(now)
		m.active = time.Time{}
		m.pending = 0
	}
	m.finished = now
	m.data.Phase = ""
	m.stop = nil
}

func (m *attemptMeter) checking() func(bool) {
	if m == nil {
		return func(bool) {}
	}
	m.mu.Lock()
	m.data.Phase = "Verifying"
	m.mu.Unlock()
	start := time.Now()
	return func(reused bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.data.CheckMS += time.Since(start).Milliseconds()
		m.data.Checks++
		if reused {
			m.data.Reused++
		}
		m.data.Phase = ""
	}
}

func (m *attemptMeter) progress(now time.Time) {
	if m.intervened {
		return
	}
	m.data.LastProgress = &now
	m.data.Stalled = 0
	m.data.Warning = ""
	m.baseline = ""
}

func (m *attemptMeter) contextSize(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.mu.Lock()
	m.data.Context = n
	m.mu.Unlock()
}

// A turn is a batch of tool calls. Overlapping calls share a single timer.
// Never interrupt a tool in flight or infer a stall from elapsed time.
func (m *attemptMeter) tool(now time.Time, name string, input map[string]any) {
	if m == nil || name == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.intervened {
		return
	}
	if m.pending == 0 {
		m.active = now
		m.data.Turns++
		m.advanced = false
		m.waiting = true
	}
	m.pending++
	m.data.Tools++
	b, _ := json.Marshal(input)
	sig := sha256.Sum256(append([]byte(name+"\x00"), b...))
	repeated := m.seen[sig]
	if len(m.seen) >= 4096 {
		clear(m.seen)
	}
	m.seen[sig] = true
	// New searches, ranges, commands, and edits are legitimate exploration.
	if !repeated || len(input) == 0 {
		m.advanced = true
	}
	wait := false
	switch strings.ToLower(name) {
	case "shell_output", "shell_tasks", "manage_task", "wait", "write_stdin", "command_status", "wait_for_command":
		wait = true
	case "read_file", "read", "view_file":
		m.data.Reads++
		if repeated && len(input) > 0 {
			m.data.Repeats++
		}
		for _, key := range []string{"path", "Path", "file_path", "AbsolutePath", "TargetFile"} {
			if path, ok := input[key].(string); ok && path != "" {
				if len(m.paths) < 4096 {
					m.paths[sha256.Sum256([]byte(path))] = true
				}
				m.data.UniqueReads = len(m.paths)
				break
			}
		}
	case "edit", "write", "edit_file", "write_file", "apply_patch", "replace_file_content":
		m.data.Edits++
	case "bash", "shell_command", "run_command", "exec_command":
		m.data.Commands++
		for _, k := range []string{"cmd", "command", "CommandLine"} {
			if cmd, ok := input[k].(string); ok && (strings.Contains(cmd, "sleep ") || strings.Contains(cmd, "tail -f")) {
				wait = true
			}
		}
	}
	m.waiting = m.waiting && wait
	if m.waiting {
		m.data.Phase = "Waiting for tools"
	} else {
		m.data.Phase = "Using tools"
	}
}

func (m *attemptMeter) result(now time.Time, output string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == 0 {
		return
	}
	// A repeated query returning different results can still be productive.
	if output != "" {
		key := sha256.Sum256([]byte(output))
		if !m.seen[key] {
			m.advanced = true
			m.seen[key] = true
		}
	}
	m.pending--
	if m.pending != 0 {
		return
	}
	m.endTools(now)
	m.active = time.Time{}
	m.data.Phase = "Working"
	if m.waiting {
		m.data.Stalled = 0
		m.data.Warning = ""
		m.baseline = ""
		return
	}
	if m.advanced {
		m.progress(now)
		return
	}
	m.data.Stalled++
	if m.data.Stalled%m.window != 0 {
		return
	}
	if m.fingerprint != nil {
		round := m.data.Turns
		m.mu.Unlock()
		current := m.fingerprint()
		m.mu.Lock()
		if m.data.Turns != round || m.data.Stalled == 0 {
			return
		}
		if current == "" {
			m.baseline = ""
			return
		}
		if m.baseline == "" && m.data.Stalled > m.window {
			m.baseline = current
			return
		}
		if m.baseline != "" && current != m.baseline {
			m.progress(now)
			return
		}
		m.baseline = current
	}
	m.data.Warning = fmt.Sprintf("%d repeated tool rounds without new results", m.data.Stalled)
	if !m.interrupt || m.stop == nil || m.baseline == "" {
		return
	}
	if m.data.Stalled >= 3*m.window || m.lead && m.data.Stalled >= 2*m.window {
		m.intervened = true
		m.stop(m.data.Warning)
	}
}

// Check the actual worktree only at intervention thresholds. Unknown state
// disables intervention. Include edits to files already dirty and new files.
func (s *Service) workFingerprint(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := s.workspace.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall", "--no-renames")
	if err != nil {
		return ""
	}
	h := sha256.New()
	h.Write(out)
	if head := s.workspace.HeadSHA(ctx, dir); head != "" {
		h.Write([]byte(head))
	} else {
		return ""
	}
	for _, line := range parseNullSeparated(out) {
		if len(line) < 4 {
			return ""
		}
		st, err := os.Lstat(filepath.Join(dir, line[3:]))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return ""
		}
		_, _ = fmt.Fprintln(h, st.Size(), st.ModTime().UnixNano())
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
