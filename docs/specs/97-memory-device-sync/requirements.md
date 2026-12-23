# Spec 97: Shared memory sync between laptops

- **Status**: Draft r1, released in 0.6.0-beta.45. r2 adds REQ-MSY-050 to 054, released in 0.6.0-beta.46 (from the owner's plan of 2026-12-23)
- **Related**: spec 95 (linked laptops), spec 96 (knowledge reader), [design and API](design.md)

## Goal

The owner works with an agent on laptop A, moves to laptop B, and a new agent there reads the latest shared
memory. No session of laptop A is needed: the two Lanas copy the notes. Each laptop keeps working when the other is
off.

`lana memory sync` (0.6.0-beta.44) only copies notes from a local Claude folder into the catalog of the same laptop.
It stays, and this spec adds the part between laptops.

## What is copied

- **REQ-MSY-001** The notes of a managed project (`<home>/shared-memory/<project>/*.md`) are copied between linked
  laptops that both have a project with the same id. A laptop never makes a project by itself, because readers and
  workspaces are decided on each laptop.
- **REQ-MSY-002** Never copied: an agent's own memory, About you, `preferences.md`, external catalogs (a project
  without an id), readers, writers, workspace paths and import folders.
- **REQ-MSY-003** A note that looks like it holds a credential, or has no valid header, stays on the laptop and is listed
  as held back. The receiving laptop checks again and refuses such a note.

## Changes

- **REQ-MSY-010** Every change has a stable id, the revision of the text, the laptop it was made on and a time. A
  change made by any writer counts, also an edit of the file by hand.
- **REQ-MSY-011** A change waits on disk until the other laptop confirms that it has it. A restart, a lost answer or a
  repeated send neither loses nor doubles a change.
- **REQ-MSY-012** Changes of different notes are merged without a question.
- **REQ-MSY-013** When both laptops changed the same note without knowing of the other change, both versions are kept
  and the note is marked as a conflict on both laptops. Both show the same version in the file. An edit of that version
  leaves the other one in place; only the owner's choice ends the conflict.
- **REQ-MSY-014** Archiving or deleting a note is copied too. The other laptop moves its file to `.archive`, and
  the note does not come back. When one laptop deleted a note and the other edited it, the edit stays and the conflict
  is shown.
- **REQ-MSY-015** The import of a Claude folder never overwrites a change from another laptop. When both changed, it is a
  conflict.

## Settings and status

- **REQ-MSY-020** There is one switch for all shared memory and one per project. Both are on by default. They count for
  this laptop, in both directions.
- **REQ-MSY-021** With sync off nothing is sent or received. The status says that this laptop is not in sync and how
  many changes wait. Turning it on sends them and reconciles.
- **REQ-MSY-022** Each project shows per linked laptop **Synced**, **Pending**, **Offline** or **Conflict**, and the time
  of the last sync. A message says why it is not synced.
- **REQ-MSY-023** Settings › Devices shows the switches and the status while a laptop is linked. Without a linked laptop
  nothing about sync is shown (spec 95). A note with a conflict shows both versions in Knowledge, and the owner picks one.

## Connection and safety

- **REQ-MSY-030** Sync uses the link of spec 95: the same pairing, secret, address and TLS pin. There is no route without
  that secret.
- **REQ-MSY-031** Sync runs by itself for every linked laptop, also when it is not connected in Settings › Devices.
  Connect keeps its meaning for terminals, chats and tools. On the home network the listener stays open for sync, and
  then answers only the memory routes until the laptop is connected.
- **REQ-MSY-032** Each request names its projects. A laptop answers only for projects it has, with sync on, and says
  nothing about others.
- **REQ-MSY-033** Lanas that do not speak the same sync version refuse with a clear message and change nothing.
- **REQ-MSY-034** A change is sent within about 5 seconds while both laptops are on, and after a laptop comes back
  without any action.

## Agents

- **REQ-MSY-040** Claude Code, Codex, Antigravity and every other client read the same local files as before, also while
  the other laptop is off.
- **REQ-MSY-041** `shared_memory_read` answers `status: true` with the state per laptop. A read says so when a laptop is
  not in sync, and when the note has a conflict, with the id to read the other version.

## Setup in the coding agents (r2)

- **REQ-MSY-050** Settings › Hooks is the one place that connects Claude Code, Codex and Antigravity to
  Lana. One action per agent sets up the Workbench hooks (specs 69, 77 and 90) and shared memory: its prompt hook in every
  account and the `lana-memory` MCP server in the agent's own configuration. The actions are Install, Update or Reinstall,
  and Remove. It replaces the hook switch in Settings › Workbench.
- **REQ-MSY-051** The state is **Installed**, **Update needed** with the parts that are missing or run another Lana than this
  one, **Not installed** or **Not found**. A memory command that reaches this Lana by another path counts as installed and is
  kept, since Codex asks for trust again when a hook changes.
- **REQ-MSY-052** Everything else in the agents' files stays as it was, with the owner's own options of the entry. A file
  that cannot be read or edited safely is left alone, with the reason on the row.
- **REQ-MSY-053** Only the owner's action adds shared memory to these files, and only on the main daemon of the laptop.
- **REQ-MSY-054** Install and Remove also turn the Workbench hooks of that agent on or off. The daemon keeps the hooks of the
  agents that are on up to date, and leaves the others alone.
