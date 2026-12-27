package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
	"github.com/ridhomujizat/lana-harness/tools"
	"github.com/ridhomujizat/lana-harness/tools/permission"
	"github.com/ridhomujizat/lana-harness/web"
)

type daemonLaptopSource struct {
	store   *devices.Store
	monitor *devices.Monitor
	client  *devices.Client
	bus     *devices.Bus
}

func (s *daemonLaptopSource) OnlineInbound() []devices.PeerState {
	return s.monitor.OnlineInbound()
}

func (s *daemonLaptopSource) FindByName(name string) (devices.Peer, bool) {
	want := strings.TrimSpace(name)
	for _, st := range s.monitor.OnlineInbound() {
		if strings.EqualFold(st.Name, want) {
			return s.store.FindByID(st.ID)
		}
	}
	return devices.Peer{}, false
}

func (s *daemonLaptopSource) Tools(ctx context.Context, peer devices.Peer) ([]devices.RemoteToolSpec, error) {
	return s.client.Tools(ctx, peer)
}

func (s *daemonLaptopSource) CallTool(ctx context.Context, peer devices.Peer, req devices.RemoteToolRequest) (devices.RemoteToolResponse, error) {
	return s.client.CallTool(ctx, peer, req)
}

func (s *daemonLaptopSource) Subscribe() (<-chan devices.Event, func()) {
	return s.bus.Subscribe()
}

// setupDevices initializes the multi-device runtime (spec 95) and attaches it
// to webServer and rt. It returns a stop function called on daemon shutdown.
func setupDevices(ctx context.Context, home string, cfg core.DevicesConfig, rt *lana.Runtime, webServer *web.Server) func() {
	store, err := devices.OpenPersistentStore(filepath.Join(home, "devices.json"))
	if err != nil {
		slog.Warn("devices: open store failed; multi-device disabled", "error", err)
		return func() {}
	}
	cert, err := devices.LoadOrCreateLANCert(home, store.SelfID())
	if err != nil {
		slog.Warn("devices: load/create LAN cert failed", "error", err)
	}
	bus := devices.NewBus()
	pairing := devices.NewPairManager(store, bus)
	pairing.SetNotifier(func(req devices.IncomingPairRequest) {
		notifyPairingRequest(req)
	})
	paths := devices.NewPathManager(store, nil)
	client := devices.NewClient(store, paths)
	mon := devices.NewMonitor(store, client, bus)
	client.OnFailed = mon.MarkFailed
	client.OnUnknown = mon.MarkUnlinkedRemotely

	// Spec 97: shared memory syncs with every linked laptop, connected or not.
	memory := web.NewMemorySync(home, store, client)
	usesLAN := func() bool {
		return memory.Active() && slices.ContainsFunc(store.Peers(), func(p devices.Peer) bool { return devices.AllowsLAN(p.Connection) })
	}

	var lanSrv *devices.LANServer
	if cert != nil {
		lanSrv = devices.NewLANServer(store, cert, cfg.LanPort, version, webServer.PeerLANHandler())
		lanSrv.SetBus(bus)
		lanSrv.SetHasActiveLAN(mon.HasConnectedLAN)
		lanSrv.SetHasMemorySync(usesLAN)
		reconcile := func() {
			if err := lanSrv.Reconcile(); err != nil {
				slog.Warn("devices: LAN listener reconcile failed", "error", err)
			}
		}
		mon.OnConnectionChange = reconcile
		memory.OnChange = reconcile
	}

	reg := rt.ToolRegistry()
	var lt *tools.LaptopTools
	if reg != nil {
		src := &daemonLaptopSource{store: store, monitor: mon, client: client, bus: bus}
		lt = tools.NewLaptopTools(reg, src, home, store.Name(), cfg.UseLinked)
		lt.Start(ctx)
	}

	var toolRunner web.PeerToolRunner
	if reg != nil {
		toolRunner = &tools.PeerRunner{
			Registry:      reg,
			Home:          home,
			SelfName:      store.Name(),
			HardlineCheck: permission.MatchHardline,
		}
	}
	var peerKnowledge web.PeerKnowledge
	if k := rt.KnowledgeService(); k != nil {
		peerKnowledge = &tools.PeerKnowledgeAdapter{Knowledge: k}
	}

	devRT := &web.DevicesRuntime{
		Store:     store,
		Bus:       bus,
		Pairing:   pairing,
		Paths:     paths,
		Client:    client,
		Monitor:   mon,
		LAN:       lanSrv,
		Cert:      cert,
		Version:   version,
		Tools:     toolRunner,
		Knowledge: peerKnowledge,
		Providers: &daemonProviderCopier{home: home},
		Memory:    memory,
		OnConfig: func(next core.DevicesConfig) {
			if lt != nil {
				lt.SetUseLinked(next.UseLinked)
			}
		},
		Counts: func(context.Context) devices.Counts {
			return devices.Counts{Agents: len(rt.AgentNames())}
		},
	}
	webServer.SetDevicesConfig(cfg)
	webServer.SetDevices(devRT)
	// Spec 99 Phase 7: connect authenticated Lana-Peer transport for distributed
	// task execution and reconcile device identity.
	if orch := rt.Orchestration(); orch != nil {
		orch.SetPeerTransport(&daemonPeerOrchTransport{
			store:   store,
			monitor: mon,
			client:  client,
		}, store.SelfID())
		if lanSrv != nil {
			for _, id := range orch.Remote().RecentAuthorities(ctx, time.Now().Add(-devices.LANWorkLease)) {
				if _, linked := store.FindByID(id); linked {
					lanSrv.HoldInbound(id)
				}
			}
		}
	}

	mon.Start(ctx)
	if lanSrv != nil {
		if err := lanSrv.Reconcile(); err != nil {
			slog.Warn("devices: LAN listener failed to start", "error", err)
		}
	}

	go memory.Run(ctx)

	return func() {
		if lanSrv != nil {
			lanSrv.Stop()
		}
		if lt != nil {
			lt.Stop()
		}
		mon.Stop()
	}
}

