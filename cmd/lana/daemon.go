package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/channels/telegram"
	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/browser"
	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/logring"
	"github.com/ridhomujizat/lana-harness/internal/selfupdate"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agenthook"
	"github.com/ridhomujizat/lana-harness/web"
)

// shutdownGrace is how long the daemon waits for channels after a stop signal.
const shutdownGrace = 10 * time.Second

// logBufferSize is the number of WARN+ log records the daemon keeps in memory
// for the dashboard (REQ-DSH-009).
const logBufferSize = 500

// openBrowser opens the sign-in link on start (REQ-WLG-001). It is a variable
// so tests can replace it and never start a real browser.
var openBrowser = browser.Open

func cmdDaemon(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "error: use lana daemon")
		return 2
	}
	level := slog.LevelInfo
	switch strings.ToLower(os.Getenv("LANA_LOG")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	// The buffer keeps the newest WARN+ records in memory for the dashboard
	// while the text handler still writes every record to stderr (REQ-DSH-009).
	logBuffer := logring.New(logBufferSize)
	slog.SetDefault(slog.New(logring.Handler(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}), logBuffer)))
	slog.Info("lana daemon starting", "version", version, "commit", commit, "build_date", buildDate)
	// The first SIGTERM/SIGINT starts a stop drain; the next forces it
	// (REQ-TFB-002).
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	return runDaemonWithLogs(context.Background(), os.Stderr, signals, logBuffer)
}

// runDaemon runs the daemon until ctx ends and returns the exit code
// (API-DMN-001). A caller that cancels ctx stops the daemon at once; the
// signal-driven drain lives in cmdDaemon (REQ-TFB-002).
func runDaemon(ctx context.Context, stderr io.Writer) int {
	return runDaemonWithLogs(ctx, stderr, nil, nil)
}

// runDaemonSignals runs the daemon without a log buffer. signals is the
// shutdown channel of cmdDaemon; nil means the caller cancels ctx instead.
func runDaemonSignals(ctx context.Context, stderr io.Writer, signals <-chan os.Signal) int {
	return runDaemonWithLogs(ctx, stderr, signals, nil)
}

// runDaemonWithLogs runs the daemon. logBuffer collects the daemon's WARN+
// records for the dashboard; nil disables the daemon log section.
func runDaemonWithLogs(ctx context.Context, stderr io.Writer, signals <-chan os.Signal, logBuffer *logring.Buffer) (code int) {
	errorf := func(code int, format string, args ...any) int {
		_, _ = fmt.Fprintf(stderr, "error: "+format+"\n", args...)
		return code
	}
	home, err := homeDir()
	if err != nil {
		return errorf(1, "%v", err)
	}
	lock, err := openDaemonLock(home)
	if err != nil {
		return errorf(1, "%v", err)
	}
	defer lock.release()

	// REQ-UPD-004: the first start after an update is a trial boot. A trial
	// boot that fails before it reports healthy, or a previous one that never
	// did, restores the backup and execs the previous binary.
	paths := selfupdate.Paths{Home: home}
	trial, pending, action := beginTrialBoot(paths, version, time.Now)
	switch action {
	case trialRollback:
		return rollbackUpdate(lock, stderr, paths, *pending, "the previous start of "+pending.To+" never reported healthy")
	case trialBusy:
		return errorf(1, "an update rollback is in progress; try again in a few seconds")
	}
	defer func() {
		if !trial.active() {
			return
		}
		if r := recover(); r != nil {
			code = rollbackUpdate(lock, stderr, paths, trial.pending, fmt.Sprintf("panic during start: %v", r))
		}
	}()
	var startup bytes.Buffer
	daemonStderr := stderr
	if trial != nil {
		// Keep the startup errors for the rollback reason.
		daemonStderr = io.MultiWriter(stderr, &startup)
	}
	code = runDaemonLocked(ctx, daemonStderr, signals, logBuffer, home, lock, trial)
	if code != 0 && trial.active() {
		reason := strings.TrimSpace(startup.String())
		if reason == "" {
			reason = fmt.Sprintf("the daemon exited with code %d", code)
		}
		return rollbackUpdate(lock, stderr, paths, trial.pending, lastLines(reason, 5))
	}
	return code
}

