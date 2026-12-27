package agenthook

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// TaskSkillName is the Claude Code skill of spec 99 that starts a Lana task:
// the owner types /lana-task in a Workbench pane.
const TaskSkillName = "lana-task"

// taskSkillMarker is in every SKILL.md Lana wrote. A file without it is the
// owner's own skill of the same name and is left alone.
const taskSkillMarker = "<!-- Installed by Lana. -->"

// taskSkill is the skill text. The model cannot invoke the skill, so
// /lana-task always comes from the owner.
const taskSkill = `---
name: ` + TaskSkillName + `
description: Start a Lana task for this work, with agents, checks and review
argument-hint: "[what to do]"
disable-model-invocation: true
---
` + taskSkillMarker + `

The owner asks for a managed Lana task. What they want done:

$ARGUMENTS

1. When the text above is empty, take the work from this conversation. Ask one
   short question only when the conversation does not say what to do.
2. Find the tools ` + "`lana_task_choices` and `lana_task_start`" + ` (MCP server
   ` + "`lana-workbench-tasks`" + `). They may be deferred: load them with ToolSearch.
   When they do not exist, say that /lana-task works only in Claude Code inside
   the Lana Workbench, and stop.
3. Call ` + "`lana_task_choices`" + ` to see which agents can work.
4. Call ` + "`lana_task_start`" + ` with the owner's message, the resolved goal, the
   constraints, the references and, for larger work, the steps. Use the plan of
   this conversation when there is one.
5. Tell the owner in one or two lines which task started and who works on it.
   When Lana refuses, show its reason as it is. Do not do the work yourself
   instead.
6. Run the ` + "`lana workbench task-wait`" + ` command that Lana returns in the background.
   When it ends, tell the owner what the task asks or what is ready. Give the
   owner's typed answer to Lana with ` + "`lana_task_answer`" + ` and wait again.
`

// taskSkillPath is the SKILL.md of the skill in a Claude Code config folder.
func taskSkillPath(configDir string) string {
	return filepath.Join(configDir, "skills", TaskSkillName, "SKILL.md")
}

// InstallTaskSkill writes the /lana-task skill into a Claude Code config
// folder. It reports whether it changed the file. The owner's own skill of the
// same name is kept.
func InstallTaskSkill(configDir string) (bool, error) {
	path := taskSkillPath(configDir)
	current, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	case !bytes.Contains(current, []byte(taskSkillMarker)), string(current) == taskSkill:
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(taskSkill), newFileMode)
}

// RemoveTaskSkill takes Lana's /lana-task skill out of a Claude Code config
// folder. The owner's own skill of the same name is kept.
func RemoveTaskSkill(configDir string) (bool, error) {
	path := taskSkillPath(configDir)
	current, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Contains(current, []byte(taskSkillMarker)) {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	// Remove only drops the folder when nothing else is in it.
	_ = os.Remove(filepath.Dir(path))
	return true, nil
}

// TaskSkillInstalled reports whether a Claude Code config folder has a
// current /lana-task skill, or the owner's own skill of that name.
func TaskSkillInstalled(configDir string) (bool, error) {
	current, err := os.ReadFile(taskSkillPath(configDir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return string(current) == taskSkill || !bytes.Contains(current, []byte(taskSkillMarker)), nil
}
