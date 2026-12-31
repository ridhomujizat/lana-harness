// Package web serves the browser dashboard and its HTTP API.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/internal/mermaid"
	"github.com/ridhomujizat/lana-harness/internal/notify"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/tailscale"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
	"github.com/ridhomujizat/lana-harness/internal/workbench/figcraft"
	"github.com/ridhomujizat/lana-harness/internal/workbench/gitinfo"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

// ErrNotLoopback is returned when [web] addr is not a loopback address.
var ErrNotLoopback = errors.New("web: addr must be a loopback address")

const (
	shutdownTimeout          = 10 * time.Second
	defaultHeartbeatInterval = 15 * time.Second
	defaultStreamPoll        = time.Second
)

//go:embed dist
var distFS embed.FS

// Config is the [web] table of the effective config.
type Config struct {
	Addr    string
	Enabled bool
	// Home is the LANA_HOME directory. When it is empty the credential store
	// is absent and login always fails.
	Home string
	// Stderr receives the one-time sign-in link line. A nil writer discards
	// it.
	Stderr io.Writer
	// OpenBrowser opens the sign-in link on start when no password is set or
	// a reset was requested ([web] open_browser, default true).
	OpenBrowser bool
	// Remote holds the [web.remote] settings (spec 57). New installs them with
	// SetRemoteConfig.
	Remote core.WebRemoteConfig
}