// lastLines keeps the last n lines of text.
func lastLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// runDaemonLocked runs the daemon once the lock is held. trial is the running
// trial boot, or nil; it is marked healthy once the web server serves and the
// channels run (REQ-UPD-004).
func runDaemonLocked(ctx context.Context, stderr io.Writer, signals <-chan os.Signal, logBuffer *logring.Buffer, home string, lock *daemonLock, trial *trialBoot) int {
	errorf := func(code int, format string, args ...any) int {
		_, _ = fmt.Fprintf(stderr, "error: "+format+"\n", args...)
		return code
	}
	restart := newRestartController(lock)

	// runCtx cancels turns and channels when the daemon stops or restarts.
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	result, err := config.Load(runCtx, config.Options{Home: home})
	if err != nil {
		var errs config.Errors
		if errors.As(err, &errs) {
			for _, item := range errs {
				_, _ = fmt.Fprintf(stderr, "error: %s\n", item.Error())
			}
			return 2
		}
		return errorf(2, "%v", err)
	}
	var webServer *web.Server
	if result.Config.Web.Enabled {
		webServer, err = web.New(web.Config{
			Addr:        result.Config.Web.Addr,
			Enabled:     true,
			Home:        home,
			Stderr:      stderr,
			OpenBrowser: result.Config.Web.OpenBrowser,
			Remote:      result.Config.Web.Remote,
		})
		if err != nil {
			return errorf(2, "%v", err)
		}
	}
	webStarted := false
	var stopDevices func()
	var webOnce sync.Once
	shutdownWeb := func(shutdownCtx context.Context) {
		if stopDevices != nil {
			stopDevices()
		}
		if webServer == nil || !webStarted {
			return
		}
		webOnce.Do(func() {
			if err := webServer.Shutdown(shutdownCtx); err != nil {
				slog.Warn("daemon: web server did not stop in time", "error", err)
			}
		})
	}

	raw, hasTelegram := result.Config.Channels["telegram"]
	var tgcfg telegram.Config
	if hasTelegram {
		tgcfg, err = telegram.ParseConfig(raw, result.Config.Routes)
		if err != nil {
			return errorf(2, "%v", err)
		}
	}
	// A disabled channel counts as no channel (REQ-DMN-003, REQ-DMN-005).
	telegramEnabled := hasTelegram && tgcfg.Enabled
	if !telegramEnabled && webServer == nil {
		if hasTelegram {
			return errorf(2, "no channel enabled; set [channels.telegram] enabled = true or enable [web]")
		}
		return errorf(2, "no channel configured; add [channels.telegram] to config.toml")
	}

	// The token is checked only when the channel is enabled (REQ-DMN-005). A
	// missing token keeps the web view running unless the web view is off
	// (REQ-DMN-006).
	token := ""
	tokenMissing := false
	if telegramEnabled {
		if secret, ok := result.Secrets.Lookup(tgcfg.TokenEnv); ok {
			token = strings.TrimSpace(secret.Reveal())
		}
		if token == "" {
			if webServer == nil {
				return errorf(2, "telegram: %s is not set", tgcfg.TokenEnv)
			}
			tokenMissing = true
			_, _ = fmt.Fprintf(stderr, "telegram: %s is not set; channel stays off until the daemon restarts with the token\n", tgcfg.TokenEnv)
		}
	}
	telegramActive := telegramEnabled && !tokenMissing

	var channel *telegram.Channel
	var rt *lana.Runtime
	router := &ApprovalRouter{
		sessionInfo: func(ctx context.Context, sessionID string) (core.SessionInfo, error) {
			if rt == nil {
				return core.SessionInfo{}, errors.New("runtime is not ready")
			}
			return rt.SessionInfo(ctx, sessionID)
		},
	}
	if telegramActive {
		router.telegram = func(ctx context.Context, req core.ApprovalRequest) core.ApprovalOutcome {
			if channel == nil {
				return core.OutcomeUnavailable
			}
			return channel.Approve(ctx, req)
		}
	}
	if webServer != nil {
		router.web = webServer.Approvals().Ask
	}
	questionRouter := &QuestionRouter{
		sessionInfo: func(ctx context.Context, sessionID string) (core.SessionInfo, error) {
			if rt == nil {
				return core.SessionInfo{}, errors.New("runtime is not ready")
			}
			return rt.SessionInfo(ctx, sessionID)
		},
	}
	if telegramActive {
		questionRouter.telegram = func(ctx context.Context, req core.QuestionRequest) core.QuestionOutcome {
			if channel == nil {
				return noQuestionResponder()
			}
			return channel.Ask(ctx, req)
		}
	}
	if webServer != nil {
		questionRouter.web = webQuestionResponder(webServer.Questions())
	}
	secretRouter := &SecretRouter{
		sessionInfo: func(ctx context.Context, sessionID string) (core.SessionInfo, error) {
			if rt == nil {
				return core.SessionInfo{}, errors.New("runtime is not ready")
			}
			return rt.SessionInfo(ctx, sessionID)
		},
	}
	if webServer != nil {
		secretRouter.web = webServer.SecretRequests()
	}
	fileRouter := &FileRouter{
		sessionInfo: func(ctx context.Context, sessionID string) (core.SessionInfo, error) {
			if rt == nil {
				return core.SessionInfo{}, errors.New("runtime is not ready")
			}
			return rt.SessionInfo(ctx, sessionID)
		},
	}
	if telegramActive {
		fileRouter.telegram = func(ctx context.Context, sessionID string, f core.SentFile) error {
			if channel == nil {
				return errors.New("telegram is not ready")
			}
			return channel.SendFile(ctx, sessionID, f)
		}
	}
	rt, _, _, _, err = runtimeFor(runCtx, home, "", router.Approve, lana.ApproveChannels("telegram", "web", "workflow"), lana.AskWith(questionRouter.Ask), lana.AskChannels("telegram", "web", "workflow"), lana.FileWith(fileRouter.Send), lana.SecretRequestWith(secretRouter.Request, "web", "workflow"), lana.DiscussionPostWith(func(ctx context.Context, sessionID, name, text string) {
		// REQ-RDS-033: a team session on Telegram shows every discussion
		// message; other channels read the events.
		if channel == nil || rt == nil {
			return
		}
		info, err := rt.SessionInfo(ctx, sessionID)
		if err != nil || info.Channel != "telegram" {
			return
		}
		if err := channel.SendDiscussion(ctx, sessionID, name, text); err != nil {
			slog.Warn("telegram: discussion post failed", "session_id", sessionID, "error", err)
		}
	}))
	if err != nil {
		return errorf(2, "%v", err)
	}
	defer func() { _ = rt.Close() }()

	// Spec 101: the coding agent tool and its notice layer share the Workbench
	// backend and chat hubs of the web server (or their own hubs when only
	// Telegram runs).
	wbBackend := newWorkbenchBackend(home)
	webStop := runCtx.Done()
	agentCore, stopAgentCore := newDaemonAgentCore(wbBackend, webServer, webStop)
	defer stopAgentCore()
	rt.SetAgentControlCore(agentCore)
	rt.StartAgentControl(runCtx)

	// REQ-PXA-012: back up every configured agent's spec 43 blob avatar as
	// avatar.blob.svg before spec 62 pixel avatars take over. Best-effort: a
	// failure is logged and the daemon continues.
	for _, agent := range rt.AgentNames() {
		renamed, err := agenthome.MigrateAvatarSVG(agenthome.Paths(home, agent))
		if err != nil {
			slog.Warn("daemon: back up blob avatar", "agent", agent, "error", err)
		} else if renamed {
			slog.Info("daemon: backed up blob avatar", "agent", agent)
		}
	}

	leases := newLeaseSet(rt)
	defer leases.releaseAll()
	// The drain gate refuses new turns while the daemon waits (REQ-TFB-002).
	drain := newDrainController(rt, daemonDrainTimeout)

	if telegramActive {
		channel = telegram.New(tgcfg, token, &daemonBackend{rt: rt, home: home, leases: leases})
		// REQ-WF-005, REQ-WF-008, API-WF-022: the owner answers workflow
		// decisions and commands in Telegram; the workflow notice tells them an
		// approval is waiting on the web.
		// API-CAL-017: /agenda is answered before the workflow chat commands.
		channel.SetWorkflowHooks(withAgendaCommand(rt, workflowHooks(rt), time.Now))
		rt.Workflows().SetNotifier(telegramWorkflowNotifier{ch: channel})
		// REQ-CAL-006, REQ-CAL-007, REQ-CAL-011: calendar messages, missed and
		// failed notices and the daily agenda go to the Telegram owner chat.
		rt.SetCalendarTelegram(calendarTelegramSender(channel))
		router.workflowNotice = telegramWorkflowNotice(channel)
		bot, err := channel.Start(runCtx)
		if errors.Is(err, telegram.ErrUnauthorized) {
			return errorf(2, "telegram: invalid bot token")
		}
		if err != nil {
			if runCtx.Err() != nil {
				return 0
			}
			return errorf(1, "telegram: %v", err)
		}
		_, _ = fmt.Fprintf(stderr, "telegram: polling as @%s\n", bot.Username)
	}

	var updates *updateService
	if webServer != nil {
		backend := newWebBackend(rt, home, leases, runCtx)
		backend.SetLogBuffer(logBuffer)
		// Spec 86 REQ-USG-008: the usage index folds new history in the
		// background as the daemon starts, so the first Home read is quick.
		backend.startUsageScan()
		// A background scan must not outlive the daemon: stop and join it on
		// the way out so no goroutine writes the index after shutdown.
		defer backend.stopUsageScan()
		backend.SetRestartController(restart)
		backend.SetDrainController(drain)
		webServer.SetBackend(backend)
		// REQ-WF-011, API-WF-001: the Workflows page reads the service and lists
		// its approval decisions under Needs attention.
		webServer.SetWorkflows(rt.Workflows())
		// Spec 99: durable project and standalone Workbench task orchestration.
		webServer.SetOrchestration(rt.Orchestration())
		// Spec #35: the Calendar page reads and changes the calendar service.
		webServer.SetCalendar(rt.Calendar())
		// REQ-CAL-012, API-CAL-012 … API-CAL-014: the Google Calendar link.
		if google := rt.CalendarGoogle(); google != nil {
			webServer.SetCalendarGoogle(google)
		}
		// Spec 98: the Google accounts whose Gmail, Drive, Docs and Sheets the
		// agents use.
		webServer.SetGoogle(googleBackend{Service: rt.Google(), rt: rt})
		webServer.SetToolbox(rt.Toolbox())
		// Spec 55: the Workbench page proxies the terminal core. The core is
		// started lazily on the first API call and is never stopped here, so
		// its sessions outlive the daemon (REQ-WB-002, REQ-WB-003).
		webServer.SetWorkbench(wbBackend)
		// Spec 101: coding agent routes and events (T-005).
		webServer.SetAgentControl(rt.AgentControl())
		// Spec 99: wire real Workbench pane control into all CLI executor adapters
		// (claude-code, codex, antigravity, command-code, dsh) while preserving
		// the native Lana agent runner (Round 2 Item D).
		wireDaemonOrchestrationWorkbench(rt, wbBackend)
		// Spec 69 REQ-WA-013, REQ-WA-014: manage the Claude Code hooks (the
		// SessionStart hook and the PreToolUse pre-edit hook) of every Claude
		// Code config folder the daemon knows. The hooks are installed only by
		// the owner's action; the Workbench shows an Install / Not now notice.
		// Only the main daemon on the owner's default home touches the real
		// Claude settings.
		// Spec 77 REQ-WRA-009: the same switch manages the agy hooks.json of
		// the owner's ~/.gemini/config and of every added Antigravity account
		// HOME, while agy is installed.
		webServer.SetAgentHook(web.AgentHookConfig{
			Binary:  lanaBinaryPath(),
			Folders: workbenchHookFolders(home, func() bool { return rt != nil && rt.AntigravityInstalled(context.Background()) }),
			Allowed: isDefaultLanaHome(home),
		})
		// Spec 97 REQ-MSY-050: Settings > Hooks sets up the coding agents,
		// under the same gate.
		webServer.SetCodingAgents(web.CodingAgentsConfig{
			Binary:  stableBinaryPath(lanaBinaryPath()),
			Agents:  memoryAgents(home, func() bool { return rt != nil && rt.AntigravityInstalled(context.Background()) }),
			Allowed: isDefaultLanaHome(home),
		})
		// Spec 77 REQ-WRA-001: every Router Claude Code account shares its
		// history, projects and user settings with the default Claude Code
		// folder, linked on save and once here, in the background. Like the
		// hooks above, only the main daemon (or one given its own
		// CLAUDE_CONFIG_DIR) links into the owner's Claude folder.
		// Spec 77 REQ-WRA-012: under the same gate, an account that never
		// signed in gets the default's .claude.json without its login keys.
		if claudeShareAllowed(home) {
			webServer.SetClaudeDefaultDir(defaultClaudeDir())
			webServer.SetClaudeDefaultJSON(defaultClaudeJSON())
			go shareClaudeAccounts(home, defaultClaudeDir(), defaultClaudeJSON())
		}
		// Spec 77 REQ-WRA-010 (experimental), REQ-WRA-011: every added
		// Antigravity account HOME shares its conversations and settings with
		// the owner's HOME, linked on create and save and once here, in the
		// background. Only the main daemon, or one started with
		// LANA_SHARE_HISTORY=1, links into the owner's ~/.gemini.
		if agyShareAllowed(home) {
			if ownerHome, err := os.UserHomeDir(); err == nil && ownerHome != "" {
				webServer.SetAntigravityShareHome(ownerHome)
				go shareAntigravityAccounts(home, ownerHome)
			}
		}
		// Spec 55 A5: agent-finished and agent-needs-you banners. The watcher
		// subscribes to a core the browser starts through the backend's onLive
		// hook, and to one already running at start; it never starts a core.
		notifyWatcher := newWorkbenchWatcher(rt.Notifications())
		// Spec 101: a Lana agent already wakes the chat for a controlled
		// session, so the desktop watcher skips it (the owner is not told twice).
		if ctl := rt.AgentControl(); ctl != nil {
			notifyWatcher.setControlledCheck(ctl.ControlledSession)
		}
		wbBackend.setOnLive(notifyWatcher.attach)
		go notifyWatcher.run(runCtx)
		if _, err := os.Stat(workbench.SocketPath(home)); err == nil {
			if client, err := workbench.Dial(runCtx, home); err == nil {
				notifyWatcher.attach(client)
			}
		}
		// Spec 60 REQ-WR-030: when a previous core left running sessions, start
		// the core in the background so they come back without a browser. The
		// daemon start is not delayed and a failure is only logged.
		if workbench.PendingRestore(home) {
			go func() {
				if _, err := wbBackend.conn(runCtx); err != nil {
					slog.Warn("workbench: restoring sessions", "error", err)
				}
			}()
		}
		// Spec #42: the menu bar app reads the notification bus from GET
		// /v1/local/events; the runtime feeds it replies and workflow runs,
		// the web brokers approvals and questions.
		webServer.SetNotifications(rt.Notifications())
		rt.StartNotifications(runCtx)
		// Refresh imported shared-memory notes from their source folders.
		go runMemorySync(runCtx, home)
		webServer.SetDaemonStore(backend)
		// Spec 36: the dashboard checks for, downloads, and installs updates.
		updates = newUpdateService(updateServiceOptions{
			Home:        home,
			Current:     version,
			Config:      result.Config.Update,
			Restarter:   backend,
			RestartCtl:  restart,
			Drain:       drain.status,
			WriteConfig: backend.writeUpdateConfig,
			Root:        runCtx,
		})
		backend.SetUpdateService(updates)
		webServer.SetUpdateStore(updates)
		webServer.SetSecretStore(backend)
		webServer.SetAgentFileStore(backend)
		webServer.SetSkillStore(backend)
		if telegramActive {
			webServer.SetTelegramStatus(telegramStatusFunc(tgcfg, true, channel))
			// Spec 57 REQ-RA-070: the same sender delivers reset codes and the
			// remote sign-in notice to the owner chats.
			resetSender := newTelegramResetSender(channel, tgcfg)
			webServer.SetTelegramResetSender(resetSender)
			webServer.SetTelegramOwnerMessenger(resetSender)
		} else {
			webServer.SetTelegramStatus(telegramStatusFunc(tgcfg, false, nil))
		}
		if code := startWeb(runCtx, webServer, stderr); code != 0 {
			return code
		}
		stopDevices = setupDevices(runCtx, home, result.Config.Devices, rt, webServer)
		// The local control secret lets `lana web reset-login` reach this
		// daemon without a browser session (API-WLG-008, REQ-WLG-006).
		localSecret, err := newLocalSecret()
		if err != nil {
			return errorf(1, "web: %v", err)
		}
		webServer.SetLocalSecret(localSecret)
		if err := writeDaemonSecret(home, webServer.Addr(), localSecret); err != nil {
			return errorf(1, "web: %v", err)
		}
		// REQ-WLG-001: open a sign-in link when no password is set or a reset
		// was requested. A plain restart-in-place satisfies neither and stays
		// quiet.
		webServer.OpenOnStart(openBrowser)
		webStarted = true
		// The secret file is removed on a stop. A restart in place replaces the
		// process image with syscall.Exec, so this defer does not run and the
		// new image rewrites the file.
		defer removeDaemonSecret(home)
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
			defer cancel()
			shutdownWeb(shutdownCtx)
		}()
	}

	// REQ-KNU-011, REQ-KNU-020: the daemon owns the knowledge upkeep loop. It
	// starts after the channels and stops with runCtx when the daemon does.
	rt.StartKnowledgeUpkeep(runCtx)

	// REQ-WF-003, REQ-WF-007: the daemon owns the workflow scheduler, durable
	// resume and event-trigger bridge. They start after the channels and stop
	// with runCtx when the daemon does.
	rt.StartWorkflows(runCtx)

	// Spec 99: start durable orchestration reconciliation and background scheduler.
	rt.StartOrchestration(runCtx)

	// Spec #35, REQ-CAL-006, REQ-CAL-007: the daemon owns the calendar
	// scheduler. It starts after the workflows, so moved slots can start runs.
	rt.StartCalendar(runCtx)

	// Spec 37, REQ-RTR-009: the daemon prunes router call records older than
	// 30 days, hourly. It stops with runCtx.
	rt.StartRouterUpkeep(runCtx)

	// restartNow runs the same shutdown as SIGTERM and then replaces the
	// process image. The daemon lock stays held (REQ-WEB-035).
	restartNow := func(done <-chan error) int {
		cancelRun()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		shutdownWeb(shutdownCtx)
		if done != nil {
			select {
			case err = <-done:
			case <-shutdownCtx.Done():
				slog.Warn("daemon: channels did not stop in time")
			}
		}
		cancel()
		leases.releaseAll()
		if err := rt.Close(); err != nil {
			slog.Warn("daemon: runtime did not stop cleanly", "error", err)
		}
		// An update restart installs the new binary here, with the store
		// idle, before the exec (spec 36).
		return restartExec(restart, lock, stderr)
	}

	// handleSignal starts a stop drain, forces a running one, and turns a
	// pending restart into a stop (REQ-TFB-002).
	handleSignal := func() {
		status := drain.status()
		switch {
		case status.State == drainIdle:
			drain.begin(drainStop)
		case status.Reason == drainStop:
			drain.force()
		default:
			// A restart drain is pending; a stop signal turns it into a stop.
			if drain.cancel() {
				drain.begin(drainStop)
			}
			drain.force()
		}
	}

	var done chan error
	if telegramActive {
		done = make(chan error, 1)
		go func() { done <- channel.Run(runCtx) }()
	}

	// REQ-UPD-004: the web server serves (or web is off) and the channels run,
	// so a trial boot is healthy now.
	trial.markHealthy()
	// REQ-UPD-001: the periodic release check stops with runCtx.
	if updates != nil {
		go updates.runPeriodic(runCtx)
	}

	// The web server and the channel keep running during a drain so new
	// messages get the draining reply; runCtx stops only after it completes.
