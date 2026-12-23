# Spec 97: Design and API

- **Status**: Draft r1, implemented on feature/memory-device-sync 2026-12-23

## Model

Every note is a set of versions that do not know of each other. Usually there is one. A version has:

| Field | Meaning |
|---|---|
| `clock` | `{"<actor>": n}`, the changes this version includes. An actor is random per Lana process and home, so a restored backup cannot reuse a number |
| `change` | `"<actor>:<n>"`, the stable id of the change |
| `revision` | the first 24 hex digits of the SHA-256 of the file, the same as in `shared_memory_read` |
| `device`, `device_name`, `time` | where and when it was made |
| `deleted` | the note was archived or deleted |
| `content` | the whole file |

Merging two sets drops every version that another one includes. Two versions with the same text (writer and update
time do not count) become one. What is left is a conflict when it is more than one. The version in the file is chosen the
same way everywhere: not deleted, then newest, then highest revision.

A change is found by comparing the file with the last known revision, under the lock that every writer takes. An edit
builds on the version that was in the file. When other versions exist it gets a new actor, so that it does not include
them by accident.

## Files

- `<home>/shared-memory/.sync/projects/<project>.json`: the versions, what each laptop has confirmed, and what the last import
  of each source note was. The text of a version that is not in the file is kept here. It is written before a note file
  changes and again after it, so a crash between the two repeats the step. A newer file version is refused, not
  rewritten.
- `<home>/shared-memory/.sync/settings.json`: `{"off": false, "projects_off": ["x"]}`.
- `<home>/shared-memory/.sync/contacts.json`: the last contact per laptop, for the CLI and agents.
- `<project>/.conflicts/<id>@<revision>.md`: the version the owner did not keep.

There is no separate queue file. A note waits for a laptop while its digest differs from the digest that laptop
confirmed.

## Peer routes

Both need `Authorization: Lana-Peer` (API-MDV-040). `protocol` is 1; another number is answered with 409
`memory_protocol`. A Lana without the routes answers 404, shown as "update Lana there".

- **API-MSY-001** `POST /v1/peer/memory/check` `{"protocol", "projects": {"<id>": "<digest>"}}` →
  `{"protocol", "projects": {"<id>": {"state": "on" | "off" | "absent", "digest"}}}`.
- **API-MSY-002** `POST /v1/peer/memory/exchange` `{"protocol", "project", "items": [{"id", "versions"}], "acks": {"<id>": "<digest>"},
  "skip": ["<id>"], "reset": false}` → `{"protocol", "items", "refused": {"<id>": "<reason>"}, "digest"}`. Errors: 409 `sync_off`,
  404 `project_absent`. The caller repeats it until neither side has anything left. `reset` makes both sides forget
  what was confirmed; it is used once when the digests still differ.

## Owner routes

Local browser only (`refuseRemote`), `Cache-Control: no-store`.

- **API-MSY-010** `GET /v1/memory/sync`

```json
{
  "enabled": true,
  "self": {"id": "d_7f3a9c2e", "name": "MacBook Pro"},
  "devices": [{"id": "d_91be04aa", "name": "NixOS laptop", "online": true}],
  "projects": [{
    "id": "lana-harness", "sync": true,
    "held": [{"id": "deploy", "reason": "credential"}],
    "conflicts": [{"id": "branch-policy", "description": "Branch policy"}],
    "devices": [{
      "id": "d_91be04aa", "name": "NixOS laptop", "state": "pending", "pending": 2,
      "last_sync": "2026-12-23T10:02:00Z", "message": "2 changes wait to be sent."
    }]
  }]
}
```

`state` is `synced` | `pending` | `offline` | `conflict`. `last_sync` is left out when there was none. `message` is ready to
show and empty when synced. `held[].reason` is `credential` | `invalid`. `sync` is the switch of the project; it has no
effect while `enabled` is false. Without a linked laptop `devices` is empty and the UI shows nothing.

- **API-MSY-011** `PUT /v1/memory/sync` `{"enabled"?: bool, "project"?: string, "sync"?: bool}` → API-MSY-010. `sync`
  needs `project`. 404 `not_found` for an unknown project.
- **API-MSY-012** `POST /v1/memory/sync/now` → 202 `{}`. Starts a sync with every linked laptop.
- **API-MSY-013** `GET /v1/memory/sync/conflict?project=&id=` →
  `{"versions": [{"revision", "device_name", "time", "deleted": false, "current": true, "description", "body"}]}`. Empty when
  there is no conflict. `current` is the version in the file. The revision of a deleted version is `"deleted"`.
- **API-MSY-014** `POST /v1/memory/sync/resolve` `{"project", "id", "keep": "<revision>", "seen": ["<revision>", …]}` → 200 `{}`.
  409 `conflict` when the versions are not the ones in `seen`; read them again.

## Coding agents (r2)

- **API-MSY-015** `GET /v1/coding-agents` →
  `{"allowed": true, "projects": 3, "agents": [{"id": "claude"|"codex"|"agy", "state": "installed"|"outdated"|"none"|"absent", "missing": ["workbench", "memory"], "error"?}]}`.
- **API-MSY-016** `PUT /v1/coding-agents` `{"id", "install": bool}` → API-MSY-015, with a failure in `error` of that agent.
  409 `not_allowed` on a dev, scratch or test daemon.
- `workbench/agent-hook.json` is `{"enabled": true, "off": ["codex"]}`: `off` lists the agents that stay out. The Workbench
  notice (`PUT /v1/workbench/agent-hook`) still turns on all of them.

| Agent | Hook, per account | MCP server |
| --- | --- | --- |
| Claude Code | `settings.json` | `.claude.json`, copied to accounts by spec 81 |
| Codex | `hooks.json` | `config.toml`, linked to accounts by spec 88 |
| Antigravity | `hooks.json` | `mcp_config.json`, linked to accounts by spec 77 |

`internal/memoryagents` compares and writes them. In `config.toml` it replaces only the `lana-memory` tables, and it writes
nothing unless the rest of the file still parses to the same values.

## Settings from the terminal

`lana memory sync on|off [--all]`, `lana memory status` (with a line per laptop), `lana memory conflicts`,
`lana memory resolve <id> <revision>`.
