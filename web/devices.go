package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/tailscale"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

const devicesConfigTableHeader = "[devices]"

// SetDevices attaches the multi-device runtime to the server.
func (s *Server) SetDevices(rt *DevicesRuntime) {
	s.mu.Lock()
	s.devicesRT = rt
	s.mu.Unlock()
}

func (s *Server) devicesRuntime() *DevicesRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devicesRT
}

// SetDevicesConfig updates the in-memory [devices] config.
func (s *Server) SetDevicesConfig(cfg core.DevicesConfig) {
	if cfg.LanPort <= 0 {
		cfg.LanPort = core.DefaultDevicesLanPort
	}
	s.mu.Lock()
	s.devicesCfg = cfg
	s.mu.Unlock()
}

func (s *Server) devicesConfig() core.DevicesConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.devicesCfg
	if cfg.LanPort <= 0 {
		cfg.LanPort = core.DefaultDevicesLanPort
	}
	return cfg
}

func (s *Server) registerDeviceRoutes() {
	s.Handle("GET /v1/devices", http.HandlerFunc(s.handleGetDevices))
	s.Handle("PUT /v1/devices/settings", s.refuseRemote(http.HandlerFunc(s.handlePutDeviceSettings)))
	s.Handle("GET /v1/devices/discover", http.HandlerFunc(s.handleDiscoverDevices))
	s.Handle("POST /v1/devices/link", http.HandlerFunc(s.handleStartDeviceLink))
	s.Handle("POST /v1/devices/link/{request_id}/code", http.HandlerFunc(s.handleSendDeviceLinkCode))
	s.Handle("DELETE /v1/devices/link/{request_id}", http.HandlerFunc(s.handleCancelDeviceLink))
	s.Handle("GET /v1/devices/pairing", http.HandlerFunc(s.handleGetDevicePairing))
	s.Handle("POST /v1/devices/pairing/{id}/decline", http.HandlerFunc(s.handleDeclineDevicePairing))
	s.Handle("GET /v1/devices/stream", http.HandlerFunc(s.handleDevicesStream))
	s.Handle("PUT /v1/devices/{id}", s.refuseRemote(http.HandlerFunc(s.handleUpdateDevice)))
	s.Handle("DELETE /v1/devices/{id}", s.refuseRemote(http.HandlerFunc(s.handleUnlinkDevice)))
	s.Handle("POST /v1/devices/{id}/copy-provider", http.HandlerFunc(s.handleCopyProvider))
	// Use a prefix handler so Go's ServeMux does not treat
	// /v1/devices/{id}/api/{path...} as ambiguous with
	// /v1/devices/link/{request_id}/code or /v1/devices/pairing/{id}/decline.
	s.Handle("/v1/devices/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/v1/devices/")
		id, after, ok := strings.Cut(rest, "/api/")
		if !ok || id == "" {
			http.NotFound(w, r)
			return
		}
		r.SetPathValue("id", id)
		r.SetPathValue("path", after)
		s.handleDeviceProxy(w, r)
	}))
}

func (s *Server) handleGetDevices(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	cfg := s.devicesConfig()
	tsHost, tsLogin, tsRunning, tsServing := s.ownTailscaleInfo(r.Context())
	selfID := ""
	selfName := ""
	peers := []devices.PeerState{}
	if rt != nil && rt.Store != nil {
		selfID = rt.Store.SelfID()
		selfName = rt.Store.Name()
	}
	if rt != nil && rt.Monitor != nil {
		peers = rt.Monitor.Snapshot()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"self": map[string]any{
			"id":      selfID,
			"name":    selfName,
			"host":    tsHost,
			"version": s.peerVersion(),
		},
		"settings": map[string]any{
			"use_linked":    cfg.UseLinked,
			"allow_inbound": cfg.AllowInbound,
		},
		"tailscale": map[string]any{
			"running": tsRunning,
			"login":   tsLogin,
			"serving": tsServing,
		},
		"peers": peers,
	})
}