// Server serves the dashboard and the /v1 API from embedded assets.
type Server struct {
	cfg              Config
	logger           *slog.Logger
	handler          http.Handler
	mux              *http.ServeMux
	assets           fs.FS
	index            []byte
	indexRemote      []byte
	credentials      *credentialStore
	signInCodes      *signInCodeStore
	appCodes         *signInCodeStore
	resetCodes       *resetCodeStore
	loginLock        *loginLock
	sessions         *browserSessions
	backend          Backend
	configStore      ConfigStore
	secretStore      SecretStore
	agentFileStore   AgentFileStore
	skillStore       SkillStore
	jobBackend       JobBackend
	dashboardBackend DashboardBackend
	usageBackend     UsageBackend
	// mermaidOnce builds the Mermaid renderer on first use, so a server that
	// never renders a diagram does not load Pele's bundle.
	mermaidOnce      sync.Once
	mermaid          *mermaid.Renderer
	knowledgeBackend KnowledgeBackend
	// knowledgeDomainBackend serves the page list, page read, review queue,
	// and the agent overview knowledge block (API-DKN-004–008); nil when the
	// backend does not implement the port.
	knowledgeDomainBackend KnowledgeDomainBackend
	// projectBackend is the optional projects port of the /v1/projects and
	// /v1/agents/{name}/desk routes (spec 94). nil makes every route answer
	// 503 projects_unavailable.
	projectBackend ProjectBackend
	// projectInstructionsMu serializes read-check-write updates to project
	// instruction files so concurrent saves cannot clobber each other.
	projectInstructionsMu sync.Mutex
	// workflows is the workflow port of the /v1/workflows routes (spec #33).
	// It is guarded by workflowsMu so SetWorkflows may run after Start.
	workflows   WorkflowBackend
	workflowsMu sync.RWMutex
	// orchestration is the Spec 99 durable task orchestration service.
	orchestration   *orchestration.Service
	orchestrationMu sync.RWMutex
	// toolbox is the Tools port of the /v1/toolbox routes (spec #34). It is
	// guarded by toolboxMu so SetToolbox may run after Start.
	toolbox   ToolboxBackend
	toolboxMu sync.RWMutex
	// google is the port of the /v1/google routes (spec 98).
	google GoogleBackend
	// calendar holds the calendar and Google ports of the /v1/calendar routes
	// (spec #35) and the pending Google OAuth states.
	calendar calendarPort
	// workbench is the Workbench terminal core port of the /v1/workbench
	// routes (spec 55). It is guarded by workbenchMu so SetWorkbench may run
	// after Start; nil makes every route answer 503 workbench_unavailable.
	workbench   WorkbenchBackend
	workbenchMu sync.RWMutex
	// chats holds the per-session chat hubs of spec 71, built lazily by the
	// first chat stream or chat write. See web/workbench_chat.go.
	chats *livechat.Hubs
	// previewTokens is the in-memory credential store of the preview GET route
	// (spec 61, REQ-WP-004). New creates it.
	previewTokens *previewTokens
	// previewHome, previewTemps and previewGitRoot override the home folder,
	// the temp folders and the git-root lookup of the preview path policy
	// (REQ-WP-003). Tests set them; an empty value uses the real one.
	previewHome    string
	previewTemps   []string
	previewGitRoot func(string) string
	// workbenchGitRunner and workbenchGitStore are the gitinfo runner and the
	// settings store of the /v1/workbench/git routes (spec 66). workbenchGitOnce
	// builds them on first use so a server without the Workbench never reads
	// the settings file; workbenchGitStatus caches a marshalled status body per
	// worktree and scope, so several polling clients share one git run
	// (REQ-WG-021).
	workbenchGitOnce   sync.Once
	workbenchGitRunner *gitinfo.Runner
	workbenchGitStore  *gitinfo.SettingsStore
	workbenchGitStatus workbenchGitStatusCache
	// workbenchFigcraft is the FigCraft viewer service and its settings store
	// of the /v1/workbench/figcraft routes (spec 67). workbenchFigcraftOnce
	// builds them on first use so a server without the Workbench never reads
	// the settings file or looks for the CLI; figcraftOpen is a test hook for
	// the macOS open call (nil runs the real one).
	workbenchFigcraftOnce  sync.Once
	workbenchFigcraft      figcraftBackend
	workbenchFigcraftStore *figcraft.SettingsStore
	figcraftOpen           func(ctx context.Context, abs string) error
	openDesktopFile        func(ctx context.Context, abs string, reveal bool) error
	// writeClipboard replaces pbcopy in tests.
	writeClipboard func(ctx context.Context, text string) error
	// workbenchReports holds the worktree reports of spec 69 (REQ-WA-031),
	// persisted under the Lana home. workbenchBus fans the session.updated
	// events a report change publishes (REQ-WA-033) out to the open
	// /v1/workbench/events streams.
	workbenchReports *workbenchReportStore
	workbenchPrompts *workbenchPromptStore
	workbenchBus     *workbenchEventBus
	// workbenchRootWatch is the shared root watcher of spec 70 (REQ-WM-080).
	// workbenchRootWatchOnce builds it with the git runner on first use, so a
	// server that never sees a root does not start its ticker;
	// workbenchRootWatchMu guards the field for the shutdown close.
	// workbenchRootSubs tracks the roots with a live subscription, so the Files
	// tree reads a cached summary only when the watcher holds one (REQ-WM-004),
	// and workbenchActivity caches the core session list the watcher's activity
	// function reads (REQ-WM-081).
	workbenchRootWatchOnce sync.Once
	workbenchRootWatch     *gitinfo.RootWatchers
	workbenchRootWatchMu   sync.Mutex
	workbenchRootSubs      workbenchRootSubscriptions
	workbenchActivity      workbenchActivityCache
	// routerBackend is the Router page and proxy port (spec 37). It is
	// guarded by routerMu because the proxy reads it on every request.
	routerBackend  RouterBackend
	routerMu       sync.RWMutex
	daemon         DaemonStore
	update         UpdateStore
	telegramStatus func() TelegramStatus
	telegramReset  TelegramResetSender
	// telegramOwner sends plain-text owner messages (REQ-RA-070). Set by the
	// daemon.
	telegramOwner TelegramOwnerMessenger
	// remote holds the [web.remote] settings (spec 57, REQ-RA-011). It is read
	// through remoteConfig.
	remote core.WebRemoteConfig
	// tailscale calls the Tailscale CLI for serve status, serve, and whois
	// (REQ-RA-051..053). A fake replaces it in tests.
	tailscale    tailscaleClient
	devicesRT    *DevicesRuntime
	codingAgents CodingAgentsConfig
	// agentControl is the coding agent service of spec 101. It is guarded by
	// agentControlMu so the daemon can install it after New.
	agentControl   *agentcontrol.Service
	agentControlMu sync.RWMutex
	// agentHookMu orders the changes to the agent hook switch and hook files.
	agentHookMu sync.Mutex
	devicesCfg  core.DevicesConfig
	approvals   *Approvals
	questions   *Questions
	// secretRequests is the secure secret input broker (spec 53).
	secretRequests *SecretRequests
	// roomHub pushes changed room rows to the room streams (REQ-ROOM-007).
	roomHub *roomHub
	// roomLocks guards "find or create the current web session" per room
	// (API-ROOM-003).
	roomLocks sync.Map

	// localSecret authenticates the daemon-only local control endpoint of
	// API-WLG-008 (lana web reset-login, REQ-WLG-006). It is empty until the
	// daemon calls SetLocalSecret, and an empty secret rejects every request.
	localSecret string

	// notifications is the notification bus of spec #42; nil until the
	// daemon calls SetNotifications. localHeartbeat overrides the local event
	// stream's heartbeat (tests).
	notifications  *notify.Bus
	localHeartbeat time.Duration

	// secretsChanged is set after a successful write to secrets.env and stays
	// set until the daemon restarts.
	secretsChanged bool

	// now is the clock used for browser sessions; nil means time.Now.
	now func() time.Time

	// heartbeat is the SSE comment interval. poll is the interval at which
	// stored events are read for sessions without in-process live frames.
	heartbeat time.Duration
	poll      time.Duration
	// dropSweepDelay is the first workbench drops sweep delay after Start and
	// dropSweepInterval is the gap between sweeps (tests override them).
	dropSweepDelay    time.Duration
	dropSweepInterval time.Duration
	// toolboxJobPoll is the poll interval of the install watcher that
	// registers a package's managed MCP server once its install succeeds
	// (REQ-TB-011).
	toolboxJobPoll time.Duration

	mu       sync.Mutex
	ln       net.Listener
	srv      *http.Server
	stop     chan struct{}
	stopOnce sync.Once
	once     sync.Once
	done     chan struct{}
}