drainLoop:
	for {
		select {
		case err = <-done:
			break drainLoop
		case <-ctx.Done():
			// The caller canceled the daemon without a signal; keep the old
			// immediate stop used by tests and embedders.
			break drainLoop
		case <-restart.requested():
			return restartNow(done)
		case <-drain.stoppingSignaled():
			if drain.status().Reason == drainRestart {
				return restartNow(done)
			}
			break drainLoop
		case <-signals:
			handleSignal()
		}
	}

	cancelRun()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	shutdownWeb(shutdownCtx)
	if telegramActive {
		select {
		case err = <-done:
		case <-shutdownCtx.Done():
			slog.Warn("daemon: channels did not stop in time")
			cancel()
			return 0
		}
	}
	cancel()
	if errors.Is(err, telegram.ErrUnauthorized) {
		return errorf(2, "telegram: invalid bot token")
	}
	if err != nil {
		return errorf(1, "%v", err)
	}
	return 0
}

// telegramStatusFunc builds the reader the daemon gives the web view
// (API-TG-007). A running channel reports its live snapshot; otherwise the
// state comes from the config and whether the token is present.
func telegramStatusFunc(cfg telegram.Config, tokenPresent bool, channel *telegram.Channel) func() web.TelegramStatus {
	return func() web.TelegramStatus {
		if channel != nil {
			return webTelegramStatus(channel.Status())
		}
		return webTelegramStatus(telegram.StatusFor(cfg, tokenPresent))
	}
}

