// Package usage reads the local usage history of coding agents (Claude Code,
// OMP, Antigravity, Command Code, DeepSeek Harness and Codex), keeps a folded
// index on disk, and aggregates it into the usage dashboard payload of
// API-USG-001 (spec 86).
//
// The package is pure data: a later layer wires Store.Scan into the daemon and
// Store.Dashboard into the HTTP API. It never reads the user's home directory
// unless the caller hands it roots from DefaultRoots.
package usage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Sources of a usage record (REQ-USG-001..004). SourceCodex is the ChatGPT
// subscription Codex CLI (REQ-WCX-006).
const (
	SourceClaude = "claude"
	SourceOMP    = "omp"
	SourceAgy    = "agy"
	SourceCmd    = "cmd"
	SourceDsh    = "dsh"
	SourceCodex  = "codex"
	SourceLana   = "lana"
	SourceProxy  = "proxy"
)

// Environment names an EnvFunc may return (REQ-USG-005).
const (
	EnvWorkbench = "workbench"
	EnvLana      = "lana"
	EnvTerminal  = "terminal"
)

const (
	claudeDirName      = ".claude"
	ompDirName         = ".omp"
	geminiDirName      = ".gemini"
	commandCodeDirName = ".commandcode"
	dshDirName         = ".dsh"
	codexDirName       = ".codex"
)

// Row is the folded usage of one hour, session, project, model and speed.
// It is the unit stored in the index and aggregated by Dashboard.
type Row struct {
	Hour     int64  `json:"h"`   // unix ms, start of the UTC hour
	Source   string `json:"src"` // "claude" | "omp" | "agy" | "cmd" | "dsh" | "codex" | "lana" | "proxy"
	Session  string `json:"s"`   // agent session id
	Project  string `json:"p"`   // project name (base name of cwd)
	Model    string `json:"m"`   // model id
	Fast     bool   `json:"f,omitempty"`
	LanaHome bool   `json:"l,omitempty"` // agy DB or Codex account under a Lana home

	Calls int64 `json:"n"`

	Input        int64 `json:"i"`
	CacheRead    int64 `json:"cr"`
	CacheWrite5m int64 `json:"cw5"`
	CacheWrite1h int64 `json:"cw1"`
	Output       int64 `json:"o"`
	Reasoning    int64 `json:"r"`

	CostUSD  float64 `json:"c"`           // priced part only
	Unpriced int64   `json:"u,omitempty"` // tokens with no price
	// CostGiven marks a cost copied from the source's own record instead of
	// priced from the table, so cost_by_type cannot split it.
	CostGiven bool `json:"cg,omitempty"`
	// Priced marks a cost priced from the built-in table, not given by the
	// source or the router.
	Priced bool `json:"pr,omitempty"`
}

// Tokens is every token of the row: input, cache read, cache write, output
// and reasoning.
func (r Row) Tokens() int64 {
	return r.Input + r.CacheRead + r.CacheWrite5m + r.CacheWrite1h + r.Output + r.Reasoning
}

// AgyRoot is one Antigravity conversations directory. Lana is true for a
// database below a Lana Antigravity account home.
type AgyRoot struct {
	Dir  string
	Lana bool
}

// CodexRoot is one Codex home (a CODEX_HOME). Lana is true for a named account
// below <lana home>/codex (REQ-WCX-006).
type CodexRoot struct {
	Dir  string
	Lana bool
}

// Roots are the history directories a scan walks. A missing directory is
// skipped silently.
type Roots struct {
	Claude []string
	OMP    []string
	Agy    []AgyRoot
	Cmd    []string
	Dsh    []string
	Codex  []CodexRoot
}