// New validates the configured address and prepares the server.
func New(cfg Config) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = core.DefaultWebAddr
	}
	addr, err := normalizeAddr(cfg.Addr)
	if err != nil {
		return nil, err
	}
	cfg.Addr = addr
	if cfg.Stderr == nil {
		cfg.Stderr = io.Discard
	}

	dist, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil, fmt.Errorf("web: open assets: %w", err)
	}
	index, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		return nil, fmt.Errorf("web: read index.html: %w", err)
	}
	s := &Server{
		cfg:       cfg,
		logger:    slog.Default(),
		assets:    dist,
		index:     index,
		sessions:  newBrowserSessions(""),
		approvals: newApprovals(),
		questions: newQuestions(),
		// Spec 53: the secure secret input broker.
		secretRequests: newSecretRequests(),
		heartbeat:      defaultHeartbeatInterval,
		poll:           defaultStreamPoll,
		stop:           make(chan struct{}),
		done:           make(chan struct{}),
	}
	// Spec 68: the same index with the manifest link, served to remote requests.
	s.indexRemote = withManifestLink(index)
	s.signInCodes = newSignInCodeStore(s.nowTime)
	s.appCodes = newAppCodeStore(s.nowTime)
	s.resetCodes = newResetCodeStore(s.nowTime)
	s.loginLock = newLoginLock(s.nowTime)
	s.previewTokens = newPreviewTokens(s.nowTime)
	s.roomHub = newRoomHub(s)
	s.chats = livechat.NewHubs(
		func() livechat.Core {
			backend := s.workbenchBackend()
			if backend == nil {
				return nil
			}
			return backend
		},
		s.stopping,
	)
	s.workbenchReports = newWorkbenchReportStore(cfg.Home)
	s.workbenchPrompts = newWorkbenchPromptStore(cfg.Home)
	s.workbenchBus = newWorkbenchEventBus()
	if cfg.Enabled {
		sessions, err := loadBrowserSessions(cfg.Home, s.nowTime())
		if err != nil {
			return nil, err
		}
		s.sessions = sessions
		credentials, err := loadCredentials(cfg.Home)
		if err != nil {
			return nil, err
		}
		s.credentials = credentials
	}
	s.tailscale = tailscale.New()
	s.SetRemoteConfig(cfg.Remote)
	s.SetDevicesConfig(core.DefaultDevicesConfig())
	// A block request's step-up method follows [web.remote] confirm_with and
	// whether Telegram can deliver a code (API-HLF-004). The broker reads it
	// through this func, like rootOf.
	s.approvals.setConfirmWith(s.blockStepUp)
	s.mux = http.NewServeMux()
	s.routes()
	s.registerSessionRoutes()
	s.registerRoomRoutes()
	s.registerDiscussionRoutes()
	s.registerTurnRoutes()
	s.registerStreamRoutes()
	s.registerApprovalRoutes()
	s.registerQuestionRoutes()
	s.registerSecretRequestRoutes()
	s.registerConfigRoutes()
	s.registerSecretRoutes()
	s.registerAgentRoutes()
	s.registerTeamRoutes()
	s.registerProjectRoutes()
	s.registerProviderRoutes()
	s.registerMCPRoutes()
	s.registerChannelRoutes()
	s.registerAgentFileRoutes()
	s.registerMemoryRoutes()
	s.registerOverviewRoutes()
	s.registerAvatarRoutes()
	s.registerIconRoutes()
	s.registerSkillRoutes()
	s.registerDaemonRoutes()
	s.registerUpdateRoutes()
	s.registerSetupRoutes()
	s.registerToolRoutes()
	s.registerWebRoutes()
	s.registerAuditRoutes()
	s.registerLocalRoutes()
	s.registerNotifyRoutes()
	s.registerWorkflowRoutes()
	s.registerOrchestrationRoutes()
	s.registerToolboxRoutes()
	s.registerCalendarRoutes()
	s.registerGoogleRoutes()
	s.registerRouterRoutes()
	s.registerWorkbenchRoutes()
	s.registerWorkbenchAgentHookRoutes()
	s.registerWorkbenchRestoreRoutes()
	s.registerWorkbenchDropsRetentionRoutes()
	s.registerWorkbenchFolderRoutes()
	s.registerWorkbenchNewspaceRoutes()
	s.registerWorkbenchClaudeAccountRoutes()
	s.registerDeviceRoutes()
	s.registerPeerRoutes()
	s.registerMemorySyncRoutes()
	s.registerCodingAgentRoutes()
	s.registerDesktopRoutes()
	s.registerEventWSRoutes()
	s.handler = s.remoteGate(s.securityHeaders(s.compress(s.mux)))
	return s, nil
}

