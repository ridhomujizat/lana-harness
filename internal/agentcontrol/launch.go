package agentcontrol

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agyenv"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
)

// workbenchAgentLabel maps a coding agent setting id to the Workbench agent
// label the core and the livechat adapters use.
func workbenchAgentLabel(id string) string {
	switch id {
	case core.WorkbenchAgentClaudeCode:
		return "claude"
	case core.WorkbenchAgentCodex:
		return "codex"
	case core.WorkbenchAgentAntigravity:
		return "agy"
	case core.WorkbenchAgentCommandCode:
		return "cmd"
	case core.WorkbenchAgentOMP:
		return "omp"
	case core.WorkbenchAgentDSH:
		return "dsh"
	}
	return id
}

// shellQuote quotes one value for the shell with single quotes.
func shellQuote(value string) (string, error) {
	if strings.ContainsAny(value, "\x00\r\n") {
		return "", errors.New("value has a control character")
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'", nil
}

// launchArgs builds a command line from a base and flag/value pairs.
type launchArgs struct {
	parts []string
}

func (a *launchArgs) word(w string) {
	if w != "" {
		a.parts = append(a.parts, w)
	}
}

func (a *launchArgs) flagValue(flag, value string) error {
	if value == "" {
		return nil
	}
	q, err := shellQuote(value)
	if err != nil {
		return err
	}
	a.parts = append(a.parts, flag, q)
	return nil
}

func (a *launchArgs) String() string {
	return strings.Join(a.parts, " ")
}

func claudePermissionMode(permission string) string {
	switch permission {
	case "accept-edits":
		return "acceptEdits"
	case "plan":
		return "plan"
	case "auto":
		return "auto"
	case "bypass":
		return "bypassPermissions"
	default:
		return "default"
	}
}

func codexMode(permission string) (sandbox, approval string) {
	switch permission {
	case "read-only":
		return "read-only", "on-request"
	case "workspace-never":
		return "workspace-write", "never"
	case "bypass":
		return "danger-full-access", "never"
	default:
		return "workspace-write", "on-request"
	}
}

func agyMode(permission string) string {
	switch permission {
	case "accept-edits":
		return "accept-edits"
	case "plan":
		return "plan"
	case "auto":
		return "auto"
	case "bypass":
		return "bypass"
	default:
		return "accept-edits"
	}
}

// commandCodePermissionMode maps the Workbench permission setting of Command
// Code to its --permission-mode value. Command Code 1.100.3 has no "ask" value:
// its mode that asks for each command is "default".
func commandCodePermissionMode(permission string) string {
	switch permission {
	case "accept-edits", "plan", "dont-ask", "yolo":
		return permission
	default:
		return "default"
	}
}

func ompApprovalMode(permission string) string {
	switch permission {
	case "ask":
		return "always-ask"
	case "yolo":
		return "yolo"
	default:
		return "always-ask"
	}
}

// dshJournalFor is the journal file of one dsh coding agent under LANA_HOME.
func dshJournalFor(home, id string) string {
	return filepath.Join(home, "workbench", "dsh", id+".jsonl")
}

// launchForLocked builds the launch line, conversation id (when chosen by
// Lana) and account environment for a coding agent. resumed chooses the
// continue-conversation form when the tool has one.
func (s *Service) launchForLocked(rec *Record, resumed bool) (line, convID string, env []string, err error) {
	convID = rec.ConversationID
	var a launchArgs
	switch rec.Agent {
	case core.WorkbenchAgentClaudeCode:
		a.word("claude")
		if resumed && convID != "" {
			a.word("--resume")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		} else {
			if convID == "" {
				convID = newConversationID()
			}
			a.word("--session-id")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		}
		if err := a.flagValue("--model", rec.Model); err != nil {
			return "", "", nil, err
		}
		if err := a.flagValue("--permission-mode", claudePermissionMode(rec.Permission)); err != nil {
			return "", "", nil, err
		}
		if account := strings.TrimSpace(rec.Account); account != "" && account != core.ClaudeCodeProvider {
			cfg := s.providerLocked(account)
			dir := llmcall.ClaudeConfigDir(s.home, account, cfg)
			if dir != "" {
				env = append(env, "CLAUDE_CONFIG_DIR="+dir, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+dir)
			}
		}
	case core.WorkbenchAgentCodex:
		a.word("codex")
		if resumed {
			a.word("resume")
			if convID != "" {
				q, qerr := shellQuote(convID)
				if qerr != nil {
					return "", "", nil, qerr
				}
				a.word(q)
			} else {
				a.word("--last")
			}
		}
		if err := a.flagValue("-m", rec.Model); err != nil {
			return "", "", nil, err
		}
		sandbox, approval := codexMode(rec.Permission)
		a.word("-s")
		a.word(sandbox)
		a.word("-a")
		a.word(approval)
		if account := strings.TrimSpace(rec.Account); account != "" && account != core.CodexProvider {
			cfg := s.providerLocked(account)
			dir := llmcall.CodexHomeDir(s.home, account, cfg)
			if dir != "" {
				env = append(env, "CODEX_HOME="+dir)
			}
		}
	case core.WorkbenchAgentAntigravity:
		a.word("agy")
		if resumed && convID != "" {
			a.word("--conversation")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		}
		if err := a.flagValue("--model", rec.Model); err != nil {
			return "", "", nil, err
		}
		mode := agyMode(rec.Permission)
		if mode == "bypass" {
			a.word("--dangerously-skip-permissions")
		} else {
			if err := a.flagValue("--mode", mode); err != nil {
				return "", "", nil, err
			}
		}
		if account := strings.TrimSpace(rec.Account); account != "" && account != core.AntigravityKind {
			cfg := s.providerLocked(account)
			if home := llmcall.AntigravityHomeDir(s.home, account, cfg); home != "" {
				env = append(env,
					"HOME="+home,
					"USERPROFILE="+home,
					agyenv.FileTokenStorageName+"="+agyenv.FileTokenStorageValue,
					"AGY_CLI_DISABLE_AUTO_UPDATE=true",
					"GEMINI_API_KEY=",
					"GOOGLE_API_KEY=",
					"GOOGLE_APPLICATION_CREDENTIALS=",
					"GOOGLE_GENAI_USE_VERTEXAI=",
					"GOOGLE_CLOUD_PROJECT=",
					"GOOGLE_CLOUD_LOCATION=",
				)
			}
		}
	case core.WorkbenchAgentCommandCode:
		a.word("cmd")
		if resumed && convID != "" {
			a.word("--resume")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		}
		a.word("--trust")
		a.word("--skip-onboarding")
		a.word("--no-auto-update")
		if err := a.flagValue("-m", rec.Model); err != nil {
			return "", "", nil, err
		}
		perm := rec.Permission
		if perm == "" {
			perm = core.WorkbenchPermissionDefault(core.WorkbenchAgentCommandCode)
		}
		if err := a.flagValue("--permission-mode", commandCodePermissionMode(perm)); err != nil {
			return "", "", nil, err
		}
	case core.WorkbenchAgentOMP:
		a.word("omp")
		if err := a.flagValue("--profile", rec.Account); err != nil {
			return "", "", nil, err
		}
		if resumed && convID != "" {
			a.word("--resume")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		} else {
			if convID == "" {
				convID = newOMPID()
			}
			a.word("--session-id")
			q, qerr := shellQuote(convID)
			if qerr != nil {
				return "", "", nil, qerr
			}
			a.word(q)
		}
		if err := a.flagValue("--model", rec.Model); err != nil {
			return "", "", nil, err
		}
		if err := a.flagValue("--approval-mode", ompApprovalMode(rec.Permission)); err != nil {
			return "", "", nil, err
		}
	case core.WorkbenchAgentDSH:
		a.word("lana")
		a.word("workbench")
		a.word("dsh")
		if err := a.flagValue("--cwd", rec.Folder); err != nil {
			return "", "", nil, err
		}
		if err := a.flagValue("--model", rec.Model); err != nil {
			return "", "", nil, err
		}
		if resumed && convID != "" {
			if err := a.flagValue("--resume", convID); err != nil {
				return "", "", nil, err
			}
		}
		journal := dshJournalFor(s.home, rec.ID)
		if err := a.flagValue("--journal", journal); err != nil {
			return "", "", nil, err
		}
	default:
		return "", "", nil, fmt.Errorf("unknown coding agent %q", rec.Agent)
	}
	return a.String(), convID, env, nil
}
