# Spec 99 · Delivery and acceptance tests

[Requirements](requirements.md) · [Proposed contract](api-contract.md)

The owner approved the seven-phase delivery order on 2026-12-26 (interview question 32). Each phase adds a working path, keeps existing sessions usable and includes automated regression coverage. The complete target includes distributed execution.

**Status on 2026-12-26:** the code for all seven phases is in the working tree, uncommitted. Go, web, lint and race checks pass, and so do nine scenarios on an isolated daemon, one of them with real Claude Code as worker and reviewer. The boxes below stay open until each acceptance scenario is run as written. Not yet covered live: Codex, Antigravity, OMP and Command Code as workers, two real linked laptops, and video playback in a browser.

> For Project tasks, [project-task-graph-plan.md](project-task-graph-plan.md) wins over this document where they differ: pause, follow-ups instead of reopening, no token limit, plan changes, recovery and retention. [project-task-graph-status.md](project-task-graph-status.md) shows what is built and which test proves it.

## 1. Shared agent execution

Covers REQ-OR-08, REQ-OR-09, REQ-OR-10, REQ-OR-11, REQ-OR-27, REQ-OR-28, REQ-OR-29, REQ-OR-30.

- [ ] Add a role-independent adapter registry, capability checks and validated profiles. Start with a local path modeled on dsh-coder. Add contract tests for Lana, Claude Code, Codex, Antigravity, Command Code, OMP and dsh integrations.
- [ ] Resolve lead and overrides, pinning, account references, permissions and autonomy. Preserve current task and task_continue behavior.
- [ ] **AC-OR-01** With one available executor and no custom settings, delegate a scoped task and get a report. Swap coordinator and worker tools using the same engine. A pinned unavailable tool produces a choice. Unsupported controls are hidden.
- [ ] **AC-OR-02** Ask first waits for approval. Auto starts permitted work. Full auto observes explicit restrictions. A worker asking to expand its own access cannot grant that access.
- [ ] Implement the shared choice catalog, typed stage policy, assignment preview and attempt binding. Reuse existing provider catalogs, account rules and native Lana Harness agents. Connect the editor in phase 5.
- [ ] **AC-OR-21** Configure In Progress with Rina (native Lana agent using DeepSeek V4.1 Flash), Claude Code (Opus 5.6) and Codex. With a controlled lead, route a small fix and a complex refactor to different choices in parallel, exactly one assignment each. Test Fixed, task override, rejected unauthorized choice and removal of a member after preview. Confirm native agent scope, tools, instructions and global model remain intact.
- [ ] **AC-OR-22** Test two Claude accounts. Auto respects priority and skips an unavailable account. Pinning that account prevents fallback. Reject incompatible models and wrong-device account references. On reconnect preserve the original assignment. No default account changes or credentials in events.

## 2. Durable local execution

Covers REQ-OR-01, REQ-OR-07, REQ-OR-14, REQ-OR-16, REQ-OR-17, REQ-OR-35.

- [ ] Add additive migrations, project boards, standalone space policies and session bindings, single-node runs, durable command receipts, event cursors, scheduling and recovery. Simulate executor crashes and pressure using controllable clocks, resource samples and fake sessions.
- [ ] **AC-OR-03** Close chat, reload the UI, restart the daemon after dispatch but before acknowledgement, and reconnect. Recover the same task and one external execution. An unknown publication result requires reconciliation.
- [ ] **AC-OR-04** Saturate device slots using two projects. Enforce both limits, pause new admissions under CPU or RAM pressure and resume fairly. Lower the cap mid-run. Existing processes survive. A one-slot device can complete a child task. Optional hard limits stop further spending and surface a decision.
- [ ] **AC-OR-05** Ask the agent to cancel during queueing, work, review and a pending retry. After confirmed termination the outcome is Canceled, never Done. Replay the request and a late completion. No duplicate stop or new work. Retain outputs, unaffected siblings and blocking reasons.

## 3. Plans, worktrees and independent checks