// Handle registers an HTTP handler under the /v1 auth middleware: Host,
// Origin, cookie, and CSRF checks. Future tasks use it for API routes.
func (s *Server) Handle(pattern string, handler http.Handler) {
	s.mux.Handle(pattern, s.authenticate(handler))
}

// Handler returns the HTTP handler, security headers included.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Approvals returns the broker that opens browser approval requests.
func (s *Server) Approvals() *Approvals {
	return s.approvals
}

// ChatHubs returns the shared chat hub registry, so the coding agent service
// and the web chat routes see the same panes (spec 101).
func (s *Server) ChatHubs() *livechat.Hubs { return s.chats }

// Questions returns the broker that opens browser question requests.
func (s *Server) Questions() *Questions {
	return s.questions
}

// blockStepUp reports the step-up method of a hardline block request
// (API-HLF-004): "password_or_telegram" only when [web.remote] confirm_with
// allows a Telegram code and Telegram can deliver one right now, and
// "password" otherwise. The approval broker reads it through setConfirmWith,
// so a block card never offers a Telegram option that cannot be used.
func (s *Server) blockStepUp() string {
	if s.remoteConfig().ConfirmWith != core.WebRemoteConfirmPasswordOrTelegram {
		return core.WebRemoteConfirmPassword
	}
	if s.telegramOwnerMessenger() == nil || !s.telegramResetAvailable() {
		return core.WebRemoteConfirmPassword
	}
	return core.WebRemoteConfirmPasswordOrTelegram
}

