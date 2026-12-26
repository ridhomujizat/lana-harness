package orchestration

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// ResourceSnapshot captures real device CPU load and available RAM.
type ResourceSnapshot struct {
	CPULoadRatio float64 `json:"cpu_load_ratio"` // normalized 0.0..1.0+ (loadavg / NumCPU)
	AvailRAMMB   int64   `json:"avail_ram_mb"`
	CPUs         int     `json:"cpus"`
}

// ResourceSampler supplies current device CPU/RAM usage. Production uses
// OSResourceSampler; tests may inject a deterministic sampler.
type ResourceSampler interface {
	Sample() ResourceSnapshot
}

// OSResourceSampler reads real host CPU load and available RAM.
type OSResourceSampler struct{}

func (OSResourceSampler) Sample() ResourceSnapshot {
	cpus := runtime.NumCPU()
	if cpus < 1 {
		cpus = 1
	}
	load := readLoadAvg1()
	avail := readAvailableRAMMB()
	return ResourceSnapshot{
		CPULoadRatio: load / float64(cpus),
		AvailRAMMB:   avail,
		CPUs:         cpus,
	}
}

func readLoadAvg1() float64 {
	// Linux /proc/loadavg first.
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				return v
			}
		}
	}
	// macOS/BSD sysctl vm.loadavg (struct loadavg { uint32 ldavg[3]; long fscale; }).
	if runtime.GOOS == "darwin" {
		if raw, err := syscall.Sysctl("vm.loadavg"); err == nil && len(raw) >= 16 {
			b := []byte(raw)
			ld0 := *(*uint32)(unsafe.Pointer(&b[0]))
			var fscale uint64 = 2048
			if len(b) >= 24 {
				if fs := *(*uint64)(unsafe.Pointer(&b[16])); fs > 0 {
					fscale = fs
				}
			}
			return float64(ld0) / float64(fscale)
		}
	}
	return 0.0
}

func readAvailableRAMMB() int64 {
	// Linux /proc/meminfo.
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemAvailable:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
						return kb / 1024
					}
				}
			}
		}
	}
	// macOS hw.memsize fallback (conservative 40% available estimate if vm_stat unavailable).
	if runtime.GOOS == "darwin" {
		if raw, err := syscall.Sysctl("hw.memsize"); err == nil && len(raw) >= 8 {
			b := []byte(raw)
			totalBytes := *(*uint64)(unsafe.Pointer(&b[0]))
			if totalBytes > 0 {
				return int64(totalBytes/(1024*1024)) * 40 / 100
			}
		}
	}
	return 4096
}

// AdmissionLease represents an active compute reservation for a running attempt.
type AdmissionLease struct {
	Key           string
	ScopeKey      string
	TaskID        string
	NodeID        string
	Role          string
	WorkspaceKey  string
	WritePaths    []string
	IsCoordinator bool
	IdleWaiting   bool
}

// ResourceAdmission enforces device-wide and per-scope concurrency limits,
// CPU/RAM hysteresis watermarks, fair scheduling across projects & Workbench
// spaces, 1-slot coordinator deadlock avoidance, write-conflict serialization,
// and live cap reduction without killing running attempts (REQ-OR-17, AC-OR-04).
type ResourceAdmission struct {
	mu               sync.Mutex
	sampler          ResourceSampler
	deviceLimits     ResourceLimits
	scopeLimits      map[string]ResourceLimits
	active           map[string]*AdmissionLease
	pausedByPressure bool
	rrOrder          []string
	rrCursor         int
}

// NewResourceAdmission creates an admission controller with device-derived defaults.
func NewResourceAdmission(sampler ResourceSampler) *ResourceAdmission {
	if sampler == nil {
		sampler = OSResourceSampler{}
	}
	snap := sampler.Sample()
	return &ResourceAdmission{
		sampler:      sampler,
		deviceLimits: DefaultResourceLimits(snap.CPUs),
		scopeLimits:  map[string]ResourceLimits{},
		active:       map[string]*AdmissionLease{},
	}
}

// SetSampler replaces the resource sampler (tests).
func (r *ResourceAdmission) SetSampler(s ResourceSampler) {
	r.mu.Lock()
	if s != nil {
		r.sampler = s
	}
	r.mu.Unlock()
}

