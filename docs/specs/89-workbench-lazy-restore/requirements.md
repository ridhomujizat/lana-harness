# Spec 89: Workbench lazy restore and Settings > Workbench

Status: approved by the owner 2026-12-15 (chat request).

## Problem

After a reboot or a core restart, spec 60 restores every pane at once. Each
agent pane gets its resume line typed about 1.5 s after its shell starts. With
9 Claude Code panes, 9 `claude --resume` processes start together: about
1.9 GB RAM and a CPU spike while the Mac starts up.

## Restore mode

- REQ-WLR-001: The core reads the restore mode from
  `<LANA_HOME>/workbench/restore.json`, `{"agents": "<mode>"}`. The modes:
  - `open` (default): an agent pane comes back as its login shell only. The
    resume line is typed when the pane is first attached (any mode: control or
    view, which covers the terminal, the chat view and a phone).
  - `startup`: today's spec 60 behaviour. The resume line is typed at restore.
  - `off`: the pane comes back as its login shell. Nothing is typed.
  A missing file, bad JSON or an unknown value means `open`.
- REQ-WLR-002: The core reads the file once, at restore. A change applies at
  the next core start (reboot or Restart Workbench).
- REQ-WLR-003: A pending pane (mode `open`, not attached yet) keeps its
  persisted agent fields (agent, conversation id, agent cwd, config dir) in
  sessions.json until it is resumed, however long it waits. A second core
  restart before the pane is opened restores it the same way again.
- REQ-WLR-004: The first attach of a pending pane runs exactly what `startup`
  runs at restore (the account mirror / relink / share prep, then
  `typeResume`), once. Later attaches do nothing more. Kill and restart of a
  pending pane drop the pending resume.
- REQ-WLR-005: Session info carries `resume_pending: true` while a pane waits
  for its first attach, so the UI can say why the agent is not running.
- REQ-WLR-006: Shell panes and exited panes restore as in spec 60 in every
  mode.

## Daemon

- REQ-WLR-010: `GET /v1/workbench/restore` answers `{"agents": "<mode>"}`
  (default `open`). `PUT /v1/workbench/restore` with `{"agents": "<mode>"}`
  saves it, 400 `bad_request` for an unknown mode. Both go through Handle like
  the other /v1/workbench routes.

## Settings > Workbench

- REQ-WLR-020: Settings gets a Workbench tab (`#/settings/workbench`) after
  General. It holds two sections: Restore (the Restore agents mode, then the
  core row with Restart Workbench of spec 84) and Agent hooks (the hook switch
  of spec 69/77). These leave Settings > General.
- REQ-WLR-021: Links that pointed to the hook switch in General
  (`#/settings/general`) point to `#/settings/workbench`.
- REQ-WLR-022: The restore control says the change applies at the next
  Workbench start, next to Restart Workbench.