func (s *Server) handlePutDeviceSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UseLinked    *bool `json:"use_linked"`
		AllowInbound *bool `json:"allow_inbound"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	cfg := s.devicesConfig()
	if body.UseLinked != nil {
		cfg.UseLinked = *body.UseLinked
	}
	if body.AllowInbound != nil {
		cfg.AllowInbound = *body.AllowInbound
	}
	if s.configStore != nil {
		if err := s.saveDevicesConfig(r.Context(), s.configStore, cfg); err != nil {
			s.logger.Warn("web: save [devices] config", "error", err)
		}
	}
	s.SetDevicesConfig(cfg)
	if rt := s.devicesRuntime(); rt != nil && rt.OnConfig != nil {
		rt.OnConfig(cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"use_linked":    cfg.UseLinked,
		"allow_inbound": cfg.AllowInbound,
	})
}

func (s *Server) saveDevicesConfig(ctx context.Context, store ConfigStore, cfg core.DevicesConfig) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	file, err := store.ConfigFile(ctx)
	if err != nil || !file.Exists {
		return err
	}
	table := fmt.Sprintf("[devices]\nuse_linked = %t\nallow_inbound = %t\nlan_port = %d\n", cfg.UseLinked, cfg.AllowInbound, cfg.LanPort)
	candidate, _, err := webfiles.RewriteTable(ctx, webChecker(store), file.Raw, devicesConfigTableHeader, table)
	if err != nil {
		return err
	}
	if bytes.Equal(candidate, file.Raw) {
		return nil
	}
	return store.ConfigWrite(ctx, candidate)
}

type discoveredDeviceJSON struct {
	ID      string   `json:"id,omitempty"`
	Host    string   `json:"host,omitempty"`
	LANAddr string   `json:"lan_addr,omitempty"`
	Via     []string `json:"via,omitempty"`
	Name    string   `json:"name"`
	OS      string   `json:"os,omitempty"`
	Kind    string   `json:"kind"`
	Version string   `json:"version,omitempty"`
	Linked  bool     `json:"linked,omitempty"`
}

func (s *Server) handleDiscoverDevices(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Client == nil {
		writeJSON(w, http.StatusOK, map[string]any{"devices": []discoveredDeviceJSON{}})
		return
	}
	// Hold LAN listener open while discovery runs (REQ-MDV-092).
	if rt.LAN != nil {
		_ = rt.LAN.Hold(devices.LANIdleHold)
	}
	byID := map[string]*discoveredDeviceJSON{}
	var order []*discoveredDeviceJSON
	var mu sync.Mutex
	addDevice := func(d discoveredDeviceJSON) {
		mu.Lock()
		defer mu.Unlock()
		if d.ID != "" {
			if existing, ok := byID[d.ID]; ok {
				if existing.Host == "" {
					existing.Host = d.Host
				}
				if existing.LANAddr == "" {
					existing.LANAddr = d.LANAddr
				}
				if existing.Version == "" {
					existing.Version = d.Version
				}
				if existing.OS == "" {
					existing.OS = d.OS
				}
				for _, v := range d.Via {
					if !containsStr(existing.Via, v) {
						existing.Via = append(existing.Via, v)
					}
				}
				existing.Linked = existing.Linked || d.Linked
				return
			}
			cp := d
			byID[d.ID] = &cp
			order = append(order, &cp)
			return
		}
		cp := d
		order = append(order, &cp)
	}

	var wg sync.WaitGroup
	// 1. mDNS browse (2s) on the home network.
	wg.Add(1)
	go func() {
		defer wg.Done()
		recs, err := devices.BrowseMDNS(r.Context(), 2*time.Second, rt.Store.SelfID())
		if err != nil {
			return
		}
		for _, rec := range recs {
			if len(rec.Addrs) == 0 {
				continue
			}
			addr := devices.FormatLANAddr(rec.Addrs[0], rec.Port)
			_, linked := rt.Store.FindByID(rec.ID)
			d := discoveredDeviceJSON{
				ID:      rec.ID,
				LANAddr: addr,
				Via:     []string{"lan"},
				Name:    rec.Name,
				Kind:    "lana",
				Version: rec.Version,
				Linked:  linked,
			}
			if hello, err := rt.Client.HelloLAN(r.Context(), addr, 2*time.Second); err == nil && hello.Lana {
				if hello.ID != "" {
					d.ID = hello.ID
				}
				if hello.Name != "" {
					d.Name = hello.Name
				}
				if hello.Version != "" {
					d.Version = hello.Version
				}
				if hello.TSHost != "" {
					d.Host = hello.TSHost
				}
			}
			addDevice(d)
		}
	}()

	// 2. Tailnet peers of the same login.
	tc := s.tailscaleClient()
	_, ownLogin, tsRunning, _ := s.ownTailscaleInfo(r.Context())
	if tc != nil && tsRunning {
		if tsPeers, err := tc.Peers(r.Context()); err == nil {
			for _, tp := range tsPeers {
				if tp.Tagged || (ownLogin != "" && !strings.EqualFold(tp.Login, ownLogin)) {
					continue
				}
				wg.Add(1)
				go func(tp tailscale.TailnetDevice) {
					defer wg.Done()
					osLower := strings.ToLower(tp.OS)
					if osLower == "android" || osLower == "ios" {
						addDevice(discoveredDeviceJSON{
							Host: tp.DNSName,
							Name: tp.HostName,
							OS:   osLower,
							Kind: "phone",
							Via:  []string{"tailscale"},
						})
						return
					}
					if !tp.Online {
						addDevice(discoveredDeviceJSON{
							Host: tp.DNSName,
							Name: tp.HostName,
							OS:   osLower,
							Kind: "offline",
							Via:  []string{"tailscale"},
						})
						return
					}
					hello, err := rt.Client.Hello(r.Context(), tp.DNSName, 2*time.Second)
					if err != nil || !hello.Lana {
						addDevice(discoveredDeviceJSON{
							Host: tp.DNSName,
							Name: tp.HostName,
							OS:   osLower,
							Kind: "no_lana",
							Via:  []string{"tailscale"},
						})
						return
					}
					_, linked := rt.Store.FindByID(hello.ID)
					name := hello.Name
					if name == "" {
						name = tp.HostName
					}
					addDevice(discoveredDeviceJSON{
						ID:      hello.ID,
						Host:    tp.DNSName,
						Via:     []string{"tailscale"},
						Name:    name,
						OS:      osLower,
						Kind:    "lana",
						Version: hello.Version,
						Linked:  linked,
					})
				}(tp)
			}
		}
	}
	wg.Wait()

	out := make([]discoveredDeviceJSON, 0, len(order))
	for _, d := range order {
		out = append(out, *d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (s *Server) handleStartDeviceLink(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Client == nil || rt.Pairing == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	var body struct {
		Host    string `json:"host"`
		LANAddr string `json:"lan_addr"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(body.Host)), ".")
	lanAddr := strings.TrimSpace(body.LANAddr)
	if host == "" && lanAddr == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "host or lan_addr is required")
		return
	}

	isLAN := lanAddr != ""
	var targetURL string
	var hello devices.HelloResponse
	var err error
	if isLAN {
		targetURL = "https://" + lanAddr
		hello, err = rt.Client.HelloLAN(r.Context(), lanAddr, 3*time.Second)
	} else {
		tsHost, _, tsRunning, tsServing := s.ownTailscaleInfo(r.Context())
		if !tsRunning {
			writeAPIError(w, http.StatusConflict, "tailscale_not_running", "Tailscale is not running on this laptop.")
			return
		}
		if !tsServing {
			if tc := s.tailscaleClient(); tc != nil {
				if serr := tc.Serve(r.Context(), s.Addr()); serr != nil {
					writeAPIError(w, http.StatusConflict, "tailscale_not_running", serr.Error())
					return
				}
				s.invalidateTailscaleCache()
			}
		}
		_ = tsHost
		targetURL = "https://" + host
		hello, err = rt.Client.Hello(r.Context(), host, 3*time.Second)
	}
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	if !hello.Lana {
		writeAPIError(w, http.StatusBadGateway, "not_lana", "That device is not running Lana.")
		return
	}
	if _, linked := rt.Store.FindByID(hello.ID); linked {
		writeAPIError(w, http.StatusConflict, "already_linked", "This laptop is already linked.")
		return
	}
	if rt.LAN != nil {
		_ = rt.LAN.Hold(devices.PairTTL + devices.LANIdleHold)
	}
	selfHost, _, _, _ := s.ownTailscaleInfo(r.Context())
	start, err := rt.Client.PairStart(r.Context(), targetURL, isLAN, devices.PairFrom{
		ID:      rt.Store.SelfID(),
		Name:    rt.Store.Name(),
		Host:    selfHost,
		Version: s.peerVersion(),
	})
	if err != nil {
		var ae *devices.APIError
		if errors.As(err, &ae) {
			writeJSON(w, ae.Status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Message, "details": ae.Details}})
			return
		}
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	if err := rt.Pairing.BeginOutgoing(devices.OutgoingPairRequest{
		ID:         start.RequestID,
		PeerID:     hello.ID,
		PeerName:   hello.Name,
		Host:       host,
		LANAddr:    lanAddr,
		CertSHA256: hello.CertSHA256,
		ExpiresAt:  start.ExpiresAt,
	}); err != nil {
		writePairError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"request_id": start.RequestID,
		"peer_name":  hello.Name,
		"expires_at": start.ExpiresAt,
	})
}

