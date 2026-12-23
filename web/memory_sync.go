package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// Spec 97: shared memory between linked laptops.

const (
	peerMemoryPrefix = "/v1/peer/memory/"
	// peerMemoryLimit leaves room for one batch in the worst JSON escaping.
	peerMemoryLimit = 32 << 20
)

func isPeerMemoryPath(path string) bool { return strings.HasPrefix(path, peerMemoryPrefix) }

// memoryTransport sends the sync messages over the paired connection.
type memoryTransport struct {
	store  *devices.Store
	client *devices.Client
}

// NewMemorySync makes the sync service for the laptops in store.
func NewMemorySync(home string, store *devices.Store, client *devices.Client) *sharedmemory.SyncService {
	return sharedmemory.NewSyncService(home,
		func() sharedmemory.Device { return sharedmemory.Device{ID: store.SelfID(), Name: store.Name()} },
		func() []sharedmemory.Device {
			var out []sharedmemory.Device
			for _, p := range store.Peers() {
				out = append(out, sharedmemory.Device{ID: p.ID, Name: p.Name})
			}
			return out
		},
		memoryTransport{store, client})
}

func (t memoryTransport) call(ctx context.Context, id, step string, timeout time.Duration, in, out any) error {
	peer, ok := t.store.FindByID(id)
	if !ok {
		return errors.New("the laptop is no longer linked")
	}
	err := t.client.Memory(ctx, peer, step, timeout, in, out)
	var answer *devices.APIError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, devices.ErrLaptopOffline):
		return sharedmemory.ErrDeviceOffline
	case errors.Is(err, devices.ErrPeerUnknown):
		return errors.New("it unlinked this laptop")
	case !errors.As(err, &answer):
		return err
	}
	switch answer.Code {
	case "memory_protocol":
		return sharedmemory.ErrSyncProtocol
	case "sync_off":
		return sharedmemory.ErrSyncOff
	case "project_absent":
		return sharedmemory.ErrProjectAbsent
	}
	if answer.Status == http.StatusNotFound || answer.Status == http.StatusMethodNotAllowed {
		return sharedmemory.ErrDeviceTooOld
	}
	return err
}

func (t memoryTransport) Check(ctx context.Context, id string, in sharedmemory.CheckRequest) (out sharedmemory.CheckResponse, err error) {
	return out, t.call(ctx, id, "check", devices.ControlTimeout, in, &out)
}

func (t memoryTransport) Exchange(ctx context.Context, id string, in sharedmemory.ExchangeRequest) (out sharedmemory.ExchangeResponse, err error) {
	return out, t.call(ctx, id, "exchange", time.Minute, in, &out)
}

// peerMemory answers one sync message. Unknown fields are allowed: the protocol
// number says whether the other laptop can be understood.
func peerMemory[In, Out any](s *Server, w http.ResponseWriter, r *http.Request, answer func(*sharedmemory.SyncService, sharedmemory.Device, In) (Out, error)) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Memory == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "memory_unavailable", "memory sync is not running")
		return
	}
	var in In
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, peerMemoryLimit)).Decode(&in); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "request body must be a JSON object")
		return
	}
	p, _ := peerFromContext(r.Context())
	out, err := answer(rt.Memory, sharedmemory.Device{ID: p.ID, Name: p.Name}, in)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out)
	case errors.Is(err, sharedmemory.ErrSyncProtocol):
		writeAPIError(w, http.StatusConflict, "memory_protocol", err.Error())
	case errors.Is(err, sharedmemory.ErrSyncOff):
		writeAPIError(w, http.StatusConflict, "sync_off", err.Error())
	case errors.Is(err, sharedmemory.ErrProjectAbsent):
		writeAPIError(w, http.StatusNotFound, "project_absent", err.Error())
	default:
		s.logger.Error("web: memory sync", "peer", p.ID, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Lana could not sync shared memory on this laptop.")
	}
}

func (s *Server) handlePeerMemoryCheck(w http.ResponseWriter, r *http.Request) {
	peerMemory(s, w, r, (*sharedmemory.SyncService).Check)
}

func (s *Server) handlePeerMemoryExchange(w http.ResponseWriter, r *http.Request) {
	peerMemory(s, w, r, (*sharedmemory.SyncService).Exchange)
}

func (s *Server) registerMemorySyncRoutes() {
	own := func(pattern string, next func(http.ResponseWriter, *http.Request, *sharedmemory.SyncService)) {
		s.Handle(pattern, s.refuseRemote(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			rt := s.devicesRuntime()
			if rt == nil || rt.Memory == nil {
				writeAPIError(w, http.StatusServiceUnavailable, "memory_unavailable", "Memory sync is not running.")
				return
			}
			next(w, r, rt.Memory)
		})))
	}
	own("GET /v1/memory/sync", s.memorySync)
	own("PUT /v1/memory/sync", s.setMemorySync)
	own("POST /v1/memory/sync/now", func(w http.ResponseWriter, _ *http.Request, v *sharedmemory.SyncService) {
		v.Wake()
		writeJSON(w, http.StatusAccepted, map[string]any{})
	})
	own("GET /v1/memory/sync/conflict", s.memoryConflict)
	own("POST /v1/memory/sync/resolve", s.resolveMemoryConflict)
}

func (s *Server) memorySyncError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sharedmemory.ErrUnbound):
		writeAPIError(w, http.StatusNotFound, "not_found", "Project unavailable.")
	case errors.Is(err, sharedmemory.ErrStale):
		writeAPIError(w, http.StatusConflict, "conflict", "The note changed. Read the versions again.")
	default:
		s.logger.Error("web: memory sync", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "Could not read the state of memory sync.")
	}
}

func (s *Server) memorySync(w http.ResponseWriter, _ *http.Request, v *sharedmemory.SyncService) {
	out, err := v.Overview()
	if err != nil {
		s.memorySyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setMemorySync(w http.ResponseWriter, r *http.Request, v *sharedmemory.SyncService) {
	var in struct {
		Enabled *bool  `json:"enabled"`
		Project string `json:"project"`
		Sync    *bool  `json:"sync"`
	}
	if !decodeJSONObject(w, r, 2048, &in) {
		return
	}
	if (in.Project == "") != (in.Sync == nil) || in.Enabled == nil && in.Sync == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Set enabled, or project with sync.")
		return
	}
	var err error
	if in.Sync != nil {
		err = sharedmemory.SetSync(v.Home, in.Project, *in.Sync)
	}
	if err == nil && in.Enabled != nil {
		err = sharedmemory.SetSync(v.Home, "", *in.Enabled)
	}
	if err != nil {
		s.memorySyncError(w, err)
		return
	}
	v.Wake()
	s.memorySync(w, r, v)
}

func (s *Server) memoryConflict(w http.ResponseWriter, r *http.Request, v *sharedmemory.SyncService) {
	q := r.URL.Query()
	versions, err := sharedmemory.ReadConflict(v.Home, q.Get("project"), q.Get("id"))
	if err != nil {
		s.memorySyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (s *Server) resolveMemoryConflict(w http.ResponseWriter, r *http.Request, v *sharedmemory.SyncService) {
	var in struct {
		Project string   `json:"project"`
		ID      string   `json:"id"`
		Keep    string   `json:"keep"`
		Seen    []string `json:"seen"`
	}
	if !decodeJSONObject(w, r, 16<<10, &in) {
		return
	}
	if err := sharedmemory.ResolveConflict(v.Home, in.Project, in.ID, in.Keep, in.Seen, v.Self()); err != nil {
		s.memorySyncError(w, err)
		return
	}
	v.Wake()
	writeJSON(w, http.StatusOK, map[string]any{})
}
