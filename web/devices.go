package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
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
	s.Handle("PUT /v1/devices/self", s.refuseRemote(http.HandlerFunc(s.handleUpdateSelfDevice)))
	s.Handle("PUT /v1/devices/settings", s.refuseRemote(http.HandlerFunc(s.handlePutDeviceSettings)))
	s.Handle("POST /v1/devices/lan-pairing", s.refuseRemote(http.HandlerFunc(s.handleLANPairing)))
	s.Handle("POST /v1/devices/link", http.HandlerFunc(s.handleStartDeviceLink))
	s.Handle("POST /v1/devices/link/{request_id}/code", http.HandlerFunc(s.handleSendDeviceLinkCode))
	s.Handle("DELETE /v1/devices/link/{request_id}", http.HandlerFunc(s.handleCancelDeviceLink))
	s.Handle("GET /v1/devices/pairing", http.HandlerFunc(s.handleGetDevicePairing))
	s.Handle("POST /v1/devices/pairing/{id}/decline", http.HandlerFunc(s.handleDeclineDevicePairing))
	s.Handle("GET /v1/devices/stream", http.HandlerFunc(s.handleDevicesStream))
	s.Handle("POST /v1/devices/{id}/connect", s.refuseRemote(http.HandlerFunc(s.handleConnectDevice)))
	s.Handle("POST /v1/devices/{id}/disconnect", s.refuseRemote(http.HandlerFunc(s.handleDisconnectDevice)))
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
	lanPairing := map[string]any{"active": false}
	if rt != nil && rt.LAN != nil {
		if active, exp := rt.LAN.PairingStatus(); active {
			lanPairing["active"] = true
			lanPairing["expires_at"] = exp.UTC().Format(time.RFC3339)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"self": map[string]any{
			"id":          selfID,
			"name":        selfName,
			"host":        tsHost,
			"version":     s.peerVersion(),
			"lan_addrs":   devices.LocalLANAddrs(),
			"lan_port":    cfg.LanPort,
			"cert_sha256": s.peerCertFingerprint(),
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
		"lan_pairing": lanPairing,
		"peers":       peers,
	})
}

func (s *Server) handleUpdateSelfDevice(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "device name is required")
		return
	}
	if err := rt.Store.SetName(name); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	cfg := s.devicesConfig()
	tsHost, _, _, _ := s.ownTailscaleInfo(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          rt.Store.SelfID(),
		"name":        rt.Store.Name(),
		"host":        tsHost,
		"version":     s.peerVersion(),
		"lan_addrs":   devices.LocalLANAddrs(),
		"lan_port":    cfg.LanPort,
		"cert_sha256": s.peerCertFingerprint(),
	})
}

func (s *Server) handleLANPairing(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.LAN == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "lan_unavailable", "LAN listener is not configured on this laptop.")
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	cfg := s.devicesConfig()
	if !body.Enabled {
		rt.LAN.DisablePairing()
		writeJSON(w, http.StatusOK, map[string]any{
			"active": false,
		})
		return
	}
	exp, err := rt.LAN.AllowPairing(devices.LANPairingDuration)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "lan_listen_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":      true,
		"expires_at":  exp.UTC().Format(time.RFC3339),
		"lan_addrs":   devices.LocalLANAddrs(),
		"lan_port":    cfg.LanPort,
		"cert_sha256": s.peerCertFingerprint(),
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

