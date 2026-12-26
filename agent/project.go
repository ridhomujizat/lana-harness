package agent

import (
	"context"

	"github.com/ridhomujizat/lana-harness/core"
)

// ProjectPrompt is the project part of a chat's system prompt (spec 94,
// REQ-PJ-006). Section is empty when the session has no project.
type ProjectPrompt struct {
	// Section is the rendered project section: the project and its folder,
	// its lead and members, and where its attachments live.
	Section string
	// Recent lists the project's other chats and its tasks. It goes into the
	// turn <context> block when it changed since the session's last turn, so a
	// new chat knows the work done in the others.
	Recent string
	// DisableContextFiles is set for the instructions source "lana": the
	// project chat gets no context-file discovery (REQ-PJ-005).
	DisableContextFiles bool
}

// SetProjectHooks installs the project hooks the runtime sets at boot (spec
// 94). The prompt hook renders the project part of a chat's system prompt;
// attachRoot names the directory the session's owner attachments are resolved
// from, or "" to use the session workspace (REQ-PJ-007).
func (r *Registry) SetProjectHooks(prompt func(ctx context.Context, info core.SessionInfo) ProjectPrompt, attachRoot func(info core.SessionInfo) string) {
	r.projectMu.Lock()
	r.projectPrompt = prompt
	r.projectAttach = attachRoot
	r.projectMu.Unlock()
}

// projectHooks returns the installed project hooks, either of which may be nil.
func (r *Registry) projectHooks() (func(context.Context, core.SessionInfo) ProjectPrompt, func(core.SessionInfo) string) {
	r.projectMu.Lock()
	defer r.projectMu.Unlock()
	return r.projectPrompt, r.projectAttach
}

// projectPromptFor returns the project part of a session's system prompt. A
// registry without a prompt hook yields the zero value.
func (r *Registry) projectPromptFor(ctx context.Context, info core.SessionInfo) ProjectPrompt {
	prompt, _ := r.projectHooks()
	if prompt == nil {
		return ProjectPrompt{}
	}
	return prompt(ctx, info)
}

// attachmentRoot returns the directory the session's owner attachments are
// resolved from: the attachRoot hook when it names one, else the session
// workspace (REQ-PJ-007).
func (r *Registry) attachmentRoot(info core.SessionInfo) string {
	_, attachRoot := r.projectHooks()
	if attachRoot != nil {
		if root := attachRoot(info); root != "" {
			return root
		}
	}
	return info.Workspace
}

// joinNonEmpty joins a and b with a blank line between them, skipping the
// empty one.
func joinNonEmpty(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "\n\n" + b
	}
}