// webTelegramStatus converts the channel snapshot into the web view model.
func webTelegramStatus(status telegram.Status) web.TelegramStatus {
	converted := web.TelegramStatus{
		State:         status.State,
		BotUsername:   status.BotUsername,
		ChatCount:     status.ChatCount,
		OwnerCount:    status.OwnerCount,
		PollingSince:  status.PollingSince,
		LastMessageAt: status.LastMessageAt,
		PendingChats:  make([]web.TelegramPendingChat, 0, len(status.PendingChats)),
	}
	for _, chat := range status.PendingChats {
		converted.PendingChats = append(converted.PendingChats, web.TelegramPendingChat{
			ChatID:    chat.ChatID,
			Type:      chat.Type,
			Name:      chat.Name,
			UserID:    chat.UserID,
			Username:  chat.Username,
			FirstSeen: chat.FirstSeen,
			LastSeen:  chat.LastSeen,
			Messages:  chat.Messages,
		})
	}
	return converted
}

// lanaBinaryPath is the absolute path of the running lana binary, with
// symlinks resolved, for the Claude Code hook command (REQ-WA-012).
func lanaBinaryPath() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "lana"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe
}

// isDefaultLanaHome reports whether home is the owner's default Lana home
// (~/.lana), so only the main daemon rewrites the real Claude settings. A dev,
// scratch or test daemon has another home and is left out (spec 69, task 3).
func isDefaultLanaHome(home string) bool {
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return false
	}
	return filepath.Clean(home) == filepath.Join(userHome, ".lana")
}

