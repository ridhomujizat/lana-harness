# Tasks: A Lana agent runs coding agents in the Workbench

- **Requirements**: [requirements.md](requirements.md), revision 1
- **Contract**: [api-contract.md](api-contract.md), revision 1
- **Design**: [design.md](design.md), revision 1
- **Status**: Draft. Development starts after the owner approves the design.

## Task graph

```mermaid
flowchart LR
  T1["T-001 livechat"] --> T3["T-003 service"]
  T2["T-002 config"] --> T3
  T3 --> T4["T-004 answers"]
  T4 --> T5["T-005 tool, HTTP, events"]
  T5 --> T6["T-006 notices"]
  T1 --> T7["T-007 Command Code"]
  T1 --> T8["T-008 OMP"]
  T1 --> T9["T-009 dsh"]
  T2 --> T10["T-010 settings UI"]
  T5 --> T11["T-011 chat UI"]
  T6 --> T12["T-012 real run"]
  T7 --> T12
  T8 --> T12
  T9 --> T12
  T10 --> T12
  T11 --> T12
```

## Which files belong to which task

Tasks may run side by side only when their files do not overlap.

| Task | Owns |
|---|---|
| T-001 | `web/workbench_chat.go`, `internal/workbench/livechat/` |
| T-002 | `core/config.go`, `config/`, `web/agents.go`, `web/workbench_options.go` |
| T-003 | `internal/agentcontrol/` without the files of T-004 and T-006 |
| T-004 | `internal/agentcontrol/{classify,answer}*.go` |
| T-005 | `tools/workbench_agent.go`, `core/toolset.go`, `agent/turn.go`, `web/session_coding_agents.go`, `web/turns.go`, `web/events_ws.go`, runtime wiring |
| T-006 | `internal/agentcontrol/notice*.go`, `core/event.go`, `cmd/lana/workbench_notify.go` |
| T-007 | `internal/workbench/cmdchat/`, its manifest and adapter file |
| T-008 | `internal/workbench/ompchat/`, its manifest and adapter file |
| T-009 | `internal/workbench/dshchat/`, `cmd/lana/workbench_dsh.go`, its adapter file |
| T-010 | `web/ui/src/views/agent-tabs/workbench.tsx`, one entry in `agent-detail.tsx` |
| T-011 | `web/ui/src/views/coding-agent*.tsx`, `composer-tray.tsx`, `job-notice.tsx`, `chats.tsx`, `workbench-chat-view.ts` |

T-001 leaves one registration point for adapters, so T-007, T-008 and T-009 each add a file and do not edit a shared one. The built web files are made once, in T-012.

## Tasks

- [ ] **T-001** Move the chat hub, say and answer code into `internal/workbench/livechat`. No behavior changes.
  - Depends on: none
  - Verify: the existing `web` and `internal/workbench` tests pass unchanged; `internal/archtest` passes.
- [ ] **T-002** Add the config, its validation, the agent API and the options route.
  - Depends on: none
  - Verify: `TestWorkbenchConfigDefaults`, `TestWorkbenchConfigRoundTrip`, `TestNeverAskNeedsFullAuto`.
- [ ] **T-003** Build the store, ownership, limits, folders, worktrees, start, stop, resume and the compare at daemon start.
  - Depends on: T-001, T-002
  - Verify: the tests named in the coverage table, with a fake core and a temporary `LANA_HOME`.
- [ ] **T-004** Build the classifier, the ask ids, the answers with quotes and the answer log.
  - Depends on: T-003
  - Verify: table tests; a test where the dialog changes between reading and typing.
- [ ] **T-005** Add the tool, its gating, the HTTP routes, the event and the remote lock.
  - Depends on: T-004
  - Verify: tool and handler tests; a locked remote chat, also in a wake turn.
- [ ] **T-006** Add the saved notices, joining, the wake limit and the heard check.
  - Depends on: T-005
  - Verify: tests with a restart in each step of a notice, for the built-in and the Claude Code runtime.