// Start listens on the configured address and serves in the background.
// A listen error is returned before any request is served.
func (s *Server) Start(ctx context.Context) error {
	if !s.cfg.Enabled {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The daemon root context keeps turns alive after the HTTP request ends.
	if setter, ok := s.backend.(RootContextSetter); ok {
		setter.SetRootContext(ctx)
	}
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.mu.Lock()
	if s.srv != nil {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("web: server already started")
	}
	s.ln = ln
	s.srv = srv
	s.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("web: serve", "error", err)
		}
		s.closeDone()
	}()
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()
			_ = s.Shutdown(shutdownCtx)
		case <-s.done:
		}
	}()
	go s.runDropSweep(ctx)
	return nil
}

// Shutdown stops accepting requests and waits for active ones until ctx ends.
func (s *Server) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Signal the streams first so they can emit shutdown and return before
	// http.Server.Shutdown waits for them.
	s.closeStop()
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	var err error
	if srv != nil {
		err = srv.Shutdown(ctx)
	}
	s.closeWorkbenchRootWatchers()
	s.stopChatHubs()
	s.closeDone()
	return err
}

// Addr returns the bound address, or the configured address before Start.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	return s.cfg.Addr
}

func (s *Server) closeDone() {
	s.once.Do(func() { close(s.done) })
}

func (s *Server) closeStop() {
	s.stopOnce.Do(func() { close(s.stop) })
}

// stopping is closed when the server begins shutting down.
func (s *Server) stopping() <-chan struct{} {
	return s.stop
}

// SetHeartbeatInterval overrides the SSE heartbeat interval (tests).
func (s *Server) SetHeartbeatInterval(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		d = defaultHeartbeatInterval
	}
	s.heartbeat = d
}

// SetStreamPollInterval overrides the stored-event poll interval (tests).
func (s *Server) SetStreamPollInterval(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		d = defaultStreamPoll
	}
	s.poll = d
}

func (s *Server) heartbeatInterval() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heartbeat <= 0 {
		return defaultHeartbeatInterval
	}
	return s.heartbeat
}

func (s *Server) streamPollInterval() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.poll <= 0 {
		return defaultStreamPoll
	}
	return s.poll
}

// SetDropSweepDelay overrides the first workbench drops sweep delay (tests).
func (s *Server) SetDropSweepDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		d = defaultDropSweepDelay
	}
	s.dropSweepDelay = d
}

// SetDropSweepInterval overrides the workbench drops sweep interval (tests).
func (s *Server) SetDropSweepInterval(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		d = defaultDropSweepInterval
	}
	s.dropSweepInterval = d
}

func (s *Server) dropSweepSchedule() (time.Duration, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delay := s.dropSweepDelay
	if delay <= 0 {
		delay = defaultDropSweepDelay
	}
	interval := s.dropSweepInterval
	if interval <= 0 {
		interval = defaultDropSweepInterval
	}
	return delay, interval
}