// claudeHookFolders returns the Claude Code config folders the SessionStart
// hook is installed into (REQ-WA-013): the daemon's own folder plus every
// configured Claude Code account. It reads the current config on every call, so
// an account added in the dashboard is picked up without a restart.
func claudeHookFolders(home string) func() []web.AgentHookFolder {
	return func() []web.AgentHookFolder {
		folders := make([]web.AgentHookFolder, 0, 1)
		seen := map[string]bool{}
		add := func(dir, account string) {
			if dir == "" {
				return
			}
			dir = filepath.Clean(dir)
			if seen[dir] {
				return
			}
			seen[dir] = true
			folders = append(folders, web.AgentHookFolder{Dir: dir, Account: account})
		}
		add(defaultClaudeDir(), core.ClaudeCodeProvider)
		for _, account := range claudeAccountFolders(home) {
			add(account.Dir, account.Account)
		}
		return folders
	}
}

// claudeAccountFolders returns the configured Claude Code accounts (every
// provider of kind claude-code, by name) with their config folders. A config
// that cannot be loaded has none.
func claudeAccountFolders(home string) []web.AgentHookFolder {
	result, err := config.Load(context.Background(), config.Options{Home: home})
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(result.Config.Providers))
	for name := range result.Config.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []web.AgentHookFolder
	for _, name := range names {
		cfg := result.Config.Providers[name]
		if cfg.Kind != core.ClaudeCodeKind {
			continue
		}
		if dir := llmcall.ClaudeConfigDir(home, name, cfg); dir != "" {
			out = append(out, web.AgentHookFolder{Dir: dir, Account: name})
		}
	}
	return out
}

// claudeShareAllowed reports whether this daemon links account folders into
// the default Claude Code folder (spec 77 REQ-WRA-001): the main daemon on the
// owner's default home, any daemon started with its own CLAUDE_CONFIG_DIR, or
// one started with LANA_SHARE_HISTORY=1 (the owner's explicit opt-in). Another
// dev, scratch or test daemon never moves files into the owner's ~/.claude.
func claudeShareAllowed(home string) bool {
	return isDefaultLanaHome(home) || shareHistoryOptIn() || strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")) != ""
}

// shareHistoryOptIn reports LANA_SHARE_HISTORY=1: the owner lets a scratch
// daemon link account history into the real Claude Code and agy folders
// (spec 77 REQ-WRA-001, REQ-WRA-010).
func shareHistoryOptIn() bool {
	return strings.TrimSpace(os.Getenv("LANA_SHARE_HISTORY")) == "1"
}

// agyShareAllowed reports whether this daemon links Antigravity account HOMEs
// into the owner's HOME (spec 77 REQ-WRA-010): the main daemon, or one started
// with LANA_SHARE_HISTORY=1.
func agyShareAllowed(home string) bool {
	return isDefaultLanaHome(home) || shareHistoryOptIn()
}

// workbenchHookFolders returns every folder the Workbench hook switch manages
// (spec 69, spec 77 REQ-WRA-009, spec 90 REQ-WCH-001): the Claude Code folders,
// then, while agyInstalled reports agy found, the agy config folders, then the
// Codex config folders.
func workbenchHookFolders(home string, agyInstalled func() bool) func() []web.AgentHookFolder {
	claude := claudeHookFolders(home)
	return func() []web.AgentHookFolder {
		folders := claude()
		if agyInstalled != nil && agyInstalled() {
			folders = append(folders, agyHookFolders(home)...)
		}
		return append(folders, codexHookFolders(home)...)
	}
}

// agyHookFolders returns the agy config folders (<HOME>/.gemini/config) the
// hook switch manages: the owner's, only on the main daemon (the gate of the
// default Claude Code folder), and every added Antigravity account HOME's.
func agyHookFolders(home string) []web.AgentHookFolder {
	var folders []web.AgentHookFolder
	seen := map[string]bool{}
	add := func(dir, account string) {
		dir = filepath.Clean(dir)
		if seen[dir] {
			return
		}
		seen[dir] = true
		folders = append(folders, web.AgentHookFolder{Dir: dir, Account: account, Kind: web.AgentHookAntigravity})
	}
	if isDefaultLanaHome(home) {
		if ownerHome, err := os.UserHomeDir(); err == nil && ownerHome != "" {
			add(agenthook.AgyConfigDir(ownerHome), core.AntigravityProvider)
		}
	}
	for _, account := range antigravityAccountHomes(home) {
		add(agenthook.AgyConfigDir(account.Dir), account.Account)
	}
	return folders
}

// antigravityAccountHomes returns the added Antigravity accounts (every
// provider of kind antigravity but the built-in one, by name) with their HOME
// in Dir. A config that cannot be loaded has none.
func antigravityAccountHomes(home string) []web.AgentHookFolder {
	result, err := config.Load(context.Background(), config.Options{Home: home})
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(result.Config.Providers))
	for name := range result.Config.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []web.AgentHookFolder
	for _, name := range names {
		cfg := result.Config.Providers[name]
		if cfg.Kind != core.AntigravityKind || name == core.AntigravityProvider {
			continue
		}
		if dir := llmcall.AntigravityHomeDir(home, name, cfg); dir != "" {
			out = append(out, web.AgentHookFolder{Dir: dir, Account: name, Kind: web.AgentHookAntigravity})
		}
	}
	return out
}

// codexHookFolders returns the Codex config folders (CODEX_HOME) the hook
// switch manages (spec 90 REQ-WCH-001): the owner's CODEX_HOME, only on the main
// daemon (the same gate as the owner's agy folder) and only when that folder
// exists, then every added Codex account's CODEX_HOME.
func codexHookFolders(home string) []web.AgentHookFolder {
	var folders []web.AgentHookFolder
	seen := map[string]bool{}
	add := func(dir, account string) {
		if dir == "" {
			return
		}
		dir = filepath.Clean(dir)
		if seen[dir] {
			return
		}
		seen[dir] = true
		folders = append(folders, web.AgentHookFolder{Dir: dir, Account: account, Kind: web.AgentHookCodex})
	}
	if isDefaultLanaHome(home) {
		if ownerHome := claudeshare.CodexOwnerHome(); ownerHome != "" {
			if info, err := os.Stat(ownerHome); err == nil && info.IsDir() {
				add(ownerHome, core.CodexProvider)
			}
		}
	}
	for _, account := range codexAccountHomes(home) {
		add(account.Dir, account.Account)
	}
	return folders
}

