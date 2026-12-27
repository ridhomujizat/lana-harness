package lana

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ridhomujizat/lana-harness/agent"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

var (
	// ErrProjectArchived refuses a project chat when the project is archived
	// (REQ-PJ-009).
	ErrProjectArchived = errors.New("project is archived")
	// ErrFolderMissing refuses a project chat when its folder no longer
	// exists (REQ-PJ-011).
	ErrFolderMissing = errors.New("project folder is missing")
	// ErrNotInProject refuses a project chat for an agent that is not the
	// project's lead, a member, or a team in its groups.
	ErrNotInProject = errors.New("agent is not in this project")
)

// errProjectStoreUnsupported is returned when the session store cannot move a
// session into a project.
var errProjectStoreUnsupported = errors.New("session store does not support setting a project")

// Projects returns the project store of the runtime, or nil when the runtime
// has no home or the store could not be opened (spec 94).
func (rt *Runtime) Projects() *projects.Store { return rt.projects }

// CreateProjectSession makes a top-level session in the project folder. The
// project must exist, be active, have its folder, and include the agent as
// lead, member, or group (spec 94, REQ-PJ-007).
func (rt *Runtime) CreateProjectSession(ctx context.Context, channel, address, agentName, projectID string) (core.SessionInfo, error) {
	if err := rt.closedError(); err != nil {
		return core.SessionInfo{}, err
	}
	if err := rt.drainError(); err != nil {
		return core.SessionInfo{}, err
	}
	if rt.projects == nil {
		return core.SessionInfo{}, projects.ErrNotFound
	}
	p, err := rt.projects.Get(projectID)
	if err != nil {
		return core.SessionInfo{}, err
	}
	if p.ArchivedAt != 0 {
		return core.SessionInfo{}, ErrProjectArchived
	}
	if !dirExists(p.Folder) {
		return core.SessionInfo{}, ErrFolderMissing
	}
	if !rt.projectHasAgent(p, agentName) {
		return core.SessionInfo{}, ErrNotInProject
	}
	if _, err := rt.routeAgent(agentName); err != nil {
		return core.SessionInfo{}, err
	}
	return rt.store.Create(ctx, core.NewSession{
		Agent:     agentName,
		Channel:   channel,
		Address:   address,
		Workspace: p.Folder,
		Project:   p.ID,
	})
}

// A team can change independently of its project. Keep old chats readable,
// but only dispatch new work while the entire group belongs to the project.
func (rt *Runtime) projectHasAgent(p projects.Project, agentName string) bool {
	team, isTeam := rt.Team(agentName)
	if !isTeam {
		return p.HasAgent(agentName)
	}
	for _, group := range p.Groups {
		if group == agentName {
			if !p.HasAgent(team.Lead) {
				return false
			}
			for _, member := range team.Members {
				if !p.HasAgent(member) {
					return false
				}
			}
			return true
		}
	}
	return false
}

// dirExists reports whether path is an existing directory.
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// attachRoot returns the folder a session's owner attachments live under: the
// project's attach root for a project session, else the session workspace
// (REQ-PJ-007).
func (rt *Runtime) attachRoot(info core.SessionInfo) string {
	if info.Project != "" && rt.projects != nil {
		if p, err := rt.projects.Get(info.Project); err == nil {
			return projects.AttachRoot(rt.projects, p)
		}
	}
	return info.Workspace
}

// AttachRoot is the exported form of attachRoot for the web backend.
func (rt *Runtime) AttachRoot(info core.SessionInfo) string { return rt.attachRoot(info) }

// CheckProjectSend rechecks project state and membership for existing chats.
func (rt *Runtime) CheckProjectSend(info core.SessionInfo) error {
	if info.Project == "" || rt.projects == nil {
		return nil
	}
	p, err := rt.projects.Get(info.Project)
	if err != nil {
		if errors.Is(err, projects.ErrNotFound) {
			return ErrFolderMissing
		}
		return err
	}
	if p.ArchivedAt != 0 {
		return ErrProjectArchived
	}
	if !dirExists(p.Folder) {
		return ErrFolderMissing
	}
	if !rt.projectHasAgent(p, info.Agent) {
		return ErrNotInProject
	}
	return nil
}

// SetSessionProject moves a session into a project, or out with "" (spec 94).
func (rt *Runtime) SetSessionProject(ctx context.Context, sessionID, project string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	setter, ok := rt.store.(core.SessionProjectSetter)
	if !ok {
		return errProjectStoreUnsupported
	}
	return setter.SetSessionProject(ctx, sessionID, project)
}

