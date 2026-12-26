package lana

import (
	"log/slog"
	"path/filepath"

	"github.com/ridhomujizat/lana-harness/internal/devices"
)

func (rt *Runtime) ensureOrchestrationIdentity() {
	if rt.home == "" || rt.orchestration.LocalDeviceID() != "local" {
		return
	}
	store, err := devices.OpenPersistentStore(filepath.Join(rt.home, "devices.json"))
	if err != nil {
		slog.Warn("orchestration: cannot load local device identity", "error", err)
		return
	}
	rt.orchestration.SetPeerTransport(nil, store.SelfID())
}
