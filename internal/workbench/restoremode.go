package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Restore modes of spec 89 REQ-WLR-001: how a restored agent pane is brought
// back after a core restart.
const (
	// RestoreOpen brings an agent pane back as its login shell and types the
	// resume line on its first attach.
	RestoreOpen = "open"
	// RestoreStartup types the resume line at restore (spec 60 behaviour).
	RestoreStartup = "startup"
	// RestoreOff brings the pane back as its login shell and types nothing.
	RestoreOff = "off"
)

// RestoreModePath returns the path of the restore mode file inside a Lana home.
func RestoreModePath(home string) string { return filepath.Join(Dir(home), "restore.json") }

// ValidRestoreMode reports whether m names a restore mode.
func ValidRestoreMode(m string) bool {
	switch m {
	case RestoreOpen, RestoreStartup, RestoreOff:
		return true
	}
	return false
}

// restoreConfig is the shape of restore.json (spec 89 REQ-WLR-001).
type restoreConfig struct {
	Agents string `json:"agents"`
}

// readRestoreMode reads the restore mode once at restore (spec 89
// REQ-WLR-001, REQ-WLR-002). A missing file, bad JSON or an unknown value means
// open.
func readRestoreMode(home string) string {
	data, err := os.ReadFile(RestoreModePath(home))
	if err != nil {
		return RestoreOpen
	}
	var cfg restoreConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return RestoreOpen
	}
	if !ValidRestoreMode(cfg.Agents) {
		return RestoreOpen
	}
	return cfg.Agents
}