Covers REQ-OR-02, REQ-OR-04, REQ-OR-05, REQ-OR-11, REQ-OR-12, REQ-OR-13, REQ-OR-14, REQ-OR-15, REQ-OR-36, REQ-OR-37, REQ-OR-38, REQ-OR-40, REQ-OR-41, REQ-OR-42, REQ-OR-43, REQ-OR-44, REQ-OR-45, REQ-OR-46, REQ-OR-47.

- [ ] Build plan validation, typed dependencies, applicability, artifact tracking, evidence gates and bounded repairs. Integrate existing worktree handling and optional Git outcomes.
- [ ] **AC-OR-06** Run independent A and B. Start C as soon as its sole input from A passes while B is busy. Reject a dependency cycle and block on an empty required answer. Expand children without double-counting work.
- [ ] **AC-OR-07** On one board run a new screen, parser bug and layout bug. Only the parser bug skips Design under the sample rule. Confirm 0/2, no design invocation, recorded reason and mandatory Review. Require a valid prior artifact when an input edge needs one. A user-approved skip cannot implicitly waive required verification. Test the same rules on a non-coding board.
- [ ] **AC-OR-08** Worker claims success with failing tests or an out-of-scope edit. Inspect real changes and rerun checks independently. Return the diagnostic once, then exercise takeover, reassignment and escalation with a finite cap. Verify stale approvals cannot pass an edited candidate.
- [ ] **AC-OR-09** Overlapping Git writes use isolated worktrees. Test the combined candidate and preserve local edits. Exercise no Git actions, direct commit with no MR, PR/MR with explicit permissions, failed integration and cleanup refusal on a dirty tree.
- [ ] **AC-OR-35** A finished task in Auto mode adds its result to the project folder as one local commit and leaves unrelated unsaved files alone. Exercise a remote, Ask first, an unsaved file in the way, a conflict that an agent repairs, one that it cannot repair, a failed check on the combined files, a detached branch, Undo of the last and of an older commit, and Use this result after both.
- [ ] **AC-OR-36** In a folder with three repositories, a step sees only those in its scope and no file with passwords. The result reaches every changed repository or none. Unsaved work in one repository holds back all of them.
- [ ] **AC-OR-38** With push on, Auto asks before anything leaves the laptop and Full auto does not. Exercise a secret in the result, unpushed commits of the owner, a remote that refuses, a branch name that is taken, more work on a pushed task, a pull request without a `gh` sign-in and with one, a folder with three repositories, and an agent or a chat that tries to allow it. The branches of the owner never move.
- [ ] **AC-OR-10** A UGC video passes duration validation but fails brand review. Repair only affected work. Replacing an approved asset invalidates its approval. No publish until the configured owner decision and no duplicate publication after retry.
- [ ] Add evidence requests, the attempt evidence folder, collection with limits and checksums, the missing-evidence gate, invalidation and the content endpoint.
- [ ] **AC-OR-29** Ask for a screenshot and the test output of one step. The worker delivers only text: the step returns once with the exact missing item, then succeeds with a PNG. Repeat until the limit and verify Need You with retry, continue without it and cancel. A waiver is recorded with its actor. Change the candidate afterwards: the evidence is outdated and Done is blocked until a new capture. Without a request nothing extra is demanded.
- [ ] **AC-OR-30** Hand over a PNG, an MP4, a PDF, a log and a link from a headless tool, an adopted pane and a native agent. Verify copies, checksum, origin and byte ranges. Reject a symlink that leaves the allowed folders, a file over its limit, a file whose content does not match an image, and access from another scope. Restart the daemon during collection: no item is lost or stored twice. No evidence appears in the repository, a template, shared memory or a pull request.
- [ ] Add the Done when list, its checks, the assignment and result contract, the structured review result, persistent findings and the convergence stop.
- [ ] **AC-OR-32** Create one task with the owner's own list, one with a list from chat and one without a list. The third gets a draft: approved with the plan under Ask first, visible and running at once under Auto. A worker or reviewer that edits the list changes nothing. The owner edits one item during work: only that item is checked again.
- [ ] **AC-OR-33** A required test fails: no reviewer starts and the worker gets the diagnostic. Then the reviewer reports one unmet item, one bug with a trigger, one bug without a trigger and two style remarks. Only the first two return to the worker. In the second round it raises a new remark about unchanged code: it is kept as a note and does not hold the task. Verify the stop at the limit, for an unchanged candidate and for a returning finding. Accept as it is records the owner and the open items. An invalid review result is asked for once and never counts as passed.