- [ ] **T-007** Add Command Code: record real asks and transcripts first, then the manifest, reader and adapter.
  - Depends on: T-001
  - Verify: fixture tests. A part that proves impossible goes back to the owner with proof before the task ends.
- [ ] **T-008** Add OMP in the same way.
  - Depends on: T-001
  - Verify: fixture tests.
- [ ] **T-009** Add `lana workbench dsh`, its journal and its reader.
  - Depends on: T-001
  - Verify: tests against a fake ACP program; one real session.
- [ ] **T-010** Build the Workbench tab for desktop and phone.
  - Depends on: T-002
  - Verify: component tests; pictures next to screens 1, 6b and 9.
- [ ] **T-011** Build the list, panel, card and answers for desktop and phone.
  - Depends on: T-005
  - Verify: component tests; no clipped tooltip in the list or at the window edge; pictures next to screens 2 to 8b and 10.
- [ ] **T-012** Run everything for real with a separate `LANA_HOME`, build the web files, update the user docs.
  - Depends on: T-006 to T-011
  - Verify: `PATH=/nix/var/nix/profiles/default/bin:$PATH nix develop -c go test ./...`, the web tests, and the real runs below.

## Coverage

| Acceptance criterion | Evidence owner | Evidence |
|---|---|---|
| AC-WBA-001 | T-010 | round trip through the API, picture after reload |
| AC-WBA-002 | T-002 | `TestNeverAskNeedsFullAuto` |
| AC-WBA-003 | T-005 | `TestToolOfferedOnlyWhenOn`, `TestDirectCallRefusedWhenOff` |
| AC-WBA-004 | T-003 | `TestStartRefusesAgent`, `TestStartRefusesFolderAndSymlink`, `TestLimitAtStartAndSend` |
| AC-WBA-005 | T-003 | `TestCannotReachOtherSessions`, `TestCopiedLabelsGiveNoAccess` |
| AC-WBA-006 | T-003 | `TestParallelStartsGetOwnWorktrees` |
| AC-WBA-007 | T-003 | `TestInPlaceNeedsOwnerWords`, `TestPlainFolderBusy` |
| AC-WBA-008 | T-006 | `TestNoticeOnceAcrossRestart` for finish, ask and death |
| AC-WBA-009 | T-006 | `TestNoticesJoin`, `TestOwnStopIsQuiet`, `TestWakeLimit` |
| AC-WBA-010 | T-006 | `TestNoticeOnClaudeCodeRuntime` |
| AC-WBA-011 | T-004 | `TestClassifyTable`, `TestClassifyCompoundAndCutOff` |
| AC-WBA-012 | T-004 | `TestLightAnsweredOnceNoWake` |
| AC-WBA-013 | T-004 | `TestQuoteMustExist`, `TestHeavyAnswerRefused`, `TestStaleAskTypesNothing` |
| AC-WBA-014 | T-004 | `TestFullAutoInsideAndOutside`, `TestFullAutoFromOwnerWords` |
| AC-WBA-015 | T-005 | `TestLockedRemoteChatCannotSteer`, also in a wake turn |
| AC-WBA-016 | T-011 | real run with three coding agents, pictures of Chat and Terminal |
| AC-WBA-017 | T-012 | pictures before and after a reload and a daemon restart |
| AC-WBA-018 | T-011 | desktop, phone and dark pictures next to the design |
| AC-WBA-019 | T-012 | one real run per tool: start, message, answer, stop |
| AC-WBA-020 | T-003 | `TestKilledAgentFailsAndResumes` |

## Final verification

- [ ] Every acceptance criterion has passing evidence.
- [ ] `gofmt -l .` is empty; `golangci-lint run ./...`, `go test -race ./...` and the web tests pass.
- [ ] The owner's daemon, `~/.lana` and open terminals were not used in tests.

## Approval

- **Approved by**: —
- **Approved on**: —