// SetDeviceLimits updates device-wide concurrency and pressure watermarks.
// Lowering limits stops new admissions until usage fits while keeping existing
// running leases intact (REQ-OR-17).
func (r *ResourceAdmission) SetDeviceLimits(limits ResourceLimits) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limits.MaxDeviceConcurrent > 0 {
		r.deviceLimits.MaxDeviceConcurrent = limits.MaxDeviceConcurrent
	}
	if limits.MaxScopeConcurrent > 0 {
		r.deviceLimits.MaxScopeConcurrent = limits.MaxScopeConcurrent
	}
	if limits.CPUHighWatermark > 0 {
		r.deviceLimits.CPUHighWatermark = limits.CPUHighWatermark
	}
	if limits.CPULowWatermark > 0 {
		r.deviceLimits.CPULowWatermark = limits.CPULowWatermark
	}
	if limits.MinAvailRAMMB > 0 {
		r.deviceLimits.MinAvailRAMMB = limits.MinAvailRAMMB
	}
	if limits.ResumeAvailRAMMB > 0 {
		r.deviceLimits.ResumeAvailRAMMB = limits.ResumeAvailRAMMB
	}
}

// DeviceLimits returns the current device-wide limits.
func (r *ResourceAdmission) DeviceLimits() ResourceLimits {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deviceLimits
}

// SetScopeLimits sets concurrency limits for a specific project or Workbench space.
func (r *ResourceAdmission) SetScopeLimits(scopeKey string, limits ResourceLimits) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scopeLimits[scopeKey] = limits
}

// ActiveCounts returns current non-idle active slot counts (device total and per scope).
func (r *ResourceAdmission) ActiveCounts(scopeKey string) (deviceActive, scopeActive int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeCountsLocked(scopeKey)
}

func (r *ResourceAdmission) activeCountsLocked(scopeKey string) (deviceActive, scopeActive int) {
	for _, lease := range r.active {
		if lease.IdleWaiting {
			continue
		}
		deviceActive++
		if lease.ScopeKey == scopeKey {
			scopeActive++
		}
	}
	return deviceActive, scopeActive
}

// TryAdmit attempts to reserve a compute slot for req. Returns (true, "") on
// admission, or (false, reason) with a user-facing queue reason.
func (r *ResourceAdmission) TryAdmit(lease AdmissionLease) (bool, string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.active[lease.Key]; exists {
		return true, ""
	}

	// 1. Check CPU/RAM pressure with hysteresis (high/low watermarks).
	snap := r.sampler.Sample()
	devLim := r.deviceLimits
	highCPU := devLim.CPUHighWatermark
	if highCPU <= 0 {
		highCPU = 0.85
	}
	lowCPU := devLim.CPULowWatermark
	if lowCPU <= 0 || lowCPU > highCPU {
		lowCPU = highCPU * 0.75
	}
	minRAM := devLim.MinAvailRAMMB
	if minRAM <= 0 {
		minRAM = 512
	}
	resumeRAM := devLim.ResumeAvailRAMMB
	if resumeRAM < minRAM {
		resumeRAM = minRAM + 256
	}

	if r.pausedByPressure {
		if snap.CPULoadRatio <= lowCPU && snap.AvailRAMMB >= resumeRAM {
			r.pausedByPressure = false
		} else {
			return false, fmt.Sprintf("queued: waiting for device pressure to recover (cpu %.0f%%, ram %d MB)", snap.CPULoadRatio*100, snap.AvailRAMMB)
		}
	} else {
		if snap.CPULoadRatio >= highCPU {
			r.pausedByPressure = true
			return false, fmt.Sprintf("queued: CPU load %.0f%% exceeds threshold %.0f%%", snap.CPULoadRatio*100, highCPU*100)
		}
		if snap.AvailRAMMB > 0 && snap.AvailRAMMB < minRAM {
			r.pausedByPressure = true
			return false, fmt.Sprintf("queued: available RAM %d MB below minimum %d MB", snap.AvailRAMMB, minRAM)
		}
	}

	// 2. Check conflicting non-isolated writes on the same workspace (REQ-OR-15, REQ-OR-17).
	if lease.WorkspaceKey != "" {
		for _, cur := range r.active {
			if cur.IdleWaiting || cur.WorkspaceKey != lease.WorkspaceKey {
				continue
			}
			if pathsOverlap(cur.WritePaths, lease.WritePaths) {
				return false, fmt.Sprintf("queued: waiting for conflicting write on workspace by %s", cur.NodeID)
			}
		}
	}

	// 3. Enforce device-wide and per-scope concurrency limits.
	deviceActive, scopeActive := r.activeCountsLocked(lease.ScopeKey)
	devCap := devLim.MaxDeviceConcurrent
	if devCap <= 0 {
		devCap = 2
	}
	scopeCap := devLim.MaxScopeConcurrent
	if sl, ok := r.scopeLimits[lease.ScopeKey]; ok && sl.MaxScopeConcurrent > 0 {
		scopeCap = sl.MaxScopeConcurrent
	}
	if scopeCap <= 0 {
		scopeCap = devCap
	}

	// Prevent coordinator deadlock on a 1-slot device: if a coordinator is
	// reserving the last slot while waiting on children, release coordinator
	// idle slots automatically (handled via SetIdleWaiting), and never let a
	// coordinator take the sole remaining slot when a child task needs it.
	if lease.IsCoordinator && devCap == 1 && deviceActive >= 1 {
		return false, "queued: device slot busy with active worker"
	}

	if deviceActive >= devCap {
		return false, fmt.Sprintf("queued: device concurrency limit reached (%d/%d)", deviceActive, devCap)
	}
	if scopeActive >= scopeCap {
		return false, fmt.Sprintf("queued: scope concurrency limit reached (%d/%d)", scopeActive, scopeCap)
	}

	copyLease := lease
	r.active[lease.Key] = &copyLease
	r.recordScopeOrderLocked(lease.ScopeKey)
	return true, ""
}