## 4. Shared Projects and Workbench experience

Covers REQ-OR-21, REQ-OR-22, REQ-OR-23, REQ-OR-26, REQ-OR-31, REQ-OR-32, REQ-OR-33, REQ-OR-34, REQ-OR-35, REQ-OR-39, REQ-OR-40, REQ-OR-43.

- [ ] Mount the same task list, task detail and live session components in both views. Connect project chat, standalone tasks, progress, approvals and existing Workbench sessions.
- [ ] **AC-OR-11** Create in Projects, inspect the same ID in Workbench, answer a request in one view and verify the other updates immediately. A concurrent second response cannot change the decision. Existing unrelated provider activity stays visible and unmanaged.
- [ ] **AC-OR-12** Maximize and restore the side panel, return to the same card, and repeat on mobile full screen. Verify ordinary and managed Workbench chats open without a second row of session tabs. Check the existing pane toggle, Changes panel and task Activity where supported. Steer preserves automation. Take over rejects coordinator input until Give back reconciles manual edits. Verify Stop attempt and Cancel task separately.
- [ ] Wire the pane-bound Claude Code tool to managed task creation, source association, adoption, inline progress and follow-up actions. Use the same task service for manual conversion.
- [ ] **AC-OR-24** In a linked Claude Code chat discuss a filtered CSV export, then send “Pakai task Lana untuk ini.” Under Auto verify one task, the actual board graph, assigned agents, independent checks and completion in that same chat without clicking or opening Tasks. Repeat with the request in one message. View graph and Projects show the identical ID.
- [ ] **AC-OR-25** Adopt work after Claude has started editing. Race a manual conversion, repeat the request, lose the tool response and reconnect. Verify one graph and no duplicate writer. Add a test by follow-up, then cancel in chat. A separate explicit task receives a new ID.
- [ ] **AC-OR-26** Ask first waits for inline approval. Ambiguous references request clarification. Quoted instructions, negations, documentation, tool output and unrelated conversation create nothing. Missing transport shows recovery without claiming success. Inspect worker inputs for unrelated context.
- [ ] **AC-OR-28** Start from ordinary Workbench chat, New task and Make this a task. Repeat with zero, one and multiple projects sharing the folder. Never show a project or board picker. Verify no project or board is created or linked. Auto starts with Workbench defaults, Ask first waits only for plan approval. Reconnect after a restart and verify one task ID, the same graph, independent review and device-wide limits. Check that project lists, events and memory remain unchanged and cross-scope access is rejected.
- [ ] **AC-OR-31** Say “Pakai task Lana untuk ini, buktikan dengan screenshot dan video.” Verify both requests on the task. Open the picture, play and seek the video, read the text and download a file from the task Overview, the step, the chat result card and a Need You question, on desktop and phone, in light and dark. Ask for one more screenshot after Done and verify the added evidence step and the preserved first outcome.
- [ ] **AC-OR-34** Write, reorder and remove Done when items in New task, and leave the list empty once. Approve and edit a draft in chat. Follow a review in the Done when view: result and reason per item, the open bug with its trigger, collapsed notes and the round count. Decide a Need You with Try again, Accept as it is, Take over and Cancel task. Check phone, keyboard and both themes. An older server without these fields shows no empty section.

## 5. Board and graph interaction

Covers REQ-OR-01, REQ-OR-02, REQ-OR-03, REQ-OR-04, REQ-OR-05, REQ-OR-06, REQ-OR-22, REQ-OR-23, REQ-OR-24, REQ-OR-25, REQ-OR-27, REQ-OR-28, REQ-OR-29, REQ-OR-30.