// RootContextSetter is implemented by a Backend that runs turns on the daemon
// root context. Start calls it before serving.
type RootContextSetter interface {
	SetRootContext(context.Context)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /{$}", s.serveIndex)
	s.mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.HandlerFunc(s.serveAsset)))
	s.mux.HandleFunc("/", http.NotFound)
	// The auth endpoints of spec #18. state, claim, login, and the reset calls
	// are unauthenticated (an owner has no session yet); they keep the Host and
	// Origin checks.
	s.mux.Handle("GET /v1/auth/state", s.checkHost(http.HandlerFunc(s.handleAuthState)))
	s.mux.Handle("GET "+AppSignInPath, s.checkHost(http.HandlerFunc(s.handleAppSignIn)))
	s.mux.Handle("POST /v1/auth/claim", s.checkHost(s.checkOrigin(http.HandlerFunc(s.handleClaim))))
	s.mux.Handle("POST /v1/auth/login", s.checkHost(s.checkOrigin(http.HandlerFunc(s.handleLogin))))
	s.mux.Handle("POST /v1/auth/reset/telegram", s.checkHost(s.checkOrigin(http.HandlerFunc(s.handleResetTelegram))))
	s.mux.Handle("POST /v1/auth/reset/verify", s.checkHost(s.checkOrigin(http.HandlerFunc(s.handleResetVerify))))
	s.mux.Handle("POST /v1/auth/reset/restart", s.checkHost(s.checkOrigin(http.HandlerFunc(s.handleResetRestart))))
	s.mux.Handle("POST /v1/auth/password", s.authenticate(s.refuseRemote(http.HandlerFunc(s.handleChangePassword))))
	s.mux.Handle("POST /v1/auth/logout", s.authenticate(http.HandlerFunc(s.handleLogout)))
	s.mux.Handle("GET /v1/auth/session", s.checkHost(s.requireSession(http.HandlerFunc(s.handleSession))))
	s.mux.Handle("GET /v1/auth/sessions", s.authenticate(http.HandlerFunc(s.handleBrowserSessions)))
	s.mux.Handle("POST /v1/auth/sessions/revoke-others", s.authenticate(s.refuseRemote(http.HandlerFunc(s.handleRevokeOtherBrowsers))))
	// Spec 57 REQ-RA-025: end one session by its display id, or every remote
	// session.
	s.mux.Handle("POST /v1/auth/sessions/{id}/revoke", s.authenticate(http.HandlerFunc(s.handleRevokeSession)))
	s.mux.Handle("POST /v1/auth/sessions/revoke-remote", s.authenticate(http.HandlerFunc(s.handleRevokeRemoteSessions)))
	// Spec 57: the remote terminal control and settings routes (REQ-RA-032,
	// REQ-RA-060).
	s.registerRemoteControlRoutes()
	s.registerRemoteAPIRoutes()
	s.registerDashboardRoutes()
	s.registerUsageRoutes()
	s.registerMermaidRoutes()
	s.registerKnowledgeRoutes()
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Spec 68: only a remote (Tailscale Serve) request offers the web app
	// manifest, so only the phone can install Lana as an app. The local page
	// stays unchanged.
	if _, ok := remoteFromContext(r.Context()); ok {
		_, _ = w.Write(s.indexRemote)
		return
	}
	_, _ = w.Write(s.index)
}

