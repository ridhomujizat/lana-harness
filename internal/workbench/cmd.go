package workbench

import (
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

// AgentCmd is the agent label of Command Code panes.
const AgentCmd = "cmd"

func init() {
	agentAdapters = append(agentAdapters, agentAdapter{
		label:   AgentCmd,
		lookup:  cmdLookup,
		validID: cmdchat.ValidID,
		resume:  "cmd --resume",
		cont:    "cmd --continue",
	})
}

// cmdLookup finds a Command Code conversation: first from a transcript file
// the process currently has open under <home>/.commandcode/projects, then by
// folder and start time (spec 101 T-007).
func cmdLookup(q agentQuery) (agentFound, bool) {
	if q.Home == "" {
		return agentFound{}, false
	}
	root := cmdchat.ProjectsRoot(q.Home)
	for _, path := range openFiles(q.PID) {
		if !strings.HasSuffix(path, ".jsonl") || !underRoot(path, root) {
			continue
		}
		if info, ok := cmdchat.TranscriptInfo(path); ok {
			return agentFound{ID: info.ID, Dir: info.Cwd}, true
		}
	}
	if q.Cwd == "" {
		return agentFound{}, false
	}
	found, ok := cmdchat.FindTranscript(q.Home, q.Cwd, q.Started)
	if !ok {
		return agentFound{}, false
	}
	return agentFound{ID: found.ID, Dir: found.Cwd}, true
}