- [ ] Add multiple boards, stage editing, version previews, card moves and interactive graph details. Include graph changes by chat through the shared command service.
- [ ] **AC-OR-23** In Stages, add multiple agent choices and edit their model and account independently. Preview two sample requests without starting workers. Override one choice. Compare the actual assignment and reason in Activity in both views. Repeat settings changes via chat and Markdown, and confirm export omits device account bindings.
- [ ] **AC-OR-13** Start with Todo, In Progress, Review, Need You, Done in that sequence. Desktop opens Board and mobile opens List. Remember switches independently. Drag, touch and keyboard moves show the same consequences. Moving to Done cannot bypass a required check.
- [ ] **AC-OR-14** Insert Brand Review while work runs. Preview affected tasks. Apply to future, all active and selected tasks in separate tests. Require replacement for a removed active stage. Keep prior results and untouched plans. Reject an obsolete preview. Cancel a selected task by chat instead of migrating it.
- [ ] **AC-OR-15** Select a node and request a parallel check by chat. Preview and apply while preserving selection and unrelated execution. Confirm a moving border segment only on active nodes, including active checks, with no layout shift. Test reduced motion, light and dark themes, backgrounding, reconnect and transition to Skipped, Canceled or completed.
- [ ] **AC-OR-27** Verify Projects and Workbench graphs start with the assigned Coordinator centered at the top. All dependency arrows point down, parallel workers share a row and their review sits below both. Test a coordinator override, a skipped first step and a single worker in compact and expanded views. Check that the mobile list starts with the coordinator and that no extra execution or progress step was added.

## 6. Configuration, reuse and automation

Covers REQ-OR-03, REQ-OR-09, REQ-OR-10, REQ-OR-15, REQ-OR-17, REQ-OR-19, REQ-OR-20.

- [ ] Complete UI and natural-language parity across settings. Add profile round trips, templates, project knowledge selection, scheduling and bidirectional Workflow integration.
- [ ] **AC-OR-16** Ask an agent to set two workers, change the reviewer and configure direct commits without MR. Verify UI and persisted settings after reload. Change a Markdown profile and verify the rendered form. Reject stale concurrent edits and unauthorized changes.
- [ ] **AC-OR-17** Build a UGC board by chat. Duplicate, export and import into another project. Preserve routes and criteria. Exclude secrets, account bindings, activity, approvals and private assets. Keep unresolved tools inactive. Store only an approved reusable learning with a source link.
- [ ] **AC-OR-18** Trigger manual, one-shot, recurring and event-based tasks. Replay a trigger, verify a single occurrence, return a result to a Workflow and reject a recursive call. Existing standalone Workflows still execute.

## 7. Distributed placement and recovery

Covers REQ-OR-07, REQ-OR-16, REQ-OR-17, REQ-OR-18.

- [ ] Add device capability negotiation, explicit project mapping, remote admission and result transfer over linked devices. Exercise failures using two isolated daemons.
- [ ] **AC-OR-19** Coordinate on device A, execute backend work on B and UI work on A. Verify both input versions, destination permission checks, per-device CPU/RAM limits and the shared project cap. An incompatible or offline device receives no dispatch. Respect manual placement.
- [ ] **AC-OR-20** Disconnect B during writing. Do not start a second writer. Request cancellation while offline, reconnect, reconcile the original attempt and reject stale completions. Confirm no remote transcript or credentials in the local task log.

- [x] Move commits between linked laptops, so that a step needs no mapped folder there.
- [ ] **AC-OR-37** Place a step on a linked laptop that does not have the project. It starts from the exact commit, and its result passes checks, review, a later local step and delivery on the authority. Repeat with a folder of three repositories. Break the link during the work and during the transfer, and restart either laptop: no second writer starts. Refuse another laptop, a path outside Lana's area, too much history, a shallow clone, work while it is switched off, and an older Lana, each with a plain reason. The other laptop keeps no worktree after the result has arrived.

## Verification for future implementation

Run targeted Go tests for changed packages inside the project Nix shell, then the broader suites relevant to the delivery phase. Use temporary projects, fake executors and simulated devices before testing live integrations.

```sh
nix develop -c go build ./...
nix develop -c go test ./...
nix develop -c sh -c 'cd web/ui && npm run typecheck && npm test && npm run lint'
```

For UI phases verify keyboard navigation, narrow layout, large graphs, focus restoration and motion settings in a browser. Record pass, failure or unavailable coverage and the exact candidate tested for each acceptance scenario.