// codexAccountHomes returns the added Codex accounts (every provider of kind
// codex but the built-in one, by name) with their CODEX_HOME in Dir. A config
// that cannot be loaded has none.
func codexAccountHomes(home string) []web.AgentHookFolder {
	result, err := config.Load(context.Background(), config.Options{Home: home})
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(result.Config.Providers))
	for name := range result.Config.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []web.AgentHookFolder
	for _, name := range names {
		cfg := result.Config.Providers[name]
		if cfg.Kind != core.CodexKind || name == core.CodexProvider {
			continue
		}
		if dir := llmcall.CodexHomeDir(home, name, cfg); dir != "" {
			out = append(out, web.AgentHookFolder{Dir: dir, Account: name, Kind: web.AgentHookCodex})
		}
	}
	return out
}

// shareAntigravityAccounts links every added Antigravity account HOME's
// conversations and settings to ownerHome once (spec 77 REQ-WRA-010,
// REQ-WRA-011). A HOME that does not
// exist yet is skipped. Failures are only logged.
func shareAntigravityAccounts(home, ownerHome string) {
	if ownerHome == "" {
		return
	}
	for _, account := range antigravityAccountHomes(home) {
		report, err := claudeshare.LinkAntigravity(account.Dir, ownerHome, time.Now())
		if err != nil {
			slog.Warn("antigravity: share conversations with the owner HOME", "account", account.Account, "home", account.Dir, "error", err)
		}
		if report.Changed() {
			slog.Info("antigravity: shared conversations with the owner HOME", "account", account.Account, "home", account.Dir)
		}
	}
}

// shareClaudeAccounts links every configured Claude Code account folder to
// defaultDir once (spec 77 REQ-WRA-001) and gives an account that never signed
// in a copy of defaultJSON without its login keys (REQ-WRA-012). Failures are
// only logged.
func shareClaudeAccounts(home, defaultDir, defaultJSON string) {
	if defaultDir == "" && defaultJSON == "" {
		return
	}
	for _, account := range claudeAccountFolders(home) {
		if defaultDir != "" {
			report, err := claudeshare.Link(account.Dir, defaultDir, time.Now())
			if err != nil {
				slog.Warn("claude: share history with the default folder", "account", account.Account, "dir", account.Dir, "error", err)
			}
			if report.Changed() {
				slog.Info("claude: shared history with the default folder", "account", account.Account, "dir", account.Dir)
			}
		}
		if defaultJSON != "" {
			wrote, err := claudeshare.SeedClaudeJSON(account.Dir, defaultJSON)
			if err != nil {
				slog.Warn("claude: copy settings from the default account", "account", account.Account, "dir", account.Dir, "error", err)
			}
			if wrote {
				slog.Info("claude: copied settings from the default account", "account", account.Account, "dir", account.Dir)
			}
		}
	}
}

// defaultClaudeDir is the daemon's own Claude Code config folder: its
// CLAUDE_CONFIG_DIR, else ~/.claude.
func defaultClaudeDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(userHome, ".claude")
}

// defaultClaudeJSON is the daemon's own Claude Code global config file (spec
// 77 REQ-WRA-012): $CLAUDE_CONFIG_DIR/.claude.json, else ~/.claude.json.
func defaultClaudeJSON() string {
	explicit := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")) != ""
	return claudeshare.ClaudeJSONPath(defaultClaudeDir(), explicit)
}

// startWeb binds the web listener and prints the contract start line.
func startWeb(ctx context.Context, server *web.Server, stderr io.Writer) int {
	if err := server.Start(ctx); err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			_, _ = fmt.Fprintln(stderr, "error: web: address already in use")
		} else {
			_, _ = fmt.Fprintf(stderr, "error: web: %v\n", err)
		}
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "web: listening on http://%s\n", server.Addr())
	return 0
}

// daemonLock is the open $LANA_HOME/daemon.lock. Its flock keeps one daemon per
// home, and the descriptor survives an in-place restart (REQ-WEB-035).
type daemonLock struct {
	file *os.File
	path string
}

// lockDaemon takes $LANA_HOME/daemon.lock and writes the PID into it. It is the
// acquire-only form used by tests; the daemon uses openDaemonLock.
func lockDaemon(home string) (func(), error) {
	lock, err := acquireDaemonLock(home)
	if err != nil {
		return nil, err
	}
	return lock.release, nil
}

// openDaemonLock adopts the descriptor inherited across an in-place restart
// when LANA_RESTART_LOCK_FD is set, or takes daemon.lock otherwise.
func openDaemonLock(home string) (*daemonLock, error) {
	raw := os.Getenv(restartLockFDEnv)
	if raw == "" {
		return acquireDaemonLock(home)
	}
	// The new image owns the descriptor. Unset the variable so child processes
	// do not inherit it (design.md, Restart in place).
	_ = os.Unsetenv(restartLockFDEnv)
	fd, err := strconv.Atoi(raw)
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("invalid %s %q", restartLockFDEnv, raw)
	}
	return adoptDaemonLock(home, fd)
}

// acquireDaemonLock opens and flocks daemon.lock.
func acquireDaemonLock(home string) (*daemonLock, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(home, "daemon.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		data, _ := os.ReadFile(path)
		_ = file.Close()
		pid := strings.TrimSpace(string(data))
		if pid == "" {
			pid = "unknown"
		}
		return nil, fmt.Errorf("daemon already running (pid %s)", pid)
	}
	lock := &daemonLock{file: file, path: path}
	if err := lock.writePID(); err != nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
		return nil, err
	}
	return lock, nil
}

// adoptDaemonLock wraps the inherited flock descriptor without taking the lock
// again. It restores close-on-exec so tool processes do not inherit the lock.
func adoptDaemonLock(home string, fd int) (*daemonLock, error) {
	path := filepath.Join(home, "daemon.lock")
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		return nil, fmt.Errorf("invalid %s %d", restartLockFDEnv, fd)
	}
	lock := &daemonLock{file: file, path: path}
	if err := lock.check(); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("inherited daemon lock: %w", err)
	}
	if err := lock.writePID(); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := lock.setCloseOnExec(true); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("inherited daemon lock: %w", err)
	}
	return lock, nil
}

// check reports whether the lock descriptor is still open.
func (l *daemonLock) check() error {
	if l == nil || l.file == nil {
		return errors.New("daemon lock is not held")
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, l.file.Fd(), syscall.F_GETFD, 0); errno != 0 {
		return errno
	}
	return nil
}