// notifyPairingRequest shows a best-effort desktop notification on incoming
// pairing requests (REQ-MDV-013, REQ-MDV-080).
func notifyPairingRequest(req devices.IncomingPairRequest) {
	title := fmt.Sprintf("%s wants to link", req.FromName)
	body := fmt.Sprintf("Code: %s", req.Code)
	switch runtime.GOOS {
	case "linux":
		if bin, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(bin, title, body).Run()
		}
	case "darwin":
		if bin, err := exec.LookPath("osascript"); err == nil {
			script := fmt.Sprintf(`display notification %q with title %q`, body, title)
			_ = exec.Command(bin, "-e", script).Run()
		}
	}
}

var nonSecretCharRE = regexp.MustCompile(`[^A-Z0-9]+`)

type daemonProviderCopier struct {
	home string
}

func isSignInProviderKind(kind string) bool {
	switch kind {
	case core.ClaudeCodeKind, core.AntigravityKind, core.CodexKind:
		return true
	}
	return false
}

func (c *daemonProviderCopier) configPath() string {
	return filepath.Join(c.home, "config.toml")
}

func (c *daemonProviderCopier) secretsPath() string {
	return filepath.Join(c.home, "secrets.env")
}

func (c *daemonProviderCopier) readProviders() ([]byte, map[string]map[string]any, error) {
	raw, err := os.ReadFile(c.configPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, map[string]map[string]any{}, nil
		}
		return nil, nil, err
	}
	var doc struct {
		Providers map[string]map[string]any `toml:"providers"`
	}
	if err := toml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	if doc.Providers == nil {
		doc.Providers = map[string]map[string]any{}
	}
	return raw, doc.Providers, nil
}

func (c *daemonProviderCopier) ExportProvider(_ context.Context, name string) (map[string]any, string, bool, error) {
	_, providers, err := c.readProviders()
	if err != nil {
		return nil, "", false, err
	}
	cfg, ok := providers[name]
	if !ok {
		return nil, "", false, os.ErrNotExist
	}
	kind, _ := cfg["kind"].(string)
	if isSignInProviderKind(kind) {
		return nil, "", false, nil
	}
	envName, _ := cfg["api_key_env"].(string)
	if envName == "" {
		return nil, "", false, errors.New("provider has no api_key_env configured")
	}
	secrets, err := webfiles.ReadSecrets(c.secretsPath())
	if err != nil {
		return nil, "", false, err
	}
	key, ok := secrets[envName]
	if !ok || key == "" {
		key = os.Getenv(envName)
	}
	if key == "" {
		return nil, "", false, errors.New("provider API key is not set")
	}
	outCfg := make(map[string]any, len(cfg))
	for k, v := range cfg {
		if k == "api_key_env" || k == "api_key_envs" {
			continue
		}
		outCfg[k] = v
	}
	return outCfg, key, true, nil
}

func (c *daemonProviderCopier) ImportProvider(ctx context.Context, name string, cfg map[string]any, key string) (string, error) {
	kind, _ := cfg["kind"].(string)
	if isSignInProviderKind(kind) {
		return "", errors.New("sign-in providers cannot be copied")
	}
	if strings.TrimSpace(key) == "" {
		return "", errors.New("provider API key is required")
	}
	webfiles.ConfigWriteMu.Lock()
	defer webfiles.ConfigWriteMu.Unlock()

	raw, providers, err := c.readProviders()
	if err != nil {
		return "", err
	}
	finalName := uniqueProviderName(name, providers)
	existingSecrets, err := webfiles.ReadSecrets(c.secretsPath())
	if err != nil {
		return "", err
	}
	envName := uniqueSecretEnvName(providerSecretEnvName(finalName), existingSecrets)
	if err := webfiles.SetSecret(c.secretsPath(), envName, key); err != nil {
		return "", err
	}
	tableMap := make(map[string]any, len(cfg)+1)
	for k, v := range cfg {
		if k == "api_key_env" || k == "api_key_envs" {
			continue
		}
		tableMap[k] = v
	}
	tableMap["api_key_env"] = envName
	body, err := toml.Marshal(tableMap)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf("[providers.%s]", finalName)
	tableText := header + "\n" + string(body)
	noopCheck := func(context.Context, []byte) error { return nil }
	candidate, _, err := webfiles.RewriteTable(ctx, noopCheck, raw, header, tableText)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(c.home, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(c.home, ".config-*.toml")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(candidate); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, c.configPath()); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return finalName, nil
}

func uniqueProviderName(base string, existing map[string]map[string]any) string {
	base = strings.TrimSpace(base)
	if _, taken := existing[base]; !taken {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, taken := existing[cand]; !taken {
			return cand
		}
	}
}

func providerSecretEnvName(name string) string {
	clean := nonSecretCharRE.ReplaceAllString(strings.ToUpper(name), "_")
	clean = strings.Trim(clean, "_")
	if clean == "" {
		clean = "COPIED"
	}
	return clean + "_API_KEY"
}

func uniqueSecretEnvName(base string, existing map[string]string) string {
	if _, taken := existing[base]; !taken {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if _, taken := existing[cand]; !taken {
			return cand
		}
	}
}