// DefaultRoots returns the history directories of this Mac:
// ~/.claude/projects, ~/.omp/agent/sessions, the three ~/.gemini Antigravity
// conversation directories, ~/.commandcode/projects, ~/.dsh/sessions,
// $CODEX_HOME else ~/.codex, and the same three Antigravity directories below
// every <lanaHome>/antigravity/<account>/.gemini plus every Codex account below
// <lanaHome>/codex (REQ-WCX-006).
func DefaultRoots(userHome, lanaHome string) Roots {
	gemini := filepath.Join(userHome, geminiDirName)
	roots := Roots{
		Claude: []string{filepath.Join(userHome, claudeDirName, "projects")},
		OMP:    []string{filepath.Join(userHome, ompDirName, "agent", "sessions")},
		Cmd:    []string{filepath.Join(userHome, commandCodeDirName, "projects")},
		Dsh:    []string{filepath.Join(userHome, dshDirName, "sessions")},
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(userHome, codexDirName)
	}
	roots.Codex = append(roots.Codex, CodexRoot{Dir: codexHome})
	addAgy := func(base string, lana bool) {
		roots.Agy = append(roots.Agy,
			AgyRoot{Dir: filepath.Join(base, "antigravity-cli", "conversations"), Lana: lana},
			AgyRoot{Dir: filepath.Join(base, "antigravity-acp", "conversations"), Lana: lana},
			AgyRoot{Dir: filepath.Join(base, "antigravity", "conversations"), Lana: lana},
		)
	}
	addAgy(gemini, false)
	if lanaHome != "" {
		matches, err := filepath.Glob(filepath.Join(lanaHome, "antigravity", "*", geminiDirName))
		if err == nil {
			sort.Strings(matches)
			for _, match := range matches {
				addAgy(match, true)
			}
		}
		accounts, err := filepath.Glob(filepath.Join(lanaHome, "codex", "*"))
		if err == nil {
			sort.Strings(accounts)
			for _, account := range accounts {
				roots.Codex = append(roots.Codex, CodexRoot{Dir: account, Lana: true})
			}
		}
	}
	return roots
}

// Progress is the scan block of API-USG-001.
type Progress struct {
	Running    bool  `json:"running"`
	FilesDone  int   `json:"files_done"`
	FilesTotal int   `json:"files_total"`
	FinishedAt int64 `json:"finished_at"`
}

// Query selects a dashboard view. Range, Env and Source are the request
// parameters; From and To are the first and last day (YYYY-MM-DD) of a custom
// range (REQ-USG-017); Now and Loc make the buckets deterministic in tests.
type Query struct {
	Range  string
	From   string
	To     string
	Env    string
	Source string
	Now    time.Time
	Loc    *time.Location
}

// RangeCustom is the range name of a first-to-last-day window (REQ-USG-017).
const RangeCustom = "custom"

// dayLayout is the date format of a custom range's From and To.
const dayLayout = "2006-01-02"

// ValidRange reports whether r is one of the dashboard ranges: a preset or
// "custom".
func ValidRange(r string) bool {
	switch r {
	case "24h", "7d", "30d", "90d", RangeCustom:
		return true
	}
	return false
}

// ParseDays parses a custom range's first and last day in loc. Both days are
// included. It fails for a malformed date, a last day before the first, or a
// span over 400 days, the index's retention (REQ-USG-017, REQ-USG-007).
func ParseDays(from, to string, loc *time.Location) (first, last time.Time, err error) {
	if loc == nil {
		loc = time.Local
	}
	first, err = time.ParseInLocation(dayLayout, from, loc)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("from must be a date YYYY-MM-DD")
	}
	last, err = time.ParseInLocation(dayLayout, to, loc)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("to must be a date YYYY-MM-DD")
	}
	if last.Before(first) {
		return time.Time{}, time.Time{}, errors.New("to must not be before from")
	}
	if first.AddDate(0, 0, retentionDays-1).Before(last) {
		return time.Time{}, time.Time{}, fmt.Errorf("a range spans at most %d days", retentionDays)
	}
	return first, last, nil
}

