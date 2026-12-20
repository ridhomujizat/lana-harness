package memcapture

import (
	"fmt"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
)

// captureInstruction is the final user message of a capture request. It is
// filled with the current entries of the owner file and the agent memory file.
func captureInstruction(userEntries, memoryEntries []string, learn bool) string {
	extra := ""
	if learn {
		extra = skillInstruction + "\n"
	}
	return fmt.Sprintf(`<memory-capture>
This is an automatic memory check, not a message from the owner. Do not call tools.
Look at what the latest turn proved, not only at what the owner said: tool output and outcomes can show that an entry is wrong or outdated. Keep only durable facts worth remembering in future conversations, and put each fact in the right scope. Leave out passwords, API keys, or tokens.

Scope classification:
- target=user (shared memory, visible to all agents): only the owner's name, identity, how to address them, and personal language preference (for example: "Owner prefers Indonesian", "Owner's name is Ridho").
- target=memory (agent memory, private to this agent): how this agent should work (verbosity, format, tool choices such as pnpm over npm), corrections to this agent's work, and project-specific or repo-specific knowledge.
- Do not save: temporary details, one-off requests, current task progress, or transient debugging values.
- If a fact is ambiguous between shared and agent memory, choose target=memory.

Current owner file (target=user):
%s

Current agent memory (target=memory):
%s

%sRules:
- %s
- A fact already present: skip it.
- An entry the latest turn showed to be wrong or outdated, including a workaround that a tool now covers: replace or remove that entry instead of adding a second one.
- A fact that contradicts or updates an entry: {"target":..., "action":"replace", "old_text":"<exact text from that entry>", "content":"<new entry>"}.
- A new fact: {"target":..., "action":"add", "content":"<one short sentence>"}.
- An entry that the turn showed is wrong and has no replacement: {"target":..., "action":"remove", "old_text":"..."}.
Reply with only a JSON array, at most 5 items. Reply [] when there is nothing to save.
</memory-capture>`, entryBlock(userEntries), entryBlock(memoryEntries), extra, agenthome.MemoryScope)
}

// entryBlock renders entries one per line, or "(empty)" when there are none.
func entryBlock(entries []string) string {
	if len(entries) == 0 {
		return "(empty)"
	}
	return strings.Join(entries, "\n")
}