// SetIdleWaiting releases or reclaims compute slot accounting for an attempt
// waiting on human input or a coordinator waiting on child nodes (REQ-OR-17).
func (r *ResourceAdmission) SetIdleWaiting(key string, idle bool) {
	r.mu.Lock()
	if l, ok := r.active[key]; ok {
		l.IdleWaiting = idle
	}
	r.mu.Unlock()
}

// Release frees an attempt's compute lease.
func (r *ResourceAdmission) Release(key string) {
	r.mu.Lock()
	delete(r.active, key)
	r.mu.Unlock()
}

// FairOrderScopes orders candidate scope keys using round-robin fairness so one
// busy project or Workbench space cannot starve others (REQ-OR-17, AC-OR-04).
func (r *ResourceAdmission) FairOrderScopes(scopes []string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(scopes) <= 1 {
		return scopes
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if !seen[s] {
			seen[s] = true
			unique = append(unique, s)
			r.recordScopeOrderLocked(s)
		}
	}
	if len(r.rrOrder) == 0 {
		return unique
	}
	out := make([]string, 0, len(unique))
	n := len(r.rrOrder)
	start := r.rrCursor % n
	for i := 0; i < n; i++ {
		sc := r.rrOrder[(start+i)%n]
		if seen[sc] {
			out = append(out, sc)
		}
	}
	r.rrCursor = (start + 1) % n
	return out
}

func (r *ResourceAdmission) recordScopeOrderLocked(scopeKey string) {
	for _, existing := range r.rrOrder {
		if existing == scopeKey {
			return
		}
	}
	r.rrOrder = append(r.rrOrder, scopeKey)
}

func pathsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, pa := range a {
		pa = strings.TrimSuffix(strings.TrimSpace(pa), "/")
		if pa == "" || pa == "*" || pa == "." {
			return true
		}
		for _, pb := range b {
			pb = strings.TrimSuffix(strings.TrimSpace(pb), "/")
			if pb == "" || pb == "*" || pb == "." {
				return true
			}
			if pa == pb || strings.HasPrefix(pa, pb+"/") || strings.HasPrefix(pb, pa+"/") {
				return true
			}
		}
	}
	return false
}

// CheckBudget evaluates task usage against configured hard budgets (REQ-OR-17, AC-OR-04).
// A hard budget requires enforceable accounting; unknown usage cannot silently
// bypass a hard budget check.
func CheckBudget(task Task, limits ResourceLimits) (exceeded bool, reason string) {
	var totalTokens int64
	var totalCost float64
	hasUnknownUsage := false
	for _, att := range task.Attempts {
		if att.Usage.Unknown {
			hasUnknownUsage = true
		}
		totalTokens += att.Usage.InputTokens + att.Usage.OutputTokens
		if att.Usage.CostUSD != nil {
			totalCost += *att.Usage.CostUSD
		}
	}
	if limits.MaxTokens > 0 && totalTokens >= limits.MaxTokens {
		return true, fmt.Sprintf("token budget exhausted (%d / %d tokens)", totalTokens, limits.MaxTokens)
	}
	if limits.MaxCostUSD != nil && *limits.MaxCostUSD > 0 {
		if totalCost >= *limits.MaxCostUSD {
			return true, fmt.Sprintf("cost budget exhausted ($%.4f / $%.4f)", totalCost, *limits.MaxCostUSD)
		}
		if limits.HardBudget && hasUnknownUsage && len(task.Attempts) > 0 {
			return true, "hard cost budget enabled but executor usage accounting is unavailable"
		}
	}
	return false, ""
}
