# Project Task Graph — implementation plan

28 December 2026 · Baseline `9843bb0c` · Earlier audit `ac9af716`

## Goal and scope

An owner can delegate coding, research, marketing, document or video work, change the plan while it runs and resume from the last safe result. Independent branches keep moving. A task reaches Done only when its applicable checks, owner decisions and delivery requirements are satisfied.

Implement this in Project task details and the shared orchestration engine. Leave Kanban, board editing and migration, column moves, and Workbench UI out of scope. Workbench keeps its List and existing detail. Test shared behavior for regressions. Track the earlier Todo dispatch, board version and migration findings separately.

Read [requirements.md](requirements.md), [api-contract.md](api-contract.md) and [tasks.md](tasks.md). Treat the API contract as a proposal. Recheck current code and tests before changing anything. Extend existing paths, including storage and event replay. Avoid a second scheduler, graph store or mandatory prompt framework. [PURE COORDINATOR](https://gist.github.com/r17x/a0cbc4fb9a9919fe0b47ed964326b0a8) informed the worker contract, failure handling, checkpoints and verification. Its sequential waves, fixed budgets and full downstream resets do not apply.

## Owner decisions 1–53

These decisions govern Project tasks. Later decisions supersede earlier alternatives. In particular, remove peer messaging, sub-leads and automatic reopening of completed tasks from any earlier draft. Preserve legacy records. Reconcile conflicting Project requirements, API examples and acceptance tests when implementing each phase. The delivery sequence below maps these decisions to code and tests.

### Execution and recovery

1. **Hybrid control.** The Lead plans and the owner can inspect, steer or revise the graph from chat or node actions. Use automatic layout.
2. **Adaptive authority.** Within the approved goal the Lead can refine pending work. Apply the approval rules below consistently across tools, chat and UI.
3. **Independent branches.** Release a step as soon as its own dependencies pass. A local failure holds only the affected consumers.
4. **Resume before retry.** Preserve the task ID, successful steps, safe files and history. Repair from the latest usable checkpoint. Bound repeated failures and escalate when strategy changes fail.
5. **One Pure Coordinator.** The Lead plans, delegates, diagnoses, verifies and communicates. It may draft lightweight contracts. Workers create deliverables and implement changes.
6. **Communication through Lana.** The engine routes evidence, questions and decisions. Workers cannot message or command peers, read their transcripts or spawn other agents.
7. **Shared context.** Maintain scoped goals, criteria, decisions, contracts, artifact references, blockers, findings and handovers. Record the source and revision of material decisions.
8. **Resumable workers.** Release idle resources. Prefer a compatible previous session. Otherwise supply a focused handover and verified workspace to a replacement.
9. **Adaptive review.** Check high-risk inputs before consumption. Use automated checks for simple work. Review the integrated result against Done when. Stop after two automatic reviews or earlier on stalled progress.
10. **Selective revision.** Identify affected steps before changing a running plan. Version the graph and artifacts separately. Protect independent results and running attempts.
11. **Adaptive monitoring.** Show live activity and actual blockers. Keep completed cards full size with a Done badge. Expand details on demand. Only show measured progress.
12. **Resource scheduling.** Respect global, project and device limits. Adjust admission to actual capacity and make queue reasons visible.
13. **Workspace isolation.** Choose Git worktrees, document versions, asset folders, dataset snapshots or a combination according to the work. Serialize incompatible writes.
14. **Capability matching.** Apply owner choices and stage eligibility before selecting an available, capable worker. A profile preference never grants tool access.
15. **Hybrid storage.** Keep drafts and checkpoints in task storage. Promote verified deliverables into the project. Preserve provenance and prior versions.
16. **Impact analysis.** Check hashes, consumed versions, dependencies and local validators first. Ask the Lead about ambiguous changes only. Reuse compatible results.
17. **Token efficiency.** Send deltas and references. Keep scheduling, routine monitoring, status updates and deterministic checks in the engine.
18. **Quota policy.** No extra token ceiling per Project task. Track usage, respect account quota and never switch automatically to paid credit. Keep retry and review limits independent of tokens.

### Planning and swarm execution

19. **Artifact handoff.** A consumer reports a missing or invalid input with its version and evidence. The engine identifies the producer, routes a scoped repair, verifies the replacement and resumes affected consumers. Ambiguous ownership goes to the Lead.
20. **Selective context.** Give each worker its instructions, relevant criteria, decisions, input versions and retry context. Retrieve further authorized material through the engine.
21. **Contract-first planning.** Establish shared interfaces before parallel execution. Frontend and Backend can use one API contract. Visuals, narration and music can use one storyboard. If an input later changes, check its impact before accepting downstream output.
22. **Dependency types.** Distinguish independent work, shared contracts, required outputs, resource waits, approvals and integration joins. Reuse order and input edges plus existing admission and decision rules. Resource waits do not create graph dependencies.
23. **Contract creation.** Reuse a valid existing contract. The Lead writes simple contracts into the plan. Delegate complex research, design or analysis to a specialist.
24. **Minimum necessary steps.** Combine related small work. Split when dependency, risk, independent verification or useful parallelism warrants it. Skip unnecessary planning sessions.
25. **Execution strategy.** Support Single, Auto and Swarm. Default to Auto. Respect explicit worker counts, roles and assignments. Treat a requested count as a ceiling unless the owner explicitly requires an exact count. Report infeasible requests without creating idle jobs.
26. **Multiple groups, one Lead.** Group workers by domain, phase or output. Groups are logical views with no coordinator session. No sub-leads or recursive agent spawning.
27. **Elastic workers.** Start only ready work. Reuse compatible sessions and release capacity as parallelism drops. One worker can handle several related steps.
28. **Authority across groups.** The single Lead owns shared contracts, cross-group dependencies and scope escalation. The engine dispatches workers and manages slots across groups.

### Assignment and placement

29. **Capability discovery.** Combine verified runtime, tool, skill, MCP, permission and device capabilities with owner preferences. Refresh on configuration changes and recheck availability before dispatch.
30. **Stage-first assignment.** Before execution, ask once about all applicable AI stages missing candidates. Skip unused stages and engine-only checks. Offer Project agents, an explicitly authorized external profile or the Lead profile in a separate worker session. Never silently assign a missing stage. Enforce independent review requirements even when profiles are reused.
31. **Assignment lifetime.** A chat or UI selection applies to this task by default. Only an explicit persistent choice updates future stage defaults. Pin active task choices across reloads.
32. **Multiple instances.** Allow concurrent sessions from one profile. Account for shared quota and provider capacity. Add no per-profile concurrency setting.
33. **Model and effort.** Inherit stage settings. Support Fixed and Auto separately. Respect explicit choices and record actual values.
34. **Account routing.** Reuse Lana account routing. Auto considers quota, priority, load and availability. Never silently substitute pinned accounts. Wait for reset or request a decision when eligible quota runs out.
35. **Device placement.** Respect fixed placement. Auto compares permission, capabilities, CPU, RAM, GPU, connectivity, available inputs and transfer cost.
36. **Artifact distribution.** Prefer data locality. Reuse Git transfer for code. Transfer only missing authorized content, resume large copies, verify integrity and return results to the owning device before remote cleanup.

### Retention and knowledge

37. **Retention.** After Done retain temporary worktrees and intermediate artifacts for seven days by default. Keep workspace opts out. Exclude active, paused, failed and unresolved work from automatic cleanup. Preserve final project files, graph history and requested proof according to their respective lifetimes. Never delete owner source files. Session history follows Lana policy.
38. **Follow-ups.** Every follow-up to a Done task gets a new linked task with its own graph, criteria and history, including bug fixes, minor revisions and additional proof. Preserve the original outcome. Retry unfinished work in place.
39. **Inheritance.** Supply relevant summaries, decisions, contracts and artifact references. Validate against the latest project state. Avoid replaying the task chain.
40. **Automatic learning.** Save reusable, verified knowledge through existing Project Knowledge and Memory policies without asking per item. Deduplicate and link to the source. Exclude secrets, client data, raw logs and transient progress. Allow owner correction and removal.
41. **Knowledge versions.** Keep an active version and change history. Reconcile explicit owner decisions, verified current state and prior decisions. Distinguish desired state from observed state. Clarify unresolved contradictions before using them.
42. **Retrieval.** Always include mandatory instructions. Retrieve relevant active knowledge and authorized excerpts for the Lead and each worker. Avoid duplicate injection and routine model calls.

### Controls and lifecycle

43. **Immediate Pause.** Persist the pause request and block dispatch immediately. Request stop for every active attempt without waiting for step completion. Keep Pausing until confirmed, including offline attempts. Resume explicitly from validated progress. Keep Stop Step, Retry, Cancel, Take over and Give back distinct. No second Force Stop control.
44. **Important events only.** Notify the originating chat on completion, required decisions, unanswered questions, exhausted recovery or quota, and terminal failure. Deduplicate across reconnects. Keep routine updates in Activity.
45. **Final report.** Provide a concise, verified summary with relevant deliverable actions. Use structured results when sufficient. Link optional proof only when requested.
46. **Activation.** Explicit commands or natural-language requests activate tasks under existing autonomy rules. Ordinary discussion stays in chat. Suggest conversion for complex work and wait for consent. Preserve relevant context and avoid duplicate writers on conversion.
47. **Planning depth.** Scale exploration with uncertainty, complexity and risk. Respect explicit requests for deeper planning or discussion before execution.
48. **Progressive refinement.** Establish the goal, Done when and overall dependencies early. Dispatch approved ready work while refining uncertain branches from new results.
49. **Scope-based approval.** Under Ask First, obtain initial approval. Reuse it for compatible refinement. Require approval for material changes or additional permissions. Never infer permission from a new graph edge.
50. **Question resolution.** Check instructions, contracts, artifacts, knowledge and prior decisions first. Escalate reasoning to the Lead and unresolved owner decisions to Need You. Batch related questions and resume only the affected steps.
51. **Automatic restart.** Automatically recover previously active tasks after daemon restart. Reconcile attempts and external receipts before replay. Keep paused tasks paused, pending decisions intact and completed work untouched.
52. **Priority.** Default to Normal. Allow High and Low via chat or UI. Favor High for future slots, retain fairness and prevent starvation. Never preempt healthy work solely for priority.
53. **Adaptive grouping.** No fixed product limit on total task steps. Keep small graphs flat. Collapse large graphs by phase, domain or deliverable with counts, status and blockers. Expand on demand. Groups add no work, sessions or dependency barriers. Keep technical request limits, cycle checks and duplicate detection.

## Implementation boundaries

| Actor | Owns |
| --- | --- |
| Owner | Goals, Done when, explicit assignments, permissions, approval of material changes, intervention and final unresolved decisions. |
| Lead | Planning, delegation, diagnosis, testing, review, recovery and communication. Can draft simple coordination contracts. Never writes deliverables or implementation code. If workers are unavailable, queue, reassign within policy or ask the owner. |
| Go engine | Dependency readiness, admission, durable state, tool permissions, quota, progress signals, routine retries, checks, artifact versions and event delivery. Routine polling uses no model calls. |
| Worker | Produces or repairs a scoped output in its own session. Reports invalid inputs and questions to the engine. No peer messaging or delegation. |
| Reviewer | Compares the actual candidate against Done when and applicable checks. Routes proven defects to the responsible worker. Suggestions stay nonblocking. |

### Change authority

- Preserve existing initial plan approval and execution modes. Existing permissions, owner takeover and required checks apply to every path.
- Within approved scope the Lead may add work or checks, parallelize independent steps, adjust dependencies of pending steps and reassign eligible unpinned workers. Record actor, reason, affected IDs and revision in Activity.
- Obtain owner approval before deleting work, interrupting active work for replanning, changing scope, targets or Done when, or overriding a pinned assignment. External actions such as publishing, email and ad spending require applicable authorization. Delivering a file grants no publishing permission.
- Owner edits through chat and UI use the same preview and apply service. A proposed revision cannot silently weaken a gate. Owner acceptance of unmet criteria must follow existing explicit decision rules.
- Keep related work in one task across retries. Keep graph history and artifact history independently restorable. Restoring a plan creates a new revision and never silently overwrites files or repeats external actions.

## Delivery sequence

Implement and test the following decision sets in order. Check every numbered decision against the final result.

| Phase | Primary decisions | Deliverable |
| --- | --- | --- |
| 1 | 1–2, 5–7, 9, 19–20 | Authority, completion and worker contract |
| 2 | 3–4, 8, 43, 50–51 | Independent recovery, questions, pause and restart |
| 3 | 10, 21–28, 46–49 | Planning, activation, graph revisions and approval |
| 4 | 13, 15–16, 36–39 | Versioned artifacts, retention and linked tasks |
| 5 | 12, 14, 17–18, 29–35, 40–42, 52 | Eligibility, placement, knowledge and resource policy |
| 6 | 11, 44–45, 53 | Monitoring, notification and grouping |

Begin each phase with a failing test or a documented gap in coverage. Reuse behavior already proven by tests. The first release checkpoint is phases 1–3, with a usable recovery path and safe plan editing. Phases 4–6 complete the scope.

### 1. Protect completion and persist worker results

Start with `internal/orchestration/{graph,types,service_exec,review_checks,step_approval}.go`, `store/orchestration.go` and `web/orchestration.go`.

- Reproduce the audit finding in `CheckRequiredGates`. Add a passed node with a required stage-level approval and no duplicate node check. Adding a skipped sibling must leave the task blocked. Resolve the matching approval and verify completion. Test fully skipped stages under the existing applicability rules and preserve mandatory evidence.
- Test the real completion path, repeated evaluation, stale candidate approvals and the absence of duplicate decisions. Keep verification results bound to the output they checked.
- Extend the existing dispatch and result records only where fields are missing. Identify scope, task, step, plan revision, attempt and dispatch key. Send the goal, allowed inputs with versions, permitted tools, expected outputs, relevant criteria and last safe checkpoint.
- Normalize worker responses into outcome, short summary, output references, checks, optional progress and a stable error code with reason on failure. Validate claimed files and results before marking success. Handle older adapters explicitly. Keep terminal logs separate from structured results.
- Save state transitions and events consistently with revision checks. Reject stale completions and replay duplicate messages without applying them twice. Use additive changes and test old tasks with missing fields.

**Exit test** — A duplicate result, a skipped sibling or an outdated approval cannot complete an unverified task. A valid result survives daemon restart.

### 2. Resume work and recover only the affected branch

Inspect `service_exec.go` including `ReconcileOnStartup` and `ReconcileRemoteAttempt`, plus `adapters.go`, `handover.go`, `dependency_lost.go`, `questions.go` and `quota.go` in `internal/orchestration/`.

- Persist dispatch intent before launch. Checkpoint accepted output versions, validated intermediate progress, session and workspace references, unresolved blockers, attempts and strategy changes. On restart reconcile the original attempt before dispatch. An unreachable remote worker has unknown status. Never start a second writer while its ownership is unresolved.
- Allow idle sessions to stop. Resume the original session and workspace when supported and efficient. Otherwise hand a replacement the latest safe files, input versions, completed work, failure summary and next action. Keep prior attempts inspectable. If there is no safe checkpoint, retry only the affected step from validated inputs.
- Use dependency readiness instead of a global wave barrier. Keep independent branches running during failure or a step-scoped question. Respect genuine task-wide approvals, cancellation and exclusive takeover.
- Detect lack of progress using repeated equivalent failures or tool calls, output changes, job progress and connection state. A quiet terminal alone is insufficient. Distinguish an active render, a disconnected session and a worker awaiting input. Probe the executor before interrupting work.
- Use bounded recovery via existing policy. Suggested default for new work is one repair followed by one changed strategy if needed, then Need You. Keep infrastructure retries separate, bounded and backed off. Do not consume a review round for a transport retry.

| Condition | First response |
| --- | --- |
| Connection lost or timeout | Reconcile the job and any external receipt before retry. Escalate uncertain side effects. |
| Quota exhausted or tool unavailable | Choose an authorized alternative or wait for reset. Preserve pins and avoid paid fallback. |
| Invalid output or failed verification | Give the producing worker the precise failure and last valid output. |
| Missing input or incorrect assumption | Trace the dependency to its source. Reopen only the responsible work and revalidate consumers. |
| Repeated failure without progress | Lead changes instructions, method, model or eligible worker. Save the strategy revision and reason. |
| Missing permission or material ambiguity | Request a scoped decision through Need You. |

**Exit test** — Fail Backend testing after implementation while Frontend continues. Restart the daemon, reconnect and repair Backend from its checkpoint. Keep the successful Frontend attempt and run Integration once. Simulate an offline laptop, a long render with progress, a repeated failing tool call and a lost publish response.

### 3. Make graph edits predictable in Project

Trace `PreviewTaskAction`, `PerformTaskAction` and `applyChatGraphEdit` in `internal/orchestration/service_tasks.go`. Inspect `web/ui/src/api/orchestration.ts` and `web/ui/src/views/{project-tasks,task-detail,task-graph,task-model}.*`.

- Route source-chat requests and edits without a reachable lead through a common structured proposal. Pass task ID, base revision and selected node ID. Coordinator selection targets the whole task. Ask for clarification if the target disappears or intent is ambiguous. Never turn an unrecognized instruction into an executable step.
- Offer Add before, Add after, Add parallel, Change dependencies, Edit and Reassign through node actions. Keep automatic layout. Expose Retry with guidance, Skip, Stop and Take over only when supported and allowed. Provide equivalent keyboard and mobile step-list controls.
- Preview changed dependencies, additions, removals, skips, invalidated outputs, affected checks and running work that would stop. Cancel leaves execution untouched. Keep ordinary guidance separate from plan revision.
- Validate cycles, dangling references, duplicate IDs, required inputs, authority and checks at preview and apply. Bind the proposal to actor, scope, task, base revision and exact change. Reject altered or stale proposals. Replaying Apply must have one effect. Preserve unaffected running attempts and reject superseded results.
- Save a revision summary and support reverting through the same preview flow. Reconcile current attempts and artifact compatibility before restoring any prior plan.

**Exit test** — Reproduce the old fallback with “Hapus langkah review”. A mandatory review stays protected and no new work step is appended. With A feeding B and C, followed by D, select B and request “Tambahkan tes paralel”. Preview E depending on A and joining D where applicable. Preserve C’s attempt. Test both routes, stale preview, cancel, duplicate apply, a cycle and reload.

### 4. Track artifact versions and verify the right work

Build on `PlanEdge`, `Artifact` and `CheckRecord` in `types.go`, then inspect `result.go`, `git.go`, `evidence.go`, `donewhen.go`, `findings.go` and `review_round.go`.

- Distinguish ordering dependencies from consumed inputs. Record exact version and digest or stable provider revision, producer, attempt, location and validation state. Track a segment or scene only when the format supports it. Never assume a missing digest means unchanged.
- Keep drafts and checkpoints in task storage. Use isolated Git worktrees for code, separate asset versions for creative work and snapshots for data where appropriate. Permit compatible writes in parallel. Serialize or explicitly merge conflicting writes. Delegate content conflicts to a worker.
- Compare inputs, instructions, tool settings and relevant criteria locally before regenerating. Reuse a validated output when still compatible. Follow actual consumers, run cheap checks and give the Lead only ambiguous differences. Stop invalidation at unchanged outputs when downstream checks remain valid.
- Derive checks from output type and risk. Examples include tests for code, source checks for research, duration and playback for video, and brand review for a campaign. Require high-risk checks before dependent use. Evaluate final integration against each Done when item. Collect optional owner-facing proof only when requested.
- Permit at most two automatic review rounds. Keep stable finding IDs and compare severity, evidence and changed output. Stop earlier on no progress or a returning fixed defect. Send unresolved items to Need You with the existing owner choices. Preserve the second-round restrictions in REQ-OR-44.
- Promote verified final results to the project workspace before Done when delivery is required. Preserve existing files and earlier versions, detect destination conflicts, record delivery and support safe restore. Keep publishing separate. Support preview, download and version history according to artifact type and permissions.

**Exit test** — Change one script sentence after a video preview. Reuse research and unaffected visuals. Recheck narration and subtitles, regenerate affected segments when possible and render the final video from current inputs. A failed render resumes from usable assets. Test a non-Git project, a conflicting destination, partial delivery recovery and optional proof.

### 5. Improve assignment, shared context and resource use

Inspect `service.go`, `resources.go`, `quota.go`, `questions.go`, `adapters.go`, `orchestration_accounts.go` and `web/ui/src/views/task-settings.tsx`.

- Filter on authorization, capabilities, tools, skills and device support. Respect owner pins first, then stage preferences. Rank eligible choices by availability, quota and fit. Explain assignment and fallback in Activity. If a pin cannot run, wait or request an explicit change.
- Enforce global, project and device ceilings. Adjust admission for CPU, RAM, tool slots, quota and conflicting writes. Prefer work that unlocks dependencies while preserving fairness across tasks. Release slots only after confirmed suspension. Show the actual queue reason.
- Keep a task-scoped record of goals, criteria, decisions, contracts, artifacts, blockers, findings and handovers. Resolve questions through the engine and route repairs to the producer using artifact provenance. Route architecture or scope changes to the Lead. Pass only relevant updates and references. Keep raw transcripts, private data and secrets out of shared context.
- Use engine events for routine scheduling, validation and monitoring. Wake the Lead for consequential decisions. Track usage by attempt, step, agent and task. Show missing usage as unknown. Avoid replaying full logs or sending the entire graph to every worker.
- **Token policy** — No additional per-task token ceiling for new Project tasks. Follow provider quota. Do not switch automatically to paid credit. Keep explicit cost, runtime and permission controls. This changes the Project token-limit behavior described in REQ-OR-17. Check `CheckBudget`, settings, API and chat together.
- **Proposed compatibility rule** — Remove the token-limit input for new Project configurations. Keep legacy positive limits visible and effective until the owner explicitly clears them. Do not silently discard stored limits or change Workbench policy. Document the transition in the implementation PR.

**Exit test** — Queue twelve independent jobs with four available slots. Verify fairness, pin handling, quota exhaustion, restart and no duplicate launches. Run a routine status update loop with a fake model and assert zero inference calls. Test new and legacy settings, unknown usage and paid fallback denial.

### 6. Show progress and recovery in Project

- Keep the coordinator first and exclude it from progress counts. Align parallel nodes and route dependencies downward. Keep completed steps and groups full size with a Done badge. Show live activity on running nodes, reasons on blocked or failed nodes, and only measured progress. Keep layout stable as status changes.
- Highlight dependencies and consumers for the selected step. Add Focus active step with a chooser for multiple workers. Collapse completed branches without hiding blockers or pending decisions.
- Reuse existing detail views for instructions, worker and device, live output, relevant changes, verification, requested proof, artifacts and attempt history. Show recovery reason, what was reused and what must run again. Never display unsupported actions or invented percentages.
- Preserve selection, focus, zoom and scroll on live updates and reconnect. If a selected node disappears, focus a surviving predecessor or the coordinator and explain the change. Respect reduced motion.

**Exit test** — Inspect a wide graph, a long chain, multiple running branches and a failed branch on desktop and phone. Repeat with keyboard, light and dark themes, reduced motion, a backgrounded tab and reconnect. Verify Project-only controls stay out of Workbench.

## Cross-phase acceptance tests

Use these fixtures as additional regression tests. They cover interactions that isolated unit tests can miss.

| Scenario | Expected result |
| --- | --- |
| Planning with empty Design and Review stages | One request lists both missing assignments. An unused stage and automated checks are excluded. Choose the Lead profile for one role and verify a distinct session. A task-only assignment leaves defaults unchanged. |
| Five ready workers using one eligible profile, two free slots | Start two distinct sessions. Queue the rest. Account usage aggregates across tasks. Honor the configured model, effort and device. A new High task gets priority at the next opening without interrupting either worker. Low eventually runs. |
| Worker rejects an incomplete API contract | Route a structured finding to the producer. Verify no peer messages or transcript access. Revalidate affected consumers against v2. Preserve unrelated successful outputs. |
| Pause, disconnect and restart | Block new dispatch immediately. Persist outstanding stops across restart. Confirm remote state before allowing a replacement. Ordinary active tasks recover automatically. Explicitly paused tasks wait for Resume. |
| Seven-day retention and follow-up | Advance a fake clock across the cleanup boundary. Preserve retained workspaces, original inputs and project deliverables. Request more proof after Done. Create exactly one linked task on replay without changing the earlier result. |
| Knowledge changes across tasks | Save a reusable decision automatically. Supersede it with a verified update. Retrieve the current scoped version once. Confirm another project cannot read it and the owner can correct or remove it. |
| Chat activation and completion | Discuss a campaign without starting work. Approve conversion once. Refine pending work without another scope prompt. Hold an external publish for authorization. Reconnect and verify one completion report with the correct output and no routine retry spam. |
| Large plan with cross-group edges | Grow a fixture to 100 steps across several drafts. Collapse groups, expand a blocked consumer and inspect its producer in another group. Verify unique progress counts, one Lead, zero group sessions and unchanged dispatch order. Reject repeated equivalent expansion without useful work. |

### Implementation notes

- `internal/orchestration/plan_draft.go` currently sets `maxDraftSteps = 12`. Treat this as a bounded draft, not a total graph limit. Support incremental additions with stable IDs, revision checks and whole-graph validation. Check other validators and model prompts for conflicting assumptions. Use pagination or incremental rendering where needed.
- Validate the new linked-task behavior against existing Project reopen and proof-after-Done paths in `service_tasks.go`, `evidence.go`, tools and Project UI. Keep historical data readable. Distinguish requests for new work from viewing, downloading or undoing an existing result.
- Test pause and restart against persisted state with fake clocks and delayed callbacks. A late completion cannot clear a pause or enqueue successors. Reconcile uncertain external effects without reissuing them blindly.
- Keep event payloads scoped and small. Persist command identity for deduplication. Gate new Project behavior by task scope, including shared views. Avoid changing unrelated clients.

## Verification and handoff

Use isolated temporary projects, fake executors, fake clocks and simulated devices before live integrations. Keep real publishing, paid calls and production data out of test fixtures. Run focused tests during each phase and the following checks before handoff.

```sh
nix develop -c go test ./internal/orchestration -count=1
nix develop -c go test ./store ./web ./tools -run 'Test.*(Orchestr|Task|Graph)' -count=1
nix develop -c sh -c 'cd web/ui && npm run typecheck && node node_modules/vitest/vitest.mjs run task orchestration --maxWorkers=4 && npm run lint'
```

For each phase report the candidate commit, changed files, scenarios passed or failed, unavailable coverage and remaining risks. Include the coding and video scenarios, plus a marketing campaign that reaches owner approval without publishing twice. Compare model calls and regenerated outputs before and after a small edit. Report measured savings only. Preserve unrelated changes. Do not commit, push, deploy or release without an explicit request.