func (s *Server) handleSendDeviceLinkCode(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Pairing == nil || rt.Client == nil || rt.Store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	reqID := r.PathValue("request_id")
	outReq, ok := rt.Pairing.Outgoing(reqID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "Link request not found or expired.")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	secretIn, err := devices.NewSecret()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	isLAN := outReq.LANAddr != ""
	targetURL := "https://" + outReq.Host
	if isLAN {
		targetURL = "https://" + outReq.LANAddr
	}
	selfHost, ownLogin, _, _ := s.ownTailscaleInfo(r.Context())
	lanPort := s.devicesConfig().LanPort
	finish, err := rt.Client.PairFinish(r.Context(), targetURL, isLAN, devices.PairFinishInput{
		RequestID:  reqID,
		Code:       body.Code,
		Secret:     secretIn,
		CertSHA256: s.peerCertFingerprint(),
		TSHost:     selfHost,
		LANAddrs:   devices.LocalLANAddrs(),
		LANPort:    lanPort,
	})
	if err != nil {
		var ae *devices.APIError
		if errors.As(err, &ae) {
			if ae.Code == "pair_expired" || ae.Code == "pair_cancelled" || ae.Code == "not_found" {
				rt.Pairing.ClearOutgoing(reqID)
			}
			writeJSON(w, ae.Status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Message, "details": ae.Details}})
			return
		}
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	rt.Pairing.ClearOutgoing(reqID)

	peerHost := outReq.Host
	if finish.Peer.Host != "" {
		peerHost = finish.Peer.Host
	}
	lanAddrs := finish.Peer.LANAddrs
	peerPort := finish.Peer.LANPort
	if isLAN {
		if ip, port, err := devices.ParseLANAddr(outReq.LANAddr); err == nil {
			lanAddrs = append([]string{ip}, lanAddrs...)
			if peerPort == 0 {
				peerPort = port
			}
		}
	}
	certPin := finish.Peer.CertSHA256
	if certPin == "" {
		certPin = outReq.CertSHA256
	}
	peer := devices.Peer{
		ID:         finish.Peer.ID,
		Name:       finish.Peer.Name,
		Host:       peerHost,
		Login:      ownLogin,
		LinkedAt:   time.Now().UTC(),
		SecretIn:   secretIn,
		SecretOut:  finish.Secret,
		Connection: devices.ConnectionAuto,
		LANAddrs:   lanAddrs,
		LANPort:    peerPort,
		CertSHA256: certPin,
	}
	if err := rt.Store.Add(peer); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	st := rt.Monitor.AddPeer(peer)
	if rt.Bus != nil {
		rt.Bus.Publish(devices.Event{Type: devices.EventLinked, Data: map[string]any{"peer": st}})
	}
	if rt.LAN != nil {
		_ = rt.LAN.Reconcile()
	}
	go rt.Monitor.PollOne(context.Background(), peer.ID)
	writeJSON(w, http.StatusOK, map[string]any{"peer": st})
}