// withManifestLink returns index with the spec 68 manifest link inserted right
// before its first </head>, so a remote (Tailscale Serve) request offers Lana
// as an installable web app. An index without </head> is returned unchanged,
// and the input slice is never modified.
func withManifestLink(index []byte) []byte {
	const link = "    <link rel=\"manifest\" href=\"/assets/manifest.json\">\n"
	i := bytes.Index(index, []byte("</head>"))
	if i < 0 {
		return index
	}
	out := make([]byte, 0, len(index)+len(link))
	out = append(out, index[:i]...)
	out = append(out, link...)
	out = append(out, index[i:]...)
	return out
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(s.assets, name)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), bytes.NewReader(data))
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// The Workbench file preview routes (spec 61) set their own sandbox
		// CSP in setPreviewHeaders (REQ-WP-006); the shell policy's
		// frame-ancestors 'none' must not be applied to them, so a same-origin
		// iframe can load the previewed page.
		if !isPreviewPath(r.URL.Path) {
			h.Set("Content-Security-Policy", s.contentSecurityPolicy())
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if isAPIPath(r.URL.Path) {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// contentSecurityPolicy is the shell policy. The Workbench page renders
// terminals with xterm.js, which injects <style> elements (style-src
// 'unsafe-inline') and opens a WebSocket to the same address (connect-src ws:
// and wss:, which Safari requires explicitly).
// img-src allows blob: and data: for images the web UI builds in the page,
// such as the FigCraft viewer's renders (spec 67).
func (s *Server) contentSecurityPolicy() string {
	addr := s.Addr()
	return "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; connect-src 'self' ws://" + addr + " wss://" + addr + "; frame-ancestors 'none'"
}

func isAPIPath(path string) bool {
	return path == "/v1" || strings.HasPrefix(path, "/v1/")
}

// normalizeAddr validates the loopback host and returns a net.Listen address.
func normalizeAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// Accept an unbracketed IPv6 literal such as "::1:18300".
		if i := strings.LastIndex(addr, ":"); i > 0 {
			host, port = addr[:i], addr[i+1:]
		} else {
			return "", fmt.Errorf("web: invalid addr %q: %v", addr, err)
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("web: invalid addr %q: port must be between 0 and 65535", addr)
	}
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", ErrNotLoopback
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// registerWebRoutes installs the web address save of API-WEB-029 behind the
// owner cookie and CSRF middleware. The audit route is in web/audit.go.
func (s *Server) registerWebRoutes() {
	s.Handle("PUT /v1/web", s.refuseRemote(http.HandlerFunc(s.handlePutWeb)))
}

type putWebResponse struct {
	Addr            string `json:"addr"`
	URL             string `json:"url"`
	Version         string `json:"version"`
	RestartRequired bool   `json:"restart_required"`
}

// webValidationError carries config.Check issues through the section writer,
// the same way providerValidationError does.
type webValidationError struct {
	issues []ConfigIssue
}

func (e *webValidationError) Error() string { return "config.toml is not valid" }

// handlePutWeb saves [web] addr through the section writer. The loopback rule
// of REQ-WEB-003 is checked before anything is written, and the new address
// applies after a restart (Q-028).
func (s *Server) handlePutWeb(w http.ResponseWriter, r *http.Request) {
	store := s.configStoreOrError(w)
	if store == nil {
		return
	}
	var body struct {
		Addr            string `json:"addr"`
		ExpectedVersion string `json:"expected_version"`
	}
	if !decodeJSONObject(w, r, configBodyLimit, &body) {
		return
	}
	addr, err := normalizeAddr(strings.TrimSpace(body.Addr))
	if err != nil {
		writeWebIssue(w, "web.addr", err.Error())
		return
	}
	if body.ExpectedVersion == "" {
		writeWebIssue(w, "expected_version", "expected_version is required")
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before web address save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return
	}
	if file.Version != body.ExpectedVersion {
		writeAPIError(w, http.StatusConflict, "stale_version", "config.toml changed since it was loaded")
		return
	}
	// Keep the other [web] key; only addr is part of the form.
	var document struct {
		Web struct {
			Enabled *bool `toml:"enabled"`
		} `toml:"web"`
	}
	if err := toml.Unmarshal(file.Raw, &document); err != nil {
		s.logger.Error("web: parse config before web address save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	var table strings.Builder
	table.WriteString("[web]\n")
	if document.Web.Enabled != nil {
		fmt.Fprintf(&table, "enabled = %t\n", *document.Web.Enabled)
	}
	fmt.Fprintf(&table, "addr = %q\n", addr)

	candidate, changed, err := webfiles.RewriteTable(r.Context(), webChecker(store), file.Raw, "[web]", table.String())
	if err != nil {
		s.writeWebSaveError(w, "save web address", err)
		return
	}
	if !bytes.Equal(candidate, file.Raw) {
		if err := store.ConfigWrite(r.Context(), candidate); err != nil {
			s.logger.Error("web: write config for web address save", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		s.auditSave("web.save", providerConfigPath(file, s.agentHome()), "web", changed)
	}
	writeJSON(w, http.StatusOK, putWebResponse{
		Addr:            addr,
		URL:             "http://" + addr,
		Version:         webfiles.ConfigVersion(candidate),
		RestartRequired: true,
	})
}

func webChecker(store ConfigStore) func(context.Context, []byte) error {
	return func(ctx context.Context, candidate []byte) error {
		issues, err := store.ConfigCheck(ctx, candidate)
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return &webValidationError{issues: issues}
		}
		return nil
	}
}

func (s *Server) writeWebSaveError(w http.ResponseWriter, operation string, err error) {
	var validation *webValidationError
	if errors.As(err, &validation) {
		writeWebIssues(w, validation.issues)
		return
	}
	s.logger.Error("web: "+operation, "error", err)
	writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}

func writeWebIssue(w http.ResponseWriter, key, message string) {
	writeWebIssues(w, []ConfigIssue{{Key: key, Message: message}})
}

func writeWebIssues(w http.ResponseWriter, issues []ConfigIssue) {
	details := make([]map[string]any, 0, len(issues))
	for _, issue := range issues {
		detail := map[string]any{"key": issue.Key, "field": issue.Key, "message": issue.Message}
		if issue.File != "" {
			detail["file"] = issue.File
		}
		details = append(details, detail)
	}
	writeAPIErrorDetails(w, http.StatusUnprocessableEntity, "validation_failed", "config.toml is not valid", details)
}