// setCloseOnExec toggles FD_CLOEXEC on the lock descriptor.
func (l *daemonLock) setCloseOnExec(on bool) error {
	return setCloseOnExec(l.fd(), on)
}

func setCloseOnExec(fd int, on bool) error {
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if errno != 0 {
		return errno
	}
	if on {
		flags |= syscall.FD_CLOEXEC
	} else {
		flags &^= syscall.FD_CLOEXEC
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_SETFD, flags); errno != 0 {
		return errno
	}
	return nil
}

func (l *daemonLock) fd() int { return int(l.file.Fd()) }

func (l *daemonLock) writePID() error {
	_ = l.file.Truncate(0)
	_, err := l.file.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return err
}

func (l *daemonLock) release() {
	if l == nil || l.file == nil {
		return
	}
	_ = os.Remove(l.path)
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
}

// ApprovalRouter routes approval requests by the session's channel (G-2). It
// is the single responder passed to the runtime; a channel that is not
// configured, or whose lookup fails, is unavailable and fails closed.
type ApprovalRouter struct {
	sessionInfo func(context.Context, string) (core.SessionInfo, error)
	telegram    func(context.Context, core.ApprovalRequest) core.ApprovalOutcome
	web         func(context.Context, core.ApprovalRequest) core.ApprovalOutcome
	// workflowNotice sends a Telegram heads-up for a channel "workflow"
	// approval; the answer happens on the web (design §Wiring, REQ-WF-009).
	// It runs in a goroutine and never blocks the approval.
	workflowNotice func(ctx context.Context, req core.ApprovalRequest, info core.SessionInfo)
}

// Approve routes req to the responder of the session's channel.
func (r *ApprovalRouter) Approve(ctx context.Context, req core.ApprovalRequest) core.ApprovalOutcome {
	if r == nil || r.sessionInfo == nil {
		return core.OutcomeUnavailable
	}
	info, err := r.sessionInfo(ctx, req.SessionID)
	if err != nil {
		return core.OutcomeUnavailable
	}
	req.SessionID = info.ID
	switch info.Channel {
	case "telegram":
		if r.telegram != nil {
			return r.telegram(ctx, req)
		}
	case "web":
		if r.web != nil {
			return r.web(ctx, req)
		}
	case "workflow":
		// The owner answers on the web; Telegram only gets a heads-up, sent
		// off the approval path.
		if r.workflowNotice != nil {
			notice, request := r.workflowNotice, req
			go notice(context.WithoutCancel(ctx), request, info)
		}
		if r.web != nil {
			return r.web(ctx, req)
		}
	}
	return core.OutcomeUnavailable
}

// QuestionRouter routes question requests by the session's channel. It is the
// single responder passed to the runtime; a channel that is not configured, or
// whose lookup fails, is unavailable and fails closed.
type QuestionRouter struct {
	sessionInfo func(context.Context, string) (core.SessionInfo, error)
	telegram    func(context.Context, core.QuestionRequest) core.QuestionOutcome
	web         func(context.Context, core.QuestionRequest) core.QuestionOutcome
}

// Ask routes req to the responder of the session's channel.
func (r *QuestionRouter) Ask(ctx context.Context, req core.QuestionRequest) core.QuestionOutcome {
	if r == nil || r.sessionInfo == nil {
		return noQuestionResponder()
	}
	info, err := r.sessionInfo(ctx, req.SessionID)
	if err != nil {
		return noQuestionResponder()
	}
	req.SessionID = info.ID
	switch info.Channel {
	case "telegram":
		if r.telegram != nil {
			return r.telegram(ctx, req)
		}
	case "web", "workflow":
		// A workflow session's question is answered on the web (design §Wiring).
		if r.web != nil {
			return r.web(ctx, req)
		}
	}
	return noQuestionResponder()
}

// FileRouter delivers a file sent by the send_file tool to the session's
// channel (REQ-AGF-004). Telegram delivers the file; every other channel has
// nothing to do because the web chat reads the file/sent event from the
// stream.
type FileRouter struct {
	sessionInfo func(context.Context, string) (core.SessionInfo, error)
	telegram    func(ctx context.Context, sessionID string, f core.SentFile) error
}

// Send routes req to the channel of the session. A session without a bound
// channel, or a delivery error, becomes the tool's delivery note.
func (r *FileRouter) Send(ctx context.Context, req core.FileSendRequest) core.FileSendOutcome {
	if r == nil || r.sessionInfo == nil {
		return core.FileSendOutcome{}
	}
	info, err := r.sessionInfo(ctx, req.SessionID)
	if err != nil || info.Channel != "telegram" || r.telegram == nil {
		return core.FileSendOutcome{}
	}
	if err := r.telegram(ctx, info.ID, req.File); err != nil {
		slog.Warn("file delivery failed", "session", info.ID, "name", req.File.Name, "error", err)
		return core.FileSendOutcome{Note: "Telegram delivery failed: " + err.Error()}
	}
	return core.FileSendOutcome{}
}

// questionBroker is the web question broker as the router sees it.
type questionBroker interface {
	Ask(context.Context, core.QuestionRequest) (core.QuestionOutcome, error)
}

// webQuestionResponder adapts the web broker to the router's outcome-only
// signature. A broker error, like a missing responder, is no_responder.
func webQuestionResponder(broker questionBroker) func(context.Context, core.QuestionRequest) core.QuestionOutcome {
	return func(ctx context.Context, req core.QuestionRequest) core.QuestionOutcome {
		outcome, err := broker.Ask(ctx, req)
		if err != nil {
			return noQuestionResponder()
		}
		return outcome
	}
}

// secretBroker is the web secret request broker as the router sees it.
type secretBroker interface {
	Ask(context.Context, core.SecretRequest) (core.SecretOutcome, error)
}

// SecretRouter routes secret requests by the session's channel (spec 53). Web
// and workflow sessions show the secure card on the web; every other channel
// is unavailable. The secret request service already refuses Telegram and CLI
// sessions before any event, so this is the second, fail-closed check.
type SecretRouter struct {
	sessionInfo func(context.Context, string) (core.SessionInfo, error)
	web         secretBroker
}

// Request routes req to the web broker for a web or workflow session.
func (r *SecretRouter) Request(ctx context.Context, req core.SecretRequest) core.SecretOutcome {
	unavailable := core.SecretOutcome{Status: core.SecretStatusUnavailable, Reason: "no_responder"}
	if r == nil || r.sessionInfo == nil || r.web == nil {
		return unavailable
	}
	info, err := r.sessionInfo(ctx, req.SessionID)
	if err != nil {
		return unavailable
	}
	switch info.Channel {
	case "web", "workflow":
		outcome, err := r.web.Ask(ctx, req)
		if err != nil {
			return unavailable
		}
		return outcome
	}
	return unavailable
}