// EnvFunc returns the environment of a row: "workbench", "lana" or
// "terminal". A nil EnvFunc treats every row as terminal.
type EnvFunc func(r Row) string

// Payload is the body of API-USG-001. Dashboard fills everything except Scan
// and Now, which the caller owns.
type Payload struct {
	Range        string        `json:"range"`
	Env          string        `json:"env"`
	Source       string        `json:"source"`
	From         int64         `json:"from"`
	To           int64         `json:"to"`
	BucketMS     int64         `json:"bucket_ms"`
	Scan         Progress      `json:"scan"`
	Now          NowStats      `json:"now"`
	Totals       Totals        `json:"totals"`
	CostByType   CostByType    `json:"cost_by_type"`
	Sources      []SourceStat  `json:"sources"`
	Environments []EnvStat     `json:"environments"`
	Series       []SeriesPoint `json:"series"`
	ByModel      []ModelStat   `json:"by_model"`
	ByProject    []ProjectStat `json:"by_project"`
	ByDay        []DayStat     `json:"by_day"`
}

// NowStats is the "Right now" line the caller fills from the live sessions.
type NowStats struct {
	SessionsRunning      int64 `json:"sessions_running"`
	SessionsWaitingInput int64 `json:"sessions_waiting_input"`
}

// Totals are the headline numbers of the selected window.
type Totals struct {
	CostUSD          float64 `json:"cost_usd"`
	CostPartial      bool    `json:"cost_partial"`
	UnpricedTokens   int64   `json:"unpriced_tokens"`
	Sessions         int64   `json:"sessions"`
	Tokens           int64   `json:"tokens"`
	InputTokens      int64   `json:"input_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	CacheSavingsUSD  float64 `json:"cache_savings_usd"`
	FastCostUSD      float64 `json:"fast_cost_usd"`
}

// CostByType splits the cost by the kind of token it paid for.
type CostByType struct {
	Input      float64 `json:"input"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	Output     float64 `json:"output"`
	Other      float64 `json:"other"`
}

// SourceStat is one row of the per-source summary.
type SourceStat struct {
	Source       string  `json:"source"`
	Sessions     int64   `json:"sessions"`
	CostUSD      float64 `json:"cost_usd"`
	Tokens       int64   `json:"tokens"`
	CachedTokens int64   `json:"cached_tokens"` // cache read + cache writes
	FirstAt      int64   `json:"first_at"`
}

// EnvStat is one row of the per-environment summary.
type EnvStat struct {
	Env      string  `json:"env"`
	Sessions int64   `json:"sessions"`
	CostUSD  float64 `json:"cost_usd"`
	Tokens   int64   `json:"tokens"`
}

// SeriesPoint is one bucket of the stacked chart. Sources holds only the
// sources with rows in the bucket.
type SeriesPoint struct {
	Start   int64                  `json:"start"`
	Sources map[string]SeriesValue `json:"sources"`
}

// SeriesValue is one source's amount in a series bucket.
type SeriesValue struct {
	CostUSD float64 `json:"cost_usd"`
	Tokens  int64   `json:"tokens"`
}

// ModelStat is one row of the by-model table.
type ModelStat struct {
	Model    string  `json:"model"`
	Source   string  `json:"source"`
	CostUSD  float64 `json:"cost_usd"`
	Tokens   int64   `json:"tokens"`
	Sessions int64   `json:"sessions"`
}

// ProjectStat is one row of the by-project table.
type ProjectStat struct {
	Project  string  `json:"project"`
	Source   string  `json:"source"`
	CostUSD  float64 `json:"cost_usd"`
	Tokens   int64   `json:"tokens"`
	Sessions int64   `json:"sessions"`
}

// DayStat is one row of the by-day table.
type DayStat struct {
	Start    int64   `json:"start"`
	CostUSD  float64 `json:"cost_usd"`
	Tokens   int64   `json:"tokens"`
	Sessions int64   `json:"sessions"`
}
