package tools

import (
	"strings"
	"sync"
)

var nativeEvidenceDirs sync.Map

// BindEvidenceDir scopes shell assignments to a single native session.
func BindEvidenceDir(session, dir string) func() {
	if dir == "" {
		return func() {}
	}
	nativeEvidenceDirs.Store(session, dir)
	return func() { nativeEvidenceDirs.Delete(session) }
}
func evidenceCommand(session, command string) string {
	dir, ok := nativeEvidenceDirs.Load(session)
	if !ok {
		return command
	}
	return "export LANA_EVIDENCE_DIR='" + strings.ReplaceAll(dir.(string), "'", "'\\''") + "'\n" + command
}
