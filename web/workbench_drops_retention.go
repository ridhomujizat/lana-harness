package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	// workbenchDropsKeepDaysDefault is how many days dropped files are kept
	// when drops.json is missing, unreadable, or invalid (REQ-WC-057a).
	workbenchDropsKeepDaysDefault = 30
	// defaultDropSweepDelay is the first workbench drops sweep after Start.
	defaultDropSweepDelay = time.Minute
	// defaultDropSweepInterval is the gap between two workbench drops sweeps.
	defaultDropSweepInterval = 24 * time.Hour
	// workbenchDropStampLayout is the upload timestamp newWorkbenchDropDir
	// writes into each drop directory name.
	workbenchDropStampLayout = "20060102-150405"
)

// workbenchDropDirPattern matches the directory name newWorkbenchDropDir
// builds: the upload timestamp and a 6-hex suffix.
var workbenchDropDirPattern = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}$`)

// workbenchDropsRetentionResponse is the GET and PUT answer of the drops
// retention setting.
type workbenchDropsRetentionResponse struct {
	KeepDays int `json:"keep_days"`
}

// registerWorkbenchDropsRetentionRoutes registers the drops retention routes
// of REQ-WC-057a. They go through Handle, so the host, origin, cookie and CSRF
// checks apply like the other /v1/workbench routes.
func (s *Server) registerWorkbenchDropsRetentionRoutes() {
	s.Handle("GET /v1/workbench/drops/retention", http.HandlerFunc(s.handleDropsRetentionGet))
	s.Handle("PUT /v1/workbench/drops/retention", http.HandlerFunc(s.handleDropsRetentionPut))
}

// dropsRetentionPath is the drops retention file:
// <LANA_HOME>/workbench/drops.json.
func (s *Server) dropsRetentionPath() string {
	home := s.auditHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, "workbench", "drops.json")
}

// workbenchDropsDir is the directory browser drops are saved into:
// <LANA_HOME>/workbench/drops.
func (s *Server) workbenchDropsDir() string {
	home := s.auditHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, "workbench", "drops")
}

// dropsKeepDays reads the stored keep_days value (REQ-WC-057a). A missing or
// empty home, bad JSON, or an unknown value answers the default 30. Any other
// read error also answers 30 alongside the error.
func (s *Server) dropsKeepDays() (int, error) {
	path := s.dropsRetentionPath()
	if path == "" {
		return workbenchDropsKeepDaysDefault, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return workbenchDropsKeepDaysDefault, nil
	}
	if err != nil {
		return workbenchDropsKeepDaysDefault, err
	}
	var doc struct {
		KeepDays *int `json:"keep_days"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return workbenchDropsKeepDaysDefault, nil
	}
	if doc.KeepDays == nil || !validDropsKeepDays(*doc.KeepDays) {
		return workbenchDropsKeepDaysDefault, nil
	}
	return *doc.KeepDays, nil
}

// validDropsKeepDays reports whether days is one of the retention choices.
func validDropsKeepDays(days int) bool {
	switch days {
	case 0, 7, 30, 90:
		return true
	}
	return false
}

// saveDropsKeepDays writes keep_days to drops.json.
func (s *Server) saveDropsKeepDays(days int) error {
	path := s.dropsRetentionPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(workbenchDropsRetentionResponse{KeepDays: days})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// handleDropsRetentionGet answers GET /v1/workbench/drops/retention
// (REQ-WC-057a). A missing file, bad JSON or an unknown value answers 30.
func (s *Server) handleDropsRetentionGet(w http.ResponseWriter, r *http.Request) {
	days, err := s.dropsKeepDays()
	if err != nil {
		s.logger.Warn("web: read workbench drops retention", "error", err)
	}
	writeJSON(w, http.StatusOK, workbenchDropsRetentionResponse{KeepDays: days})
}

// handleDropsRetentionPut answers PUT /v1/workbench/drops/retention
// (REQ-WC-057a). It validates keep_days and saves it. Any value other than 7,
// 30, 90 or 0 is a 400 "bad_request". A changed value also sweeps right away.
func (s *Server) handleDropsRetentionPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		KeepDays *int `json:"keep_days"`
	}
	if !decodeJSONObject(w, r, agentHookBodyLimit, &body) {
		return
	}
	if body.KeepDays == nil || !validDropsKeepDays(*body.KeepDays) {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "keep_days must be 7, 30, 90 or 0")
		return
	}
	previous, err := s.dropsKeepDays()
	if err != nil {
		s.logger.Warn("web: read workbench drops retention", "error", err)
	}
	if err := s.saveDropsKeepDays(*body.KeepDays); err != nil {
		s.logger.Error("web: save workbench drops retention", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, workbenchDropsRetentionResponse{KeepDays: *body.KeepDays})
	if previous != *body.KeepDays {
		go func() {
			_ = s.sweepWorkbenchDrops()
		}()
	}
}

// sweepWorkbenchDrops removes drop directories older than keep_days
// (REQ-WC-057a). Only directories whose name matches the upload timestamp
// pattern are removed; files, symlinks and other names are left alone. A
// missing drops directory is not an error.
func (s *Server) sweepWorkbenchDrops() error {
	keepDays, err := s.dropsKeepDays()
	if err != nil {
		s.logger.Warn("web: read workbench drops retention", "error", err)
	}
	if keepDays == 0 {
		return nil
	}
	dropsDir := s.workbenchDropsDir()
	if dropsDir == "" {
		return nil
	}
	entries, err := os.ReadDir(dropsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.logger.Error("web: workbench drops sweep", "error", err)
		return err
	}
	cutoff := s.nowTime().Add(-time.Duration(keepDays) * 24 * time.Hour)
	removed := 0
	var freed int64
	for _, entry := range entries {
		name := entry.Name()
		if !workbenchDropDirPattern.MatchString(name) {
			continue
		}
		// ReadDir reports a symlink itself, never its target; skip links and
		// every non-directory entry.
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		stamp, err := time.ParseInLocation(workbenchDropStampLayout, name[:len(workbenchDropStampLayout)], time.Local)
		if err != nil {
			continue
		}
		if !stamp.Before(cutoff) {
			continue
		}
		path := filepath.Join(dropsDir, name)
		size, err := workbenchDropDirBytes(path)
		if err != nil {
			s.logger.Error("web: workbench drop size", "path", path, "error", err)
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			s.logger.Error("web: workbench drop remove", "path", path, "error", err)
			continue
		}
		removed++
		freed += size
	}
	if removed > 0 {
		s.logger.Info("web: workbench drops cleaned", "removed", removed, "bytes", freed)
	}
	return nil
}

// workbenchDropDirBytes sums the sizes of the files under root without
// following symlinks.
func workbenchDropDirBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// runDropSweep runs the drops sweep once after the initial delay and then
// every interval until ctx ends or the server stops (REQ-WC-057a).
func (s *Server) runDropSweep(ctx context.Context) {
	delay, interval := s.dropSweepSchedule()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-s.stopping():
		return
	case <-timer.C:
	}
	_ = s.sweepWorkbenchDrops()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			return
		case <-ticker.C:
			_ = s.sweepWorkbenchDrops()
		}
	}
}