// daemonBackend adapts *lana.Runtime to the Telegram channel port.
type daemonBackend struct {
	rt     *lana.Runtime
	home   string
	leases *leaseSet
}

func (b *daemonBackend) ActiveAgent(ctx context.Context, address string) (string, error) {
	return b.rt.ActiveAgent(ctx, "telegram", address)
}

func (b *daemonBackend) ChatSession(ctx context.Context, address, agent string) (core.SessionInfo, error) {
	return b.rt.ChannelSession(ctx, "telegram", address, agent)
}

func (b *daemonBackend) NewSession(ctx context.Context, address, agent string) (core.SessionInfo, error) {
	return b.rt.CreateChannelSession(ctx, "telegram", address, agent)
}

func (b *daemonBackend) Lease(ctx context.Context, sessionID string) error {
	return b.leases.ensure(ctx, sessionID)
}

func (b *daemonBackend) SessionInfo(ctx context.Context, sessionID string) (core.SessionInfo, error) {
	return b.rt.SessionInfo(ctx, sessionID)
}

func (b *daemonBackend) RunTurn(ctx context.Context, sessionID, prompt string, attachments ...string) (telegram.TurnResult, error) {
	// The runtime turn does not follow ctx; cancel it explicitly when ctx ends (shutdown).
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			_ = b.rt.Cancel(context.Background(), sessionID)
		case <-finished:
		}
	}()
	result, err := b.rt.Run(ctx, lana.Request{Prompt: prompt, SessionID: sessionID, Attachments: attachments})
	return telegram.TurnResult{
		Text: result.Text, StopReason: result.StopReason,
		InputTokens: int64(result.Usage.InputTokens), OutputTokens: int64(result.Usage.OutputTokens),
	}, err
}

func (b *daemonBackend) Send(ctx context.Context, sessionID, text string, attachments ...string) error {
	return b.rt.Send(ctx, sessionID, text, attachments...)
}

// CanContinue reports why a continue turn may not start (API-TFB-003). The
// Telegram callback answers a press with the returned message.
func (b *daemonBackend) CanContinue(ctx context.Context, sessionID string) error {
	return b.rt.CanContinue(ctx, sessionID)
}

// ContinueTurn runs a continue turn for the session and blocks until it ends
// (API-TFB-005).
func (b *daemonBackend) ContinueTurn(ctx context.Context, sessionID string) (telegram.TurnResult, error) {
	// The runtime turn does not follow ctx; cancel it explicitly when ctx ends
	// (shutdown or a /cancel press).
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			_ = b.rt.Cancel(context.Background(), sessionID)
		case <-finished:
		}
	}()
	result, err := b.rt.Continue(ctx, sessionID)
	return telegram.TurnResult{
		Text: result.Text, StopReason: result.StopReason,
		InputTokens: int64(result.Usage.InputTokens), OutputTokens: int64(result.Usage.OutputTokens),
	}, err
}

func (b *daemonBackend) Cancel(ctx context.Context, sessionID string) error {
	return b.rt.Cancel(ctx, sessionID)
}

func (b *daemonBackend) SubscribeLive(ctx context.Context, sessionID string) (*core.Subscription[core.LiveFrame], error) {
	return b.rt.SubscribeLive(ctx, sessionID)
}

func (b *daemonBackend) Compact(ctx context.Context, sessionID string) (int64, int64, error) {
	result, err := b.rt.Compact(ctx, sessionID)
	return result.TokensBefore, result.TokensAfter, err
}

func (b *daemonBackend) Memory(agent string) ([]string, []string, error) {
	paths := agenthome.Paths(b.home, agent)
	user, err := agenthome.ReadEntries(agenthome.SharedUser(b.home))
	if err != nil {
		return nil, nil, err
	}
	memory, err := agenthome.ReadEntries(paths.Memory)
	return user, memory, err
}

func (b *daemonBackend) Policy(ctx context.Context, sessionID string) (string, error) {
	policy, err := b.rt.Policy(ctx, sessionID)
	return string(policy), err
}

func (b *daemonBackend) MCPStatus(agent string) []core.MCPServerStatus {
	return b.rt.MCPStatus(agent)
}

func (b *daemonBackend) Skills(agent string) []agenthome.Skill {
	return b.rt.Skills(agent)
}

// SaveKnowledge stores a Telegram /save item as a knowledge source and starts
// its compile (REQ-KNU-012, API-KNU-002).
func (b *daemonBackend) SaveKnowledge(ctx context.Context, address, agent string, item telegram.SaveItem) (string, bool, error) {
	result, err := b.rt.IngestKnowledge(ctx, lana.KnowledgeSave{
		Address: address,
		Channel: "telegram",
		Agent:   agent,
		Title:   item.Title,
		Ext:     item.Ext,
		Data:    item.Data,
		URL:     item.URL,
		Text:    item.Text,
	})
	if err != nil {
		return "", false, err
	}
	return result.Path, result.Duplicate, nil
}

func (b *daemonBackend) AgentNames() []string           { return b.rt.AgentNames() }
func (b *daemonBackend) AgentModel(agent string) string { return b.rt.AgentModel(agent) }

// KnowledgeStatus implements web.KnowledgeBackend by delegating to the runtime
// (API-KNU-003, REQ-KNU-040).
func (b *daemonBackend) KnowledgeStatus(ctx context.Context) (core.KnowledgeStatus, error) {
	return b.rt.KnowledgeStatus(ctx)
}

// KnowledgeReport implements web.KnowledgeBackend (API-KNU-004).
func (b *daemonBackend) KnowledgeReport(ctx context.Context) (web.KnowledgeReport, error) {
	report, err := b.rt.KnowledgeReport(ctx)
	if err != nil {
		return web.KnowledgeReport{}, err
	}
	return web.KnowledgeReport{Path: report.Path, Markdown: report.Markdown}, nil
}

// KnowledgeUpload implements web.KnowledgeBackend (API-KNU-005).
func (b *daemonBackend) KnowledgeUpload(ctx context.Context, name string, data []byte) (string, error) {
	return b.rt.KnowledgeUpload(ctx, name, data)
}

// KnowledgeConsolidate implements web.KnowledgeBackend (API-KNU-006).
func (b *daemonBackend) KnowledgeConsolidate(ctx context.Context) error {
	return knowledgeConsolidateError(b.rt.KnowledgeConsolidate(ctx))
}

// Draining reports the runtime gate so the Telegram text path refuses new
// turns while the daemon shuts down (REQ-TFB-002, API-TFB-008).
func (b *daemonBackend) Draining() bool { return b.rt.Draining() }

var _ telegram.Backend = (*daemonBackend)(nil)
var _ telegram.KnowledgeSaver = (*daemonBackend)(nil)
var _ web.KnowledgeBackend = (*daemonBackend)(nil)
