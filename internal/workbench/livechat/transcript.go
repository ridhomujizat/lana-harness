package livechat

import (
	"os"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

// resumingChat finds the conversation a restored pane is about to resume: the
// pane is still its login shell (Agent is ""), but the core already names the
// conversation (spec 89). The chat shows it at once instead of waiting for the
// agent to start. It reports false for any other pane, and for a conversation
// with no transcript.
func resumingChat(sess workbench.Session, home string) (agent string, conv claudechat.Conversation, ok bool) {
	agent = sess.ConversationAgent
	if sess.Agent != "" || sess.State == "exited" || sess.ConversationID == "" ||
		agent == "" || agent != sess.ResumedAgent || !Supported(agent) {
		return "", claudechat.Conversation{}, false
	}
	conv, _ = adapterFor(agent).Resuming(sess, home)
	if conv.Path == "" {
		return "", claudechat.Conversation{}, false
	}
	return agent, conv, true
}

// Snapshot builds a full chat snapshot from the transcript (REQ-WC-003,
// REQ-WC-013, REQ-WC-015). Live stays nil; the caller fills it from a running
// hub.
func Snapshot(sess workbench.Session, home string) ChatUpdate {
	up := ChatUpdate{Agent: sess.Agent, Reset: true}
	agent, conv, ok := resumingChat(sess, home)
	if ok {
		up.Agent = agent
	} else {
		switch {
		case sess.Agent == "":
			up.Reason = "no_agent"
			return up
		case !Supported(sess.Agent):
			up.Reason = "unsupported_agent"
			return up
		}
		conv, ok = Locate(sess.Agent, sess, home)
		if !ok || conv.Path == "" {
			up.Reason = "waiting"
			return up
		}
	}
	tr := OpenTranscript(up.Agent, conv.Path, conv.Cwd)
	_, _, _ = tr.Poll()
	items, truncated := tr.Snapshot(snapshotItems)
	meta := tr.Meta()
	up.Available = true
	up.Conversation = conversationUpdate(conv, home)
	up.Items = items
	up.TruncatedBefore = truncated
	up.Meta = &meta
	return up
}

// Page returns the items before one item id (REQ-WC-015).
func Page(sess workbench.Session, home, before string) ChatUpdate {
	up := ChatUpdate{Agent: sess.Agent}
	agent, conv, ok := resumingChat(sess, home)
	if ok {
		up.Agent = agent
	} else {
		conv, ok = Locate(sess.Agent, sess, home)
	}
	if !ok || conv.Path == "" {
		up.Reason = "waiting"
		return up
	}
	tr := OpenTranscript(up.Agent, conv.Path, conv.Cwd)
	_, _, _ = tr.Poll()
	items, more := tr.Before(before, pageItems)
	up.Available = true
	up.Conversation = conversationUpdate(conv, home)
	up.Items = items
	up.TruncatedBefore = more
	return up
}

// conversationUpdate turns a located conversation into its chat form, with the
// home directory replaced by "~" in the path.
func conversationUpdate(conv claudechat.Conversation, home string) *Conversation {
	return &Conversation{
		ID:      conv.SessionID,
		Path:    chatPath(conv.Path, home),
		Started: conv.Started,
	}
}

// chatPath replaces a leading home directory with "~".
func chatPath(path, home string) string {
	if home == "" || path == "" || !strings.HasPrefix(path, home) {
		return path
	}
	rest := strings.TrimPrefix(path, home)
	if rest == "" {
		return "~"
	}
	if strings.HasPrefix(rest, string(os.PathSeparator)) {
		return "~" + rest
	}
	return path
}

// AgentChat is a subagent's transcript answer: its items, meta and step count.
type AgentChat struct {
	AgentID     string
	AgentType   string
	Description string
	Model       string
	Finished    bool
	Steps       int
	Items       []claudechat.Item
}

// ReadAgent reads a subagent's own transcript for the agent route
// (REQ-WC-017). It reports false when the agent or the transcript is not found.
func (m *Hubs) ReadAgent(sessionID string, sess workbench.Session, home, agentID string) (AgentChat, bool, error) {
	adapter := adapterFor(sess.Agent)
	reader, ok := adapter.(SubagentReader)
	if !ok {
		return AgentChat{}, false, nil
	}
	conv, found := Locate(sess.Agent, sess, home)
	if !found || conv.Path == "" {
		return AgentChat{}, false, nil
	}
	sub, ok := reader.OpenSubagent(conv, agentID, home)
	if !ok || sub.Transcript == nil {
		return AgentChat{}, false, nil
	}
	if _, _, err := sub.Transcript.Poll(); err != nil {
		return AgentChat{}, false, err
	}
	items, _ := sub.Transcript.Snapshot(snapshotItems)
	body := AgentChat{
		AgentID: agentID,
		Steps:   chatAgentSteps(items),
		Items:   items,
	}
	if sub.FromTask {
		body.Model = sub.Transcript.Meta().Model
		if tr := m.Transcript(sessionID, sess, home); tr != nil {
			meta := tr.Meta()
			for i := range meta.Tasks {
				if meta.Tasks[i].ID == agentID {
					task := meta.Tasks[i]
					body.AgentType = task.AgentType
					body.Description = task.Title
					body.Finished = task.Status != "running"
					break
				}
			}
		}
	} else {
		body.AgentType = sub.Meta.AgentType
		body.Description = sub.Meta.Description
		body.Model = sub.Meta.Model
		body.Finished = sub.Meta.Finished
	}
	return body, true, nil
}

// chatAgentSteps counts a subagent's tool items (REQ-WC-017).
func chatAgentSteps(items []claudechat.Item) int {
	n := 0
	for _, it := range items {
		if it.Kind == "tool" {
			n++
		}
	}
	return n
}