// SetSessionsProject moves multiple sessions into a project (or out with "")
// atomically when the store supports batch updates.
func (rt *Runtime) SetSessionsProject(ctx context.Context, sessionIDs []string, project string) error {
	if err := rt.closedError(); err != nil {
		return err
	}
	if setter, ok := rt.store.(core.SessionProjectBatchSetter); ok {
		return setter.SetSessionsProject(ctx, sessionIDs, project)
	}
	return errProjectStoreUnsupported
}

// AgentWorkspace returns the configured workspace of an agent (or team lead),
// normalized, or "" when none is configured. The web backend uses it for the
// agent desk.
func (rt *Runtime) AgentWorkspace(agentName string) string {
	cfg, ok := rt.agentConfig(agentName)
	if !ok || cfg.Workspace == "" {
		return ""
	}
	ws, err := normalizeWorkspace(cfg.Workspace)
	if err != nil {
		return cfg.Workspace
	}
	return ws
}

// projectRecentLimit is the most chats, and the most tasks, projectRecent
// lists.
const projectRecentLimit = 5

// projectRecent lists the project's other chats and its latest tasks for the
// turn <context> block. Every chat has its own history, so without this list an
// agent cannot tell what "the app you made earlier" is. The sessions of task
// workers get none: their brief says what to do.
func (rt *Runtime) projectRecent(ctx context.Context, info core.SessionInfo) string {
	if info.Channel == "orchestration" || info.ParentSessionID != "" {
		return ""
	}
	oneLine := func(text string) string {
		text = strings.Join(strings.Fields(text), " ")
		if runes := []rune(text); len(runes) > 120 {
			text = string(runes[:120]) + "…"
		}
		return text
	}
	var lines []string
	if rt.orchestration != nil {
		tasks, _, err := rt.orchestration.ListTasks(ctx, orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: info.Project}, orchestration.ListTasksFilter{})
		if err != nil {
			slog.Debug("project tasks for the prompt", "project", info.Project, "error", err)
		}
		sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt) })
		for _, task := range tasks[:min(len(tasks), projectRecentLimit)] {
			line := fmt.Sprintf("- task %s %q: %s", task.Key, oneLine(task.Title), task.State)
			switch {
			case task.IntegratedRef != "", task.CandidateWorktree != "" && task.CandidateWorktree == task.Workspace:
				line += "; the result is in the project folder"
			case task.CandidateWorktree != "":
				line += "; the result is not in the project folder yet, it is in " + task.CandidateWorktree
			}
			lines = append(lines, line)
		}
	}
	chats, err := rt.store.List(ctx, core.SessionFilter{
		Project: info.Project, ExcludeChannels: core.ChatHiddenChannels(), TopLevelOnly: true, Limit: projectRecentLimit + 1,
	})
	if err != nil {
		slog.Debug("project chats for the prompt", "project", info.Project, "error", err)
	}
	for _, chat := range chats {
		if chat.ID == info.ID || strings.TrimSpace(chat.Title) == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("- chat %q with %s: session_search session_id %s, around_seq %d", oneLine(chat.Title), chat.Agent, chat.ID, chat.LastSeq))
	}
	if len(lines) == 0 {
		return ""
	}
	return "recent work in this project (other chats, you do not remember them; read one when the owner refers to it):\n" + strings.Join(lines, "\n")
}

// projectPrompt builds the project part of a session's system prompt (spec 94,
// REQ-PJ-005, REQ-PJ-006). A session without a project gets the zero value.
func (rt *Runtime) projectPrompt(ctx context.Context, info core.SessionInfo) agent.ProjectPrompt {
	if info.Project == "" || rt.projects == nil {
		return agent.ProjectPrompt{}
	}
	p, err := rt.projects.Get(info.Project)
	if err != nil {
		return agent.ProjectPrompt{}
	}
	members := "none"
	if len(p.Members) > 0 {
		members = strings.Join(p.Members, ", ")
	}
	root := projects.AttachRoot(rt.projects, p)
	lines := []string{
		"# Project: " + p.Name,
		fmt.Sprintf("You are working in the project \"%s\" (folder %s).", p.Name, p.Folder),
		fmt.Sprintf("Lead: %s. Members: %s.", p.Lead, members),
		fmt.Sprintf("Files the owner sends in this project are saved under %s.", filepath.Join(root, attach.Dir)+"/"),
	}
	parts := []string{strings.Join(lines, "\n")}
	if p.Instructions.Source == "lana" && strings.TrimSpace(p.Instructions.Text) != "" {
		parts = append(parts, "## Instructions\n"+p.Instructions.Text)
	}
	if strings.TrimSpace(p.Instructions.Notes) != "" {
		parts = append(parts, "## Notes from the owner\n"+p.Instructions.Notes)
	}
	return agent.ProjectPrompt{
		Section:             strings.Join(parts, "\n"),
		Recent:              rt.projectRecent(ctx, info),
		DisableContextFiles: p.Instructions.Source == "lana",
	}
}