func (s *Server) handleStartDeviceLink(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Client == nil || rt.Pairing == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	var body struct {
		Connection string `json:"connection"`
		Address    string `json:"address"`
		Host       string `json:"host"`
		LANAddr    string `json:"lan_addr"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}

	conn := strings.ToLower(strings.TrimSpace(body.Connection))
	address := strings.TrimSpace(body.Address)
	if conn == "" {
		if strings.TrimSpace(body.LANAddr) != "" {
			conn = devices.ConnectionLAN
			address = strings.TrimSpace(body.LANAddr)
		} else if strings.TrimSpace(body.Host) != "" {
			conn = devices.ConnectionTailscale
			address = strings.TrimSpace(body.Host)
		}
	}
	if !devices.ValidConnection(conn) {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", `connection must be "tailscale" or "lan"`)
		return
	}
	if address == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "address is required")
		return
	}

	cfg := s.devicesConfig()
	isLAN := conn == devices.ConnectionLAN
	var host, lanAddr, targetURL, displayAddr string
	var hello devices.HelloResponse
	var err error

	if isLAN {
		ip, port, perr := devices.NormalizeLANAddr(address, cfg.LanPort)
		if perr != nil {
			writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", perr.Error())
			return
		}
		lanAddr = devices.FormatLANAddr(ip, port)
		displayAddr = lanAddr
		targetURL = "https://" + lanAddr
		hello, err = rt.Client.HelloLAN(r.Context(), lanAddr, 3*time.Second)
	} else {
		host = strings.TrimPrefix(strings.TrimPrefix(address, "https://"), "http://")
		host = strings.TrimSuffix(strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), "."), "/")
		if host == "" {
			writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "Tailscale address is required")
			return
		}
		_, _, tsRunning, tsServing := s.ownTailscaleInfo(r.Context())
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
		displayAddr = host
		targetURL = "https://" + host
		hello, err = rt.Client.Hello(r.Context(), host, 3*time.Second)
	}
	if err != nil {
		var ae *devices.APIError
		if errors.As(err, &ae) {
			writeJSON(w, ae.Status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Message, "details": ae.Details}})
			return
		}
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	if !hello.Lana {
		writeAPIError(w, http.StatusBadGateway, "not_lana", "That device is not running Lana.")
		return
	}
	if hello.ID == rt.Store.SelfID() {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "Cannot pair this laptop with itself.")
		return
	}
	if _, linked := rt.Store.FindByID(hello.ID); linked {
		writeAPIError(w, http.StatusConflict, "already_linked", "This laptop is already linked.")
		return
	}
	if isLAN && hello.CertSHA256 == "" {
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", "The target laptop did not provide a TLS certificate fingerprint.")
		return
	}

	selfHost := ""
	selfCert := ""
	if isLAN {
		selfCert = s.peerCertFingerprint()
	} else {
		selfHost, _, _, _ = s.ownTailscaleInfo(r.Context())
	}
	start, err := rt.Client.PairStart(r.Context(), targetURL, isLAN, hello.CertSHA256, devices.PairFrom{
		ID:         rt.Store.SelfID(),
		Name:       rt.Store.Name(),
		Host:       selfHost,
		Version:    s.peerVersion(),
		CertSHA256: selfCert,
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
		Connection: conn,
		Host:       host,
		LANAddr:    lanAddr,
		CertSHA256: hello.CertSHA256,
		ExpiresAt:  start.ExpiresAt,
	}); err != nil {
		writePairError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"request_id":  start.RequestID,
		"peer_name":   hello.Name,
		"expires_at":  start.ExpiresAt,
		"connection":  conn,
		"address":     displayAddr,
		"cert_sha256": hello.CertSHA256,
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
	isLAN := outReq.Connection == devices.ConnectionLAN
	targetURL := "https://" + outReq.Host
	if isLAN {
		targetURL = "https://" + outReq.LANAddr
	}
	finIn := devices.PairFinishInput{
		RequestID: reqID,
		Code:      body.Code,
		Secret:    secretIn,
	}
	var ownLogin string
	if isLAN {
		finIn.CertSHA256 = s.peerCertFingerprint()
		finIn.LANAddrs = devices.LocalLANAddrs()
		finIn.LANPort = s.devicesConfig().LanPort
	} else {
		var selfHost string
		selfHost, ownLogin, _, _ = s.ownTailscaleInfo(r.Context())
		finIn.TSHost = selfHost
	}
	finish, err := rt.Client.PairFinish(r.Context(), targetURL, isLAN, outReq.CertSHA256, finIn)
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

	peer := devices.Peer{
		ID:         finish.Peer.ID,
		Name:       finish.Peer.Name,
		LinkedAt:   time.Now().UTC(),
		SecretIn:   secretIn,
		SecretOut:  finish.Secret,
		Connection: outReq.Connection,
	}
	if isLAN {
		if ip, port, err := devices.ParseLANAddr(outReq.LANAddr); err == nil {
			peer.LANAddrs = []string{ip}
			peer.LANPort = port
		}
		peer.CertSHA256 = outReq.CertSHA256
	} else {
		peer.Host = outReq.Host
		peer.Login = ownLogin
	}
	if err := rt.Store.Add(peer); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	// Newly paired laptops start Disconnected until the user clicks Connect.
	st := rt.Monitor.AddPeer(peer)
	if rt.Bus != nil {
		rt.Bus.Publish(devices.Event{Type: devices.EventLinked, Data: map[string]any{"peer": st}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"peer": st})
}

func (s *Server) handleCancelDeviceLink(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt != nil && rt.Pairing != nil {
		if outReq, ok := rt.Pairing.ClearOutgoing(r.PathValue("request_id")); ok && rt.Client != nil {
			isLAN := outReq.Connection == devices.ConnectionLAN
			targetURL := "https://" + outReq.Host
			if isLAN {
				targetURL = "https://" + outReq.LANAddr
			}
			go func() {
				_ = rt.Client.PairCancel(context.Background(), targetURL, isLAN, outReq.CertSHA256, outReq.ID)
			}()
		}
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

func (s *Server) handleConnectDevice(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	id := r.PathValue("id")
	peer, ok := rt.Store.FindByID(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	st, err := rt.Monitor.Connect(r.Context(), id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
			return
		}
		if errors.Is(err, devices.ErrPeerUnknown) {
			// Not 401: that would sign the owner out of this browser.
			writeAPIError(w, http.StatusConflict, "peer_unknown", peer.Name+" was unlinked on the other laptop.")
			return
		}
		if peer.Connection == devices.ConnectionLAN {
			addr := peer.PrimaryLANAddr()
			writeAPIError(w, http.StatusBadGateway, "peer_unreachable", fmt.Sprintf("Could not connect to %s (%s). Make sure Lana is running and LAN pairing/access is open on that laptop.", peer.Name, addr))
			return
		}
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", fmt.Sprintf("Could not connect to %s (%s). Make sure Tailscale and Lana are running on that laptop.", peer.Name, peer.Host))
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDisconnectDevice(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	id := r.PathValue("id")
	peer, ok := rt.Store.FindByID(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	st, _ := rt.Monitor.Disconnect(id)
	if peer.Connection == devices.ConnectionLAN && rt.Client != nil {
		go func(p devices.Peer) {
			_ = rt.Client.Disconnect(context.Background(), p)
		}(peer)
	}
	writeJSON(w, http.StatusOK, st)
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
		Address    string `json:"address"`
	}
	if !decodeJSONObject(w, r, 4<<10, &body) {
		return
	}
	if body.Connection != "" && !devices.ValidConnection(body.Connection) {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", `connection must be "tailscale" or "lan"`)
		return
	}
	if body.Connection == "" && strings.TrimSpace(body.Address) == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "address or connection is required")
		return
	}
	updated, err := rt.Store.UpdateAddress(id, body.Connection, body.Address, s.devicesConfig().LanPort)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
			return
		}
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", err.Error())
		return
	}
	st := rt.Monitor.SyncPeer(updated)
	if rt.LAN != nil {
		_ = rt.LAN.Reconcile() // memory sync may start or stop using the LAN
	}
	if rt.Memory != nil {
		rt.Memory.Wake()
	}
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
		rt.LAN.DropInbound(id)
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
	if !ok || !st.Connected || st.Status != "online" {
		writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is disconnected.")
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

	rt := s.devicesRuntime()
	if rt == nil || rt.Bus == nil {
		return
	}
	ch, unsub := rt.Bus.Subscribe()
	defer unsub()

	w.WriteHeader(http.StatusOK)
	flusher.Flush()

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
