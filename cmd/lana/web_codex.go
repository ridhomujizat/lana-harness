package main

import (
	"context"
	"errors"
	"os/exec"

	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/providers/codex"
	"github.com/ridhomujizat/lana-harness/router"
	"github.com/ridhomujizat/lana-harness/web"
)

// ChatGPT (Codex) accounts for the dashboard (spec 87 REQ-CDX-008, REQ-CDX-009):
// webBackend implements web.CodexBackend with the runtime.

var _ web.CodexBackend = (*webBackend)(nil)

// errCodexUnavailable answers a Codex call without a runtime.
var errCodexUnavailable = errors.New("the lana runtime is not available")

// codexUsageErrorRunes caps the stored usage or login error.
const codexUsageErrorRunes = 300

// codexSignInJSON converts the runtime's sign-in state to the page's.
func codexSignInJSON(state lana.CodexSignIn) web.CodexSignInStatus {
	out := web.CodexSignInStatus{State: state.State, URL: state.URL, Code: state.Code, Error: state.Error}
	if out.State == "" {
		out.State = web.CodexSignInIdle
	}
	return out
}

func codexSignInError(err error) error {
	if errors.Is(err, lana.ErrCodexSignInRunning) {
		return web.ErrCodexSignInRunning
	}
	return err
}

// CodexInstalled implements web.CodexBackend: the codex binary on PATH
// (REQ-CDX-009).
func (b *webBackend) CodexInstalled(context.Context) bool {
	_, err := exec.LookPath("codex")
	return err == nil
}

// StartCodexSignIn implements web.CodexBackend.
func (b *webBackend) StartCodexSignIn(ref web.CodexAccountRef) (web.CodexSignInStatus, error) {
	if b.rt == nil {
		return web.CodexSignInStatus{State: web.CodexSignInIdle}, errCodexUnavailable
	}
	state, err := b.rt.StartCodexSignIn(core.RuntimeAccount{Name: ref.Name, Home: ref.Home})
	return codexSignInJSON(state), codexSignInError(err)
}

// CodexSignInState implements web.CodexBackend.
func (b *webBackend) CodexSignInState(name string) web.CodexSignInStatus {
	if b.rt == nil {
		return web.CodexSignInStatus{State: web.CodexSignInIdle}
	}
	return codexSignInJSON(b.rt.CodexSignInState(name))
}

// CancelCodexSignIn implements web.CodexBackend.
func (b *webBackend) CancelCodexSignIn(name string) web.CodexSignInStatus {
	if b.rt == nil {
		return web.CodexSignInStatus{State: web.CodexSignInIdle}
	}
	return codexSignInJSON(b.rt.CancelCodexSignIn(name))
}

// ForgetCodexAccount implements web.CodexBackend.
func (b *webBackend) ForgetCodexAccount(name string) {
	if b.rt != nil {
		b.rt.ForgetCodexAccount(name)
	}
}

// CodexStatus implements web.CodexBackend (API): every account, the built-in
// "codex" first. E-mail and plan come from auth.json, the windows from the
// router's stored limits (REQ-CDX-007). No token or account id is read into
// the row.
func (b *webBackend) CodexStatus(ctx context.Context) (web.CodexStatus, error) {
	out := web.CodexStatus{Accounts: []web.CodexAccountStatus{}}
	if b.rt == nil {
		return out, nil
	}
	r := b.rt.Router()
	if r == nil {
		return out, nil
	}
	cfg := r.Config()
	snapshots := map[string]router.LimitSnapshot{}
	for _, snap := range r.Limits(ctx, false) {
		snapshots[snap.Provider] = snap
	}
	names := []string{core.CodexProvider}
	for name, pc := range cfg.Providers {
		if name == core.CodexProvider || pc.Kind != core.CodexKind {
			continue
		}
		names = append(names, name)
	}
	for _, name := range names {
		out.Accounts = append(out.Accounts, codexAccountRow(name, cfg.Providers[name], b.home, snapshots[name]))
	}
	return out, nil
}

// codexAccountRow is one row of GET /v1/router/codex.
func codexAccountRow(name string, pc core.ProviderConfig, lanaHome string, snap router.LimitSnapshot) web.CodexAccountStatus {
	home := llmcall.CodexHomeDir(lanaHome, name, pc)
	row := web.CodexAccountStatus{
		Name: name, Label: pc.Label, Home: home, Builtin: name == core.CodexProvider,
		Disabled: pc.Disabled, Pool: pc.InPool(), Priority: codexPriority(name, pc),
		Windows: []web.CodexWindow{},
	}
	info, err := codex.NewAuth(home, codex.AuthOptions{}).Account()
	if err != nil {
		row.Error = truncateRunes(err.Error(), codexUsageErrorRunes)
	} else {
		row.SignedIn, row.Email, row.Plan = info.SignedIn, info.Email, info.Plan
	}
	row.Windows = codexWindows(snap)
	return row
}

// codexPriority is the account's pool priority: its own, else 0 for the
// built-in account and 100 for the others (REQ-PAF-001).
func codexPriority(name string, pc core.ProviderConfig) int {
	if pc.Priority != nil {
		return *pc.Priority
	}
	if name == core.CodexProvider {
		return router.BuiltinPoolPriority
	}
	return router.AccountPoolPriority
}

// codexWindows converts a limit snapshot's windows to the page's entries.
func codexWindows(snap router.LimitSnapshot) []web.CodexWindow {
	out := make([]web.CodexWindow, 0, len(snap.Windows))
	for _, window := range snap.Windows {
		label := window.Label
		if label == "" {
			label = window.Type
		}
		row := web.CodexWindow{Label: label}
		if window.Utilization != nil {
			used := *window.Utilization * 100
			row.UsedPercent = &used
		}
		if window.ResetsAt != nil {
			at := window.ResetsAt.UTC()
			row.ResetsAt = &at
		}
		out = append(out, row)
	}
	return out
}

// RefreshCodexUsage implements web.CodexBackend (REQ-CDX-007): it calls the
// account adapter's FetchBalance, stores the result in the router's limits,
// and answers the account's row.
func (b *webBackend) RefreshCodexUsage(ctx context.Context, ref web.CodexAccountRef) (web.CodexAccountStatus, error) {
	if b.rt == nil {
		return web.CodexAccountStatus{}, errCodexUnavailable
	}
	r := b.rt.Router()
	if r == nil {
		return web.CodexAccountStatus{}, web.ErrRouterUnavailable
	}
	pc, ok := r.Config().Providers[ref.Name]
	if !ok || (pc.Kind != core.CodexKind && ref.Name != core.CodexProvider) {
		return web.CodexAccountStatus{}, web.ErrRouterUnknownProvider
	}
	home := ref.Home
	if home == "" {
		home = llmcall.CodexHomeDir(b.home, ref.Name, pc)
	}
	adapter, err := codex.NewAdapter(ref.Name, codex.Config{Home: home})
	if err != nil {
		return web.CodexAccountStatus{}, err
	}
	update, err := adapter.FetchBalance(ctx)
	if err != nil {
		message := truncateRunes(err.Error(), codexUsageErrorRunes)
		r.UpdateLimits(router.LimitUpdate{Provider: ref.Name, Kind: core.CodexKind, Error: &message})
	} else {
		r.UpdateLimits(update)
	}
	status, statusErr := b.CodexStatus(ctx)
	if statusErr == nil {
		for _, row := range status.Accounts {
			if row.Name == ref.Name {
				return row, nil
			}
		}
	}
	return codexAccountRow(ref.Name, pc, b.home, router.LimitSnapshot{}), nil
}