func (s *Server) handleCancelDeviceLink(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt != nil && rt.Pairing != nil {
		rt.Pairing.ClearOutgoing(r.PathValue("request_id"))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetDevicePairing(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	reqs := []devices.IncomingPairRequest{}
	if rt != nil && rt.Pairing != nil {
		reqs = rt.Pairing.IncomingRequests()
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": reqs})
}

func (s *Server) handleDeclineDevicePairing(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt != nil && rt.Pairing != nil {
		rt.Pairing.DeclineIncoming(r.PathValue("id"))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	id := r.PathValue("id")
	var body struct {
		Connection string `json:"connection"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	if !devices.ValidConnection(body.Connection) {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", `connection must be "auto", "lan", or "tailscale"`)
		return
	}
	if _, err := rt.Store.UpdateConnection(id, body.Connection); err != nil {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	if rt.Paths != nil {
		rt.Paths.ClearLast(id)
	}
	st, _ := rt.Monitor.UpdateConnection(id, body.Connection)
	if rt.LAN != nil {
		_ = rt.LAN.Reconcile()
	}
	go rt.Monitor.PollOne(context.Background(), id)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUnlinkDevice(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id := r.PathValue("id")
	peer, existed := rt.Store.FindByID(id)
	if existed {
		_, _ = rt.Store.Remove(id)
		if rt.Client != nil {
			go func(p devices.Peer) { _ = rt.Client.Unlink(context.Background(), p) }(peer)
		}
	}
	if rt.Monitor != nil {
		rt.Monitor.RemovePeer(id)
	}
	if rt.Paths != nil {
		rt.Paths.ClearLast(id)
	}
	if rt.Bus != nil {
		rt.Bus.Publish(devices.Event{Type: devices.EventUnlinked, Data: map[string]any{"id": id}})
	}
	if rt.LAN != nil {
		_ = rt.LAN.Reconcile()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCopyProvider(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil || rt.Client == nil || rt.Providers == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "providers_unavailable", "provider copy is not configured")
		return
	}
	id := r.PathValue("id")
	peer, ok := rt.Store.FindByID(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "linked laptop not found")
		return
	}
	st, ok := rt.Monitor.Get(id)
	if !ok || st.Status != "online" {
		writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	if body.Provider == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "provider is required")
		return
	}
	cfg, key, copyable, err := rt.Providers.ExportProvider(r.Context(), body.Provider)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "provider not found")
		return
	}
	if !copyable {
		writeAPIError(w, http.StatusUnprocessableEntity, "not_copyable", "Sign-in accounts cannot be copied. Sign in on each laptop.")
		return
	}
	usedName, err := rt.Client.CopyProvider(r.Context(), peer, body.Provider, cfg, key)
	if err != nil {
		if errors.Is(err, devices.ErrLaptopOffline) {
			writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
			return
		}
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": usedName})
}

func (s *Server) handleDevicesStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	rt := s.devicesRuntime()
	if rt == nil || rt.Bus == nil {
		return
	}
	ch, unsub := rt.Bus.Subscribe()
	defer unsub()

	hb := s.heartbeat
	if hb <= 0 {
		hb = defaultHeartbeatInterval
	}
	ticker := time.NewTicker(hb)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stop:
			_ = writeSSE(w, flusher, "shutdown", "", struct{}{})
			return
		case <-ticker.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			raw, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			if err := writeSSE(w, flusher, ev.Type, "", json.RawMessage(raw)); err != nil {
				return
			}
		}
	}
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
