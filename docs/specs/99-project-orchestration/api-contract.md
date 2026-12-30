# Spec 99 · Proposed architecture and API

[Requirements](requirements.md) · [Delivery and tests](tasks.md)

## Integration boundaries

One authority owns each task within its project or Workbench space. The UI, a conversation, an automation and a linked device all send commands to the same Go application service. No shell or LLM call inside a store transaction.

Resolve the scope before planning. Reuse an existing authorized task association first. An explicit project origin uses its project and board. Otherwise persist a Workbench scope with owner, authority device, space ID and source session reference. Verify the space against the authenticated session. A layout ID, folder match or agent-supplied project ID cannot confer access. Never scan for a matching project or provision a placeholder. Preserve the association through pane closure, restart and retry.

Standalone tasks pin a versioned Workbench policy with stage definitions, coordinator, allowed agents, approval mode, resource limits and verification gates. Use the same planner, scheduler, review and event service. Only expose agents, memory and files authorized independently in that scope. Do not publish standalone tasks or events to Projects. Reject cross-scope references, including parent tasks, dependencies and cursors.

| Existing boundary | Extension |
| --- | --- |
| [Projects](../94-projects/requirements.md), `internal/projects`, `web/projects.go` | For project work, resolve project ID, lead, allowed members, instructions and folder before dispatch. Keep project metadata compatible. Store operational records in the daemon database. |
| `tools/task.go`, `core/tool.go`, `agent/subagent.go` | Keep the existing synchronous task and continuation contracts. Add managed delegation with validated dependencies. A missing required input must never disappear through best-effort context assembly. |
| `internal/workbench`, `web/workbench_git.go`, `web/workbench_report.go` | Bind actual session, repository, working tree and candidate version to each attempt. Keep Files and Changes following the selected worktree. Reuse provider session controls where available. |
| `internal/workflow`, `web/workflows.go` | Share scheduling and trigger primitives where compatible. Connect via task and workflow run IDs with typed input/output mapping. Keep stored Workflow graphs, rules and versioning intact. |
| [Devices](../95-multi-device/requirements.md), `internal/devices` | Extend the linked-device protocol with explicit managed execution capability. Ordinary remote browsing and live transcript rules remain unchanged. |
| `web/ui/src/views/project-tabs.tsx`, `workbench-panel.tsx`, `workbench-chat-tasks.tsx` | Mount a shared Tasks surface and session detail. Adapt existing provider activity for display. A managed attempt must have an explicit link before it can be controlled. |
| `internal/sharedmemory` and project Knowledge | Store only policy-approved reusable facts with provenance. Keep the operational event log separate. |

## Model and consistency

Use additive store migrations. IDs are opaque and scoped to a project or Workbench space. Times are UTC. Mutable aggregates have a monotonically increasing integer `revision`. Store version snapshots and artifact references rather than transcript copies.

| Record | Required data |
| --- | --- |
| Board / BoardVersion | Project, name, default flag, version, ordered stable stage IDs, display labels, applicability, transitions, role bindings and gates. Exactly one default per initialized project. |
| Task | Scope and pinned policy version, project and board IDs only for project work, optional parent, title, owner, origin chat or trigger, stage, return stage, state, reason, plan revision, authority device, outcome and timestamps. |
| Plan / Node / Edge | Immutable revision, scope, goal, rationale, requirements, expected outputs, responsible role, dependencies, failure policy and evidence requirements. Edges distinguish ordering from required named inputs. |
| Profile / Policy | Executor, allowed devices, capabilities, model and local account reference, skills, instructions, permissions, autonomy, Git actions, limits and provenance. |
| Attempt | Task, plan revision, node, sequence, device, executor session, input owner, workspace, base and candidate references, dispatch key, lease generation, usage and reconciliation status. |
| Artifact / Check / Decision | Producer and version, scope, check type, expected and observed results, evidence reference, reviewer, decision, actor, reason and time. Bind approvals to action and artifact version. |
| Evidence request / Evidence | Request: kind, description, optional node, required flag, source (owner or default). Evidence: request ID if any, task, node, attempt, candidate reference, kind, title, media type, size, SHA-256, origin (runtime, agent or owner), producer, status and time. Content lives in a file, not in the task row. |
| Event / Command / Trigger | Per-scope ordered cursor, actor, revision, redacted change, command key and result, cause chain and trigger occurrence key. Store dispatch intents atomically with state changes. |

### State rules

- Creating a task takes an optional `coordinator_provider_id`, `coordinator_model_id` and `coordinator_effort` from the choice list of that coordinator, whose models carry `efforts` and `default_effort`. The model and effort apply to this task only: to the planning step and to steps on the same agent whose stage names no agents. A model or effort that the agent does not offer is refused.
- Render the effective coordinator as the visual root above all entry nodes. Derive it from the task assignment. Keep its connectors out of execution dependencies, dispatch, cycle checks and progress. Place each work node below all of its predecessors, retaining a stable order for siblings across updates.
- Task states are `todo | queued | running | reviewing | needs_input | canceling | canceled | failed | done`. Default stage mapping puts queued and running under In Progress, reviewing under Review, and needs_input under Need You. Show unresolved failure under Need You with recovery options. Canceling retains the last column until reconciled. Custom boards map stages independently and show waiting indicators even if the owner renamed or removed Need You.
- Node states are `pending | queued | running | reviewing | needs_input | passed | skipped | failed | canceling | canceled`. Persist why a node is pending. Store manual input control and disconnected status separately. A paused controller does not imply that the underlying process stopped.
- Evaluate applicability on the pinned stage policy and plan. A skip requires an allowed rule or authorized instruction, a reason and a check that no required gate is waived. For each edge, ordering accepts passed or validly skipped predecessors. An input edge requires a valid artifact reference with a compatible version and read permission. Missing prerequisites stay blocked. Never count skipped work as passed.
- Progress is passed applicable work nodes divided by total applicable work nodes, counting leaves once. Show checks separately. For zero applicable nodes show “No applicable steps” and require an explicit disposition. Finish only when required nodes, checks and configured final actions have succeeded. Reopening creates a new revision. Retain the previous outcome.
- A rejected check creates a repair attempt for the responsible node and invalidates affected descendants' evidence. Reuse unaffected results. A plan edit invalidates stale dispatch intents. Never silently discard results from an older attempt. Record them as superseded and require reconciliation before adoption.
- Cancellation fences dispatch and pending retries in the same transaction, then signals active sessions. Each late result is recorded without advancing the graph. Disconnected attempts remain unresolved until reconciled. A confirmed cancellation cannot be overwritten by a delayed success.

### Executor and resource contract

The adapter advertises supported roles, start, observe, resume, steer, exclusive input, stop, terminal, changes and usage capabilities. Each call carries scope, task, attempt and dispatch identity. Record the external session handle before consuming progress. A coordinator needs structured delegation and result intake. A provider with display-only integration cannot claim those capabilities. Use the same adapter registry for all roles.

Resolve role defaults from project → board → stage → task override or Workbench → stage → task override. Explicit requests can narrow existing permissions. Permission checks and hard resource limits apply at every level including the target device. A role change cannot grant a broader allowance. Import/export Markdown profiles through the same validator as UI and chat, with a revision and a conflict response for stale edits. Keep secrets in their existing local stores.

1. Admit a ready attempt only when both scope and device slots are reserved, CPU and available RAM permit work, tool limits permit it and the workspace is safe. Include active coordinator and verification work in device resource accounting. Release compute slots while waiting for human input when the executor is idle. Keep live processes accounted for. Avoid a coordinator holding the last slot while waiting on a child.
2. Use fair queues across projects and Workbench spaces and separate high/low thresholds to avoid rapid start/stop cycles. Publish a precise queue reason. Set defaults from device capacity. The interview's example numerical thresholds are illustrative. Track need for user action separately from temporary pressure.
3. Persist a unique dispatch key for each attempt. After a crash query the executor by key or recorded session before resending. Reattach, collect a completed result, or surface an uncertain state. An expired lease alone cannot prove a process stopped. A fresh attempt requires a distinct key. Enforce a finite recovery policy across delegates even when optional cost limits are unset.
4. For distributed work reserve scope capacity at the authority and device capacity at the destination. Use authenticated linked-device calls, a generation per assignment and a durable destination receipt. Reject stale generations. No dispatch to an offline peer. If a running peer disappears, retain ownership and reconcile on reconnect. Do not start a second writer. Use an explicitly mapped workspace in the same scope with a verified base, or send the exact commit to a worktree that Lana owns on the destination. Otherwise keep work local or ask. Never copy credentials, raw remote transcripts or unrelated files. The destination accepts work only in its own project folders, Workbench space folders and their Lana worktrees. A linked laptop may create tasks and answer a plan approval in a Workbench space. Task settings and every other owner decision stay on the authority.
5. Match result evidence to the exact candidate. Validate a combined candidate in the integration workspace before any configured Git outcome. Record external receipts and reconcile unknown effects before repeating. Reject project deletion or unlink while active tasks are unresolved with an actionable list of blockers.

### Evidence

Evidence uses one mechanism for all executors: a folder. Before a step starts, create an empty private evidence folder for the attempt, outside every repository and worktree. Give its path to the executor in the assignment and as `LANA_EVIDENCE_DIR`. When the step ends, the runtime collects the regular files in it. An adopted Workbench pane passes paths and captions through its authenticated report tool. Native Lana agents may do the same through their task tool. The runtime adds check output and the candidate diff itself. The automatic diff never answers an evidence request. When the work ends in several parallel steps and required evidence without a step is still missing, the runtime adds one "Collect proof" step that depends on all of them and runs before the review.

The runtime also keeps what a background worker shows, without secrets, up to 4 MiB per attempt, and deletes it with the task's evidence. `GET {base}/tasks/{task}/attempts/{attempt}/output?after=N` returns `{available, text, next, running}` from byte N on. The step detail reads it only while the owner has **Show terminal** open, and then shows it live as **Terminal**.

1. Collect before the step can pass. Copy each accepted file to `<LANA_HOME>/orchestration/evidence/{task}/{evidence}` with mode 0600, then record it in the same transaction as the attempt result. A restart or replay cannot create a second copy of the same attempt and checksum.
2. Accept paths only inside the attempt's evidence folder, worktree or workspace after symlinks are resolved. Reject directories, devices, sockets and empty files. Take the media type from the content, not from the name. Limits per item: text 1 MiB, image 20 MiB, file 20 MiB, video 200 MiB. Limits per attempt: 20 items and 500 MiB. Report a rejected item with its reason. Never drop it silently.
3. A link stores the URL only. Accept `http` and `https`. The runtime does not fetch it.
4. Match collected items to the request by kind and optional node. A required item without a match gives the check `evidence_missing`, which follows the normal repair limit and then raises the decision `evidence_missing` with `retry | waive | cancel`. A waiver records actor, reason and time.
5. Evidence status is `valid | outdated | waived`. A new candidate for the producing step makes its evidence outdated. Outdated evidence satisfies no request.
6. Give the reviewer the evidence paths for the exact candidate, read-only. Reviewer output still needs an explicit verdict.
7. For a remote attempt, transfer evidence through the linked-device result channel under the same limits and verify the checksum at the authority. A failed transfer leaves the item missing.
8. Delete evidence files with their task or scope. Clean abandoned evidence folders after the attempt is reconciled.

```json
{
  "evidence_requests": [
    {"id": "evr_1", "kind": "image", "description": "Export dialog with a filter applied", "node_id": "query", "required": true, "source": "owner"},
    {"id": "evr_2", "kind": "text", "description": "Test output", "required": true, "source": "default"}
  ],
  "evidence": [
    {
      "id": "evd_1", "request_id": "evr_1", "kind": "image", "title": "Export dialog",
      "node_id": "query", "attempt_id": "att_7", "candidate_ref": "9f2c1e",
      "media_type": "image/png", "size": 184220, "sha256": "…",
      "origin": "agent", "producer": "claude-code", "status": "valid",
      "created_at": "2026-12-26T04:10:00Z",
      "url": "/v1/workbench/spaces/space_notes/tasks/task_csv/evidence/evd_1"
    }
  ]
}
```

`Task` returns both arrays without file content. A text item adds `excerpt` with at most 2,000 characters. A link item uses its target as `url`.

### Done when and review findings

`Task.done_when` is the fixed list. `TaskNode.acceptance_criteria` stays as the text that a step receives. The runtime derives it from the items assigned to that step, so older plans keep working.

1. Validate one to twenty items, each with text of at most 500 characters and exactly one check. A `command` check may name a command. Without a command the reviewer checks the item and says which test it used. An `evidence` check names an evidence request with `request_id`. Without `request_id` it gives `evidence_kind` (`text | image | video | file | link`, default `image`), and the runtime creates the required request with the item text as its description and stores its ID in the item. Default items keep `evidence_kind` until a task is created. `review` and `owner` need no target. An item without a node belongs to the final review.
2. Fix the list in the plan revision that starts work. Only an owner action can change it after that, with the expected revision. The change creates a plan revision, resets the changed items to `open` and invalidates only their results. New items in the owner's exact words of the current chat turn count as an owner action. Any other agent proposal is stored as the decision `done_when_change` with `accept | reject`. The decision carries the full proposed list in `done_when`. The screen compares it with `Task.done_when`.
3. Run `command` checks in the candidate worktree under the step's permissions, time limit and output redaction. Record the exit code and an excerpt as a CheckRecord. A command that an agent drafted gets no extra permission. If the command cannot start, the item is `needs_owner` and not `not_met`.
4. Start the reviewer only after every required `command` and `evidence` check of the candidate passed. Give it the items, the assignment, the worker's report, the Git diff, the check results, the evidence paths and the open findings.
5. The reviewer returns one JSON object in a fenced `lana-review` block. The runtime validates it and derives the outcome: a `not_met` item or an open `bug` finding rejects, a `needs_owner` item asks the owner with the decision `done_when_owner` (`approve | retry | cancel`, the item IDs in `open_item_ids`), and a `needs_verification` item stays open while the Lead locates evidence or asks the owner. Only a complete review with no blockers passes. A reviewer cannot set the result of a `command` item. Text around the block has no effect. An invalid or missing block, or an item without a result, is asked for once more and then raises `review_unclear`. A `VERDICT:` line is accepted only for a task that has no Done when list.
6. Findings have the kind `bug | missing | unrequested | note` and the status `open | fixed | dismissed`. `bug` needs a file and a trigger. Without them, store it as a `note`. `unrequested` blocks only when the change is outside the assigned scope. Reuse the finding ID when the reviewer names it or when file, kind and normalized title match.
7. On a second round drop a new finding whose lines did not change since the previous candidate, unless its `severity` is `critical` and its `category` is `security` or `data_loss`. Keep the dropped finding as a note with the reason.
8. The repair assignment contains only the open blocking findings and the items that are not met. Count it against the normal repair limit. Raise the decision `review_not_converging` with `retry | accept | take_over | cancel` at the limit, when the candidate is unchanged after a repair, or when a finding goes from `fixed` back to `open`. `accept` records actor, time and the open item IDs and sets those items to `accepted`.
9. `take_over` creates a new worktree from the reviewed candidate, stores it in `candidate_worktree` and raises the decision `owner_takeover` with `give_back | cancel`. The task stays in Need You and no agent starts, also after a restart. An agent action that restarts, skips or moves the work fails with `control_conflict`. `give_back` commits the owner's files and records them as a completed attempt of the last work step before the review, with the executor `owner` and its diff. The step checks, the `command` and `evidence` checks and the review then run again, with room for one repair that starts from the owner's commit. Without a change only the checks and the review run again. A missing folder fails with `worktree_missing` and leaves the decision open. In a plain folder the owner works in the project folder itself.

```json
{
  "done_when": [
    {"id": "dw_1", "text": "A title with a comma stays in one column", "source": "owner",
     "check": {"kind": "command", "command": "go test ./export -run TestCSV"},
     "node_id": "csv", "status": "met", "reason": "exit 0", "candidate_ref": "9f2c1e"},
    {"id": "dw_2", "text": "The export contains only the filtered rows", "source": "agent",
     "check": {"kind": "review"}, "status": "not_met",
     "reason": "Archived notes are still exported", "candidate_ref": "9f2c1e"}
  ],
  "findings": [
    {"id": "fnd_1", "kind": "bug", "status": "open", "done_when_id": "dw_2",
     "title": "Archived notes are exported", "file": "export/query.go", "line": 48,
     "trigger": "Filter by tag while one matching note is archived",
     "severity": "major", "category": "behavior", "first_round": 1, "last_round": 1}
  ],
  "review_round": 1,
  "review_limit": 2
}
```

Item status is `open | met | not_met | needs_owner | accepted`. Item source is `owner | agent | default`.

### Stage assignment policy

Store a separate policy per stage and role on the pinned BoardVersion or Workbench policy. Each choice references a versioned profile. A native profile resolves an authorized agent in that scope by ID. A tool profile resolves a supported adapter. The following example uses fictional identifiers. Populate actual IDs from the authorized catalog.

```json
{
  "stage_id": "in_progress",
  "role": "worker",
  "mode": "lead_chooses",
  "choices": [
    {
      "id": "small",
      "profile_id": "lana-rina",
      "provider_id": "commandcode",
      "model_id": "deepseek/deepseek-v4.1-flash",
      "account": {"mode": "auto"},
      "use_for": "Localized fixes with clear acceptance criteria"
    },
    {
      "id": "complex",
      "profile_id": "claude-code",
      "model_id": "claude-opus-5-6",
      "account": {"mode": "pinned", "device_id": "studio", "ref": "acct_work"},
      "use_for": "Cross-package changes and complex debugging"
    }
  ]
}
```

1. An absent policy inherits the existing role profile. An explicit policy requires distinct choice IDs and at least one choice. Mode `fixed` requires `fixed_choice_id` in the set. Omitted provider, model or account inherits the profile setting. A task override selects an authorized choice, with optional narrower model or account constraints. Retain the agent identity when applying overrides. Reject incompatible combinations instead of ignoring them.
2. Use [Router accounts](../77-workbench-router-accounts/requirements.md), `router/models.go`, adapter capabilities and device policy. Resolve account eligibility locally. For pooled Claude accounts reuse `router/pool.go` ordering, excluding disabled, signed-out, disallowed, incompatible or temporarily unavailable accounts. A named account uses its own explicit authorization and device binding. An identical display name on another machine cannot satisfy that binding. Do not offer pool selection on an adapter lacking that feature.
3. Filter permissions, membership, role independence and capability requirements before presenting options to the lead. For `lead_chooses`, accept one allowed choice ID and a concise user-facing justification per node. Never accept arbitrary commands, account credentials or new permissions as part of selection. If no choice is usable, distinguish transient queue pressure from a missing owner decision.
4. Preview returns a recommendation, reason, availability and policy revision with no worker dispatch or reservation. Revalidate membership, revision, model, capacity and account before launch. Persist requested and resolved assignments with the attempt, including its dispatch key. On resume reuse that binding. A new attempt may rerun Auto selection. A pin remains binding until explicitly changed. Restrict account details to authorized viewers and give the coordinator only the safe profile labels it needs.

### Claude Code conversation entry

Proposed adapter: a Workbench-scoped MCP tool named `lana_task_start`. Reuse the pane check in `internal/workbench/inpane.go`, the session guidance in `cmd/lana/workbench_hook.go` and the local tool registration pattern in `cmd/lana/memory_mcp.go`. Keep memory tools separate. Advertise the task capability only when supported. The existing SessionStart hook alone does not start a task.

1. The adapter instructs Claude Code to call the tool on an explicit owner request for managed work, including a reference to the preceding conversation. The agent supplies a concise goal, constraints and relevant artifact references. The daemon binds the authenticated device, pane, provider session, current owner turn, space, available folder and any explicit project origin. Never trust model-provided identity, workspace paths or a keyword match as authorization. Verify the owner instruction against the originating turn. Ask inline only for an unclear goal or target.
2. Resolve a prior association first. Use a stable command ID derived from the verified source session and owner turn. Serialize manual conversion and chat activation for the same work. Persist the source association, task creation and planning intent atomically. Return the existing task after a duplicate invocation or lost acknowledgement. A new turn about linked work may amend that plan through the usual action service.
3. Dispatch through the same managed task service as New task. Bind active edits to their actual workspace and current executor. Adopt or reconcile that attempt before assigning any overlapping work. Never send competing instructions to a busy session, start a duplicate Claude process or hold the tool call open waiting for its own session to finish. If handoff is required, reserve conflicting work until the original writer stops.
4. Return a durable receipt promptly. The original pane renders a task summary keyed by task ID and updates it through the event cursor for that scope. Opening the optional graph, closing it or reconnecting cannot create another task. Follow-up decisions use the existing action and decision APIs with revision checks. Daemon events must never be echoed back as new owner prompts.

Example receipt for an accepted standalone task

```json
{
  "task_id": "task_csv",
  "scope": { "kind": "workbench", "space_id": "space_notes" },
  "project_id": null,
  "board_id": null,
  "state": "running",
  "plan_revision": 1,
  "source_session_reused": true,
  "next_action": null
}
```

For a required approval, return the pending decision reference and no dispatch. Proceed without a project. Only an unclear goal or target requires clarification before creation. For unavailable transport, preserve the request for an explicit retry and reconcile by identity before resubmitting.

### Questions of workers

1. The prompt of a `work` step tells the worker to end with one fenced `lana-question` block: `question`, `choices` (at most 6) and `why`. A worker of an `external` step adds `"acted": false` when it asks or refuses an input before it acted. Without it, `reconcile_uncertain` follows before the step runs again, and the lead does not answer its questions. The attempt ends as `completed` and its work stays in the worktree. The runtime raises the decision `worker_question` with the proposed `choices`. Node checks and proof are skipped for that attempt, and no retry is counted.
2. `questions` is `auto | lead | owner` on the task and in the settings of the scope. The task's value comes first, then the settings, then `auto`.
3. When the lead answers, the decision has the status `with_lead` and a plan node of kind `answer` with the ID `answer_<decision id>` runs with the role coordinator. The node does not count in the progress and clients do not show it. The lead returns one fenced `lana-answer` block with `owner`, `answer` and `why`. An unusable answer, a failure, `owner: true`, or a fourth question of the same step changes the decision to `pending` for the owner.
4. The response to `worker_question` is free text. A response that reads `cancel` is an answer here. It does not cancel the task.
5. Skipping, retrying or changing the step, or cancelling the task, sets its open question to `invalidated`. A resolved question stays valid when the step runs again.

## HTTP and agent commands

Proposed bases are `/v1/projects/{id}` and `/v1/workbench/spaces/{space_id}`. Share task and orchestration handlers with authentication, CSRF and access checks on the resolved scope and each child resource. Board endpoints are project-only. Agent tools call the same service with the originating principal and scoped permissions. Treat worker and template text as data.

| Method and relative route | Behavior |
| --- | --- |
| GET /boards, POST /boards | List current board versions or create from blank, template or validated draft. |
| GET /boards/{board}, GET /boards/{board}/versions/{version} | Read definition or pinned snapshot. |
| POST /boards/{board}/preview, POST /boards/{board}/apply | Preview proposed edits and impact, then apply a matching preview with migration scope and stage mappings. |
| GET /v1/workbench/task-folders?dir=… (no scope base) | Name the project, the task and `taken_over` for each given folder that is a task worktree. The Workbench then labels the space and pane with project and task key, and shows a line with the task title. Its `Task details` button opens the task beside the terminal, the same view as on the project page. |
| GET /tasks, POST /tasks | Filter by board, state, parent and cursor, or create a request with title, brief, optional parent, roles, `evidence_requests` and start intent. Only project requests accept board filters or a board ID. |
| GET /tasks/{task} | Return snapshot with effective permissions, stage, progress, plan, attempt summaries, allowed actions and current event cursor. |
| POST /tasks/{task}/preview, POST /tasks/{task}/actions | Preview or perform start, move, revise_plan, edit_plan, restore_plan, set_strategy, skip, steer, take_over, give_back, stop_attempt, retry, pause, resume, set_priority, follow_up, keep_workspace, restore_artifact, cancel or reopen. Include target node or attempt when relevant. |
| GET /tasks/{task}/evidence/{evidence} | Return the file after the scope check, with byte ranges for video, `nosniff` and a private cache. `?download=1` forces a download. Serve HTML, SVG and unknown types only as a download. |
| POST /tasks/{task}/actions with `request_evidence` | Add `evidence_requests` items to a task. An active step receives them before it can pass. A finished Workbench task reopens with one evidence step and a new plan revision; a finished Project task gets a follow-up task. |
| POST /tasks/{task}/actions with `set_done_when` | Owner only. Replace the `done_when` list with the expected revision. Creates a plan revision, rechecks changed items and keeps the other results. An agent uses `propose_done_when`, which creates the decision `done_when_change`. |
| POST /tasks/{task}/actions with `use_result` or `undo_result` | Owner only, on a finished task. Add the result to the project folder, or take it out. `result_place` says where it is (`project` or `branch`), `integrated_ref` names the commit, and `result_repos` lists the parts in a folder with many repositories. When the result cannot go in, the task gets a decision `result_approval` (`approve`, `reject` with a comment, `keep`) or `git_integration` (`save`, `repair`, `retry`, `keep`). |
| POST /tasks/{task}/actions with `push_result` | Owner only, on a finished task whose repository has a remote. Push the result as its own branch. `pushed` lists the branches (`repo`, `remote`, `branch`, `ref`, `url`, `pull_request`). A question before or after a push is the decision `push_approval` with the action `push_result` (`approve`, `keep`) or `push_failed` (`retry`, `keep`). |
| POST /tasks/{task}/actions with `set_questions` | Owner only. Change who answers the questions of this task (`questions`: `auto`, `lead`, `owner`). An open question moves to the lead or back to the owner. |
| POST /tasks/{task}/decisions | Resolve a pending check or input request once, with decision ID, candidate reference and response. When a coding tool has no quota left, Lana does not try again: decision kind `quota` offers retry, reassign (with `choice_override`, the agent) and cancel. With `resume_at` set, Lana answers retry by itself at that time. |
| GET /orchestration/settings, PATCH /orchestration/settings | Read effective values and sources, update scoped policies, profiles, schedules and automation bindings. Device-wide limits use the device settings authority. |
| GET /orchestration/choices | Filter by applicable board, stage, role and device. Return authorized agents and tool profiles with supported models, account modes, safe labels and availability. `cannot_work` tells why a tool may only review and lead on this laptop. `laptops` lists the linked laptops that are online, each with its `tools`, its own `cannot_work` by tool, and a `reason` when it takes no step at all. A stage choice names a laptop with `device_id`, and a plan step names it with `laptop` (id or name). |
| POST /orchestration/assignment-preview | Evaluate a task ID or sample brief against a saved or draft stage policy. Return the recommendation and eligible alternatives. Save stage policies through board preview/apply. |
| POST /boards/{board}/export, POST /boards/import | Produce a sanitized definition or validate and preview an inactive template. Enable only after local bindings and permission checks. |
| GET /tasks/events?after={cursor} | Scoped event stream. Resume after cursor, deduplicate by event ID. On expired cursor fetch a snapshot and resume from its cursor. |

Routes between linked laptops, below `/v1/peer/orchestration`. Each needs the secret of the link, and the caller is always the laptop that the secret belongs to:

| Method and path | Behavior |
| --- | --- |
| GET /capabilities | Tools and versions, `cannot_work`, `takes_commits` (absent on an older Lana) and the switch for incoming work. |
| GET /commits/{project} | The commits that the caller sent before, so that it sends only what is new. |
| PUT /commits/{project}/{attempt}/{commit} | A Git bundle, at most 1 GB, streamed to a file and verified before use. It is stored under refs that Lana names. `commits_too_large`, `invalid_commits`, `inbound_off`. |
| POST /dispatch | With `own_worktree`, start in a new worktree at `base_ref`. `repos` limits a folder with many repositories. `commits_missing` when that commit was never sent. A dispatch with a mapped `workspace_path` works as before. |
| GET /attempts/{attempt}/commits | A Git bundle with the result of a completed attempt of the caller. |
| PUT /proof/{project}/{attempt}/{evidence} | One proof file for a review that runs on the other laptop, sent before the dispatch. At most 200 files and 200 MB for one review. `attempt_started` when that attempt already runs, `too_much_proof` above the limit. |

A choice in a stage policy takes an optional `effort`, which must be one of the efforts of its model. A step of that stage starts with it.

The lead agent sets the stages of a board in chat with `orchestration_task`, operation `board`: `title` (the board name), `stages` (name, and optionally profile, model, effort, instructions and approval) and, to change a board, `board_id`. It needs an owner turn. Lana adds Todo, Review, Need You and Done. A new board becomes the default board, and a changed board counts for new tasks only. In a changed board, a field that is left out keeps its value. Without `stages` the operation lists the boards.

Claude Code keeps the version of a tool that a conversation loaded first. Lana therefore lists `orchestration_task` as always loaded. When a resumed Claude Code conversation last received another version, Lana puts the current description and input schema in front of the next owner message, once. The session meta event stores the version (`task_tool`).

`revise_plan` accepts `steps` and/or `remove_steps`: a step with an existing id updates only the fields it supplies, a new id adds a pending step, and steps not named keep their state, candidate, worktree, attempts and checks. Omitted `title`, `goal`, `scope_paths`, `depends_on`, `expected_outputs`, `checks` and `agent` stay as they are; an explicit empty array clears an optional list; required checks always stay unchanged (a given `checks` list replaces the optional checks and adds new ones); a changed step goes back to pending with its dependents' evidence invalidated, and a changed running step has its attempt stopped. Dependencies generate order edges with no duplicates. A removed step must not be running, must not hold a required check, must not be bound to a done when item and must not be a dependency of a remaining step. On the local Workbench/MCP path, `revise_plan` with neither `steps` nor `remove_steps` is refused with `invalid_request` because `chat_instruction` only appends a new step in a Workbench task. `retry` carries `message` (else `chat_instruction`, else `reason`) to the worker as the retry note, and the note is cleared when that attempt succeeds. `skip` stops the step's running attempt while the task keeps running, and `stop_attempt` on a skipped step only stops the attempt without changing the task state or stage.

Changes of a Project plan all go through one calculation, for the preview, the action, an approval and the lead's next part:

- `edit_plan` takes `edits[]`, one proposal of 1 to 100 changes in order: `{op, node_id, step, depends_on, choice_id, contract}` with `op` `add_before`, `add_after`, `add_parallel`, `edit`, `reassign`, `set_dependencies`, `remove`, `skip` or `contract`. `add_after` without `node_id` adds the step after all work and before the review. A new step without an agent or files gets those of the step beside it. `reassign` by the owner also pins the agent. An optional `title` (also for `revise_plan`) renames the task together with the change. A change that waits for the owner names the new title in its question and applies it only after the approval. An optional `brief` does the same for the description that every worker reads; after the plan is approved, or when the owner wrote it, only the owner can allow that. With `revise_plan` the review moves behind the new steps at the end of the work. A change that leaves work without the review is refused, also when it replaces all steps.
- A chat holds one open task. A second `create` changes nothing and says so. With `separate_task` it makes another task.
- `edit_plan`, `revise_plan` and `propose_done_when` need no tool permission while the first plan waits for the owner: nothing runs yet, and the owner approves the plan as it is then.
- `revise_plan` with `chat_instruction` reads only clear edits in English and Indonesian about the selected `node_id` or one named step. Anything else is refused with `edit_unclear`, with `details.question` and `details.targets[] {id, title, note}`, and changes nothing.
- `revise_plan` with a whole `plan` takes the definitions of the steps. States, results, reviews and required checks come from the daemon's record.
- `restore_plan` takes `plan_revision` and makes a new revision from the saved `plan_history` (the last 50 changes, in GetTask only). A finished step that acted outside the project stays finished.
- `set_strategy` takes `strategy` (`auto`, `single`, `swarm`), `workers` (the most at once, 0 for no limit) and `workers_exact`. Create takes the same fields. Only the owner sets it. A number that the limits never allow is refused with `workers_over_limit`.

The preview returns `impact` with the added, changed, removed, stopped, rechecked and kept steps, the new dependencies, the checks that count no longer, and `needs_owner`. A preview is bound to the actor, the task revision and the exact request: another request with its `preview_id` is refused with `preview_mismatch`, an old one with `stale_preview`.

An agent may add work and checks, run steps in parallel, change the dependencies of steps that wait and give them to another agent. For removed or skipped work, a stopped running step, files outside the approved ones, work outside the project or a replaced agent that the owner chose, the daemon asks the owner with a decision `plan_change` (`plan` is the proposed plan, `reason` says why; responses `approve` and `reject`). The current plan goes on meanwhile. Only one is open, and a newer one replaces it. When the plan moved on, `approve` asks again about the new result; `stale_plan_change` means that it can no longer be applied. Nobody can drop a required check or the only review of some work: `review_protected`. Other codes: `duplicate_step`, `missing_input`, `unknown_contract`, `invalid_contract`, `strategy_single`, `no_change`, `unknown_plan_revision`, `task_ended`.

The draft of the lead holds at most 12 steps, but a plan has no such limit. `refine_after` in a draft names steps after which one more planning step (`plan-N`) adds the next part. It only adds steps. A part that repeats the titles and files of finished steps, or the next part after three parts that brought nothing new, asks with `plan_change` in every approval mode. A part without new work ends the planning, and a part that cannot be used twice asks the owner (`escalation`). Under ask_first the first approval covers more work in the approved files; other files or work outside the project ask with `plan_change`. A draft can also hold `strategy`, `contracts[] {name, text}` and, for each step, `group`, `inputs[] {step, name}`, `contracts[]`, `expected_outputs[]`, `stage` and `external`.

On a board with several work stages the lead also drafts the plan and gives each step a `stage` (id or name). The agents of a stage are the owner's choice. When the draft names an agent that the stage does not list, the stage chooses, and a stage without agents is asked for. On a board with one work stage without agents the lead may name an agent of the project, but never itself. A draft cannot leave out a stage with a required gate. The last steps of a stage carry its gates, so the owner approves a design once, and the steps of later stages wait for that. Stages that no step uses do not apply. The Workbench keeps its rule: there, several work stages are the plan.

In a project chat, `POST /tasks/activate` starts a task on an explicit request, or on a plain yes in a later turn after it was declined as ordinary talk. "Discuss first" starts nothing, and "plan first" creates the task with ask_first.

### Project Task Graph

The rules of [project-task-graph-plan.md](project-task-graph-plan.md) hold for Project tasks (`scope.kind` is `project`). Where they differ from the text above, they win. A Workbench task keeps the older behaviour. All fields below are optional, so tasks saved by an older Lana still load.

| Action | Input | Effect |
| --- | --- | --- |
| `pause`, `resume` | `reason` | `pause` blocks every new start at once and stops all running attempts. `task.pause.state` is `pausing` until each stop is confirmed, also on a linked laptop, and then `paused`. A restart keeps the pause. `resume` goes on from the saved checkpoints. |
| `set_priority` | `priority`: `high`, `normal` or `low` | Orders future slots only. A step that has waited long rises, so Low also runs. Create takes the same field. |
| `follow_up` | `message` | A Done task never changes. This makes one new task with `follow_up_of`, also when the command is repeated. `reopen` and `request_evidence` on a Done task do the same. |
| `keep_workspace` | `keep`, default true | Keeps the temporary folders. Without it they go seven days after Done (`cleaned_at`). Project files, history and requested proof stay. |
| `restore_artifact` | `artifact: {id}` | Owner only, for a project folder without Git. Makes a new version from an earlier one and never overwrites a file that changed since. |

`GET /tasks/{task}/artifacts/{artifact}` returns exactly that version of an output, with the same checks and headers as the evidence route.

Decisions that only a Project task has:

- `stage_assignment` with `missing[] {stage_id, stage_name, role, node_ids}` asks once for every stage of the plan without an agent. The response `assign` needs `assignments[] {stage_id, role, choice_id, persist}`. Without `persist` the choice holds for this task only. Asked after the work started, it holds only the steps that it names.
- `reconcile_uncertain` asks what an external step did when its answer was lost. `approve` means that it happened, and `retry` runs it again. Lana never repeats it by itself. It asks the same when an external step already acted and would run again, for example because one of its inputs changed: `action` is `reconcile_before_retry`, `reason` names the change, `approve` keeps the result and `retry` acts once more. `retry` is accepted on the task only, not in a chat. After `approve` a missing output, a failed check or a file outside the scope no longer stops the step; the summary of the attempt names it, and files outside the scope stay out of the result.
- `publish_approval` with a `node_id` asks before a step with `external` starts (`approve`, `cancel`; `skip` leaves it out). It is not asked when the owner approved the plan that held the step, because `plan_approval` names each external step in its `reason`, or when the owner created the task with that plan. The approval of another step, such as a design, allows no external step, and an edit allows none either, also not an edit of the owner.
- A permission counts for the exact action that the question showed, and `plan_approval`, `plan_change`, `publish_approval` and `reconcile_uncertain` follow the same rule. `reason` holds the action in full: title, goal, instructions, criteria, expected outputs, the version and text of each contract, and where its inputs come from (`Works from`). `decision.allows` maps each external step to a permit, which holds the same parts and one entry for each input. An input that is there counts with its version and content. An input that still has to be made counts with the assignment of the step that makes it, which `reason` then lists too, with its contracts and its own inputs.
- Lana compares the permit after every change and again right before the step starts. Whatever changes one of its parts (`edit_plan`, `revise_plan`, `restore_plan`, `set_done_when`, `record_artifact`, `restore_artifact`, a new result of an earlier step), by whom ever, ends the permission. So does a version that somebody reports in place of an output that the plan still had to make. An open `plan_approval`, `plan_change` or `reconcile_uncertain` then gets the new text and a new `id`, and an open `publish_approval` becomes `invalidated` and is asked again. An answer to the earlier `id` is refused. Going back to the earlier text does not bring the permission back.
- Other branches, the agent of a step, the order of dependencies, the priority and a step that just finishes as planned do not matter. When a step names the output that it takes (`inputs`), the other outputs of the same producer do not matter either, also not by way of another step. Without a name the whole result counts. Steps that are done stay done.
- An approved `plan_change` allows only the external steps that it adds. A `plan_approval` or `plan_change` answered in a chat, and a `plan_approval` answered from a linked laptop, allow no external step: each one asks on the task. Agents cannot `steer` a running external step. Full auto asks too, because no setting allows external actions in advance.
- While `reconcile_uncertain` is open, no change of that step is accepted, also not from the owner: `outcome_unknown`. Stopping a running external step asks `reconcile_uncertain`.
- `retry` of a step that still runs is refused with `attempt_active`.
- An agent cannot retry a step with an open question to the owner: `owner_decides`.
- An agent cannot move an unfinished or paused task to Done: `not_finished`.
- The session of a worker can only record proof for its own step (`report_evidence`). It cannot start, change or answer a task, and it starts no other agents.
- A stopped attempt stays `canceling` until its laptop confirmed the end, and its step does not start before that.
- A decision about one step (`node_id`) holds only the steps behind it. The task then shows in Need You and its other branches go on.

What a worker reports, in the `lana-result` block: `outcome` (`done`, `failed`, `invalid_input`), `summary`, `outputs[]`, `checks[]`, `error_code`, `reason`, `input_problem` and `learned[]`. Lana checks each output and stores `attempt.result`. An `input_problem` goes to the step that made the input, and the steps that use it are compared again. `attempt.inputs[]` holds the exact versions that the attempt worked from; an empty digest means unknown, never unchanged.

A failed step goes on from `attempt.checkpoint`: repairs up to the retry limit, one by default, then up to two strategy changes per step. The first change gives the step to another allowed agent when there is one, and otherwise asks the lead for new instructions. A later change is allowed only for a failure with a new cause: Lana asks the lead first, and the lead may give exact commands for the worker to run in the step's own folder. Another allowed agent takes over only when the lead cannot answer. A failure with the same cause again goes to the owner, and so does any failure after two changes. Lost connections get one delayed retry without consuming a repair. Project reviews normally stop after two rounds. A new blocker may trigger a read-only Lead plan for one worker, up to five automatic rounds in total. When the Lead cannot give a plan, the owner gets `review_not_converging` with its normal choices. A proof gap may instead ask the Lead for evidence once per candidate. An explicit owner retry still grants another round.

Within a priority tier, pending Lead work favors security or data loss, blocked branches with multiple dependents, review repairs, worker recovery, then proof verification. Waiting tasks retain aging and device limits. When three or more tasks overlap in a project chat, the task bar carries routine completion and quota updates. Decisions and failures still reach the owner. The last task of the batch sends one closing notice that names the others.

`limits.max_tokens` is no longer offered for a project. A stored limit stays in force until the owner clears it. Lana never moves work to a paid account by itself: `accounts[].paid` and `paid` of a choice mark them, and `attempt.auto[]` names what Lana chose. `models[].paid` marks models of a paid provider: an agent that puts a step on a paid agent, provider or model gets `paid_model`, unless the owner chose it for that stage. A paid worker in a plan that the lead drafts is left out, and `stage_assignment` asks the owner when no other agent fits. `dsh` counts as paid in a project.

A linked laptop copies commits and proof in parts: `GET /v1/peer/orchestration/parts/{project}/{attempt}/{digest}` returns how much arrived, and the commit and proof PUT routes take `offset`, `size` and `digest`. An older Lana gets whole files.

The chat of a task hears of questions, a wait for quota, the end and a failure, once each. What was lost because Lana stopped comes at the next start.

The response `revise_plan` to a `plan_approval` needs a comment with the wish. The lead then writes a new plan and the owner is asked again. A plan without a planning step goes back to Todo for a change by hand. Until the owner approves a new plan, an agent cannot start, retry, skip or move the task (`gate_pending`), and a change by an agent asks the owner again.

A task made in a chat sends a note to that chat when it has a new question for the owner, is done or failed. The note wakes the agent, which reports to the owner. It is not an owner turn, so the agent cannot answer the question.

Create and `revise_plan` refuse a step that could never run with `invalid_step`: an unknown kind or role, a stage that the board does not have, an agent that is not available, or a path outside the project. A step that did not change is not checked again. Settings refuse an agent with `invalid_profile`, `invalid_coordinator` or `invalid_reviewer`. A board needs a stage of the kind done.

A task whose earlier task was canceled, failed or was removed asks the owner with a `dependency_lost` decision. `continue` drops that dependency and starts the task, `cancel` cancels it.

An automated check ends after two minutes. Lana then stops it with every process that it started, and asks the owner. A tool that ends or is canceled is stopped in the same way.

The owner may answer a pending decision in chat. The agent then calls `orchestration_task` with `decide` and the owner's exact words. Lana checks these words against the log: they must be in the owner's message, or in the owner's answer to a question, of the same turn, and later than the decision. A worker, a scheduled turn or an agent on its own cannot answer. A publish approval and a push approval always need the task card. When steps that act outside the project still have no permission after the answer, the tool result has a `note` that names them, so the agent does not say that they run by themselves.

In a Workbench pane, Claude Code uses these tools under the same rule. Lana compares the words with the prompts that the pane's hook recorded after the decision.

- `lana_task_answer` (`POST /v1/local/workbench/orchestration/tasks/{task}/answer`) resolves a pending decision of a task of this pane.
- `lana_task_settings` (`GET` and `POST /v1/local/workbench/orchestration/settings`) reads or changes `questions` and `autonomy` of the space. A change needs a prompt that the owner typed in this pane.
- `lana_task_action` with `set_questions` changes one task.
- `lana workbench task-wait <task id>` runs in the background of the pane. It ends with a short text when the task needs the owner or has ended, so the agent can tell the owner.

A chat message closes an open question of the same session, and then starts the next turn. Lana does not take it as a confirmation.

Mutations carry a unique `command_id` and, for an existing aggregate, `expected_revision`. Return the prior result for an identical replay by the same authorized actor. Reject key reuse with new content. Apply and event publication share a transaction. Preview is read-only. Bind preview IDs to the actor, payload, impacted revisions and scope. Invalidate on drift. For board migration accept `future | active | selected` and explicit IDs for selected. Keep earlier snapshots readable.

Example resolved node in a bug-fix plan, followed by a move request that must still pass verification.

```json
{
  "id": "design",
  "state": "skipped",
  "reason": "Parser-only fix has no visual change",
  "rule_id": "non_visual_bug",
  "actor": "project-lead",
  "plan_revision": 3,
  "at": "2026-12-26T02:00:00Z"
}
```

```json
{
  "command_id": "move-42",
  "expected_revision": 12,
  "action": "move",
  "stage_id": "done",
  "preview_id": "impact-41"
}
```

Return the updated snapshot or a 202 receipt with command and task IDs for asynchronous effects. Use the existing error envelope `{"error":{"code":"gate_pending","message":"Review is still required","details":{"node_id":"review"}}}`. Use 403 for forbidden actions, 404 for inaccessible resources, 409 for stale previews, revisions, conflicting control or pending gates, and 422 for invalid graphs, routes or policy. Include safe recovery options.

Event types cover board and plan revisions, task moves, skipped stages, resource waits, attempt updates, ownership changes, evidence, decisions, cancellation and terminal outcomes. Return references to permitted detail views. Preserve original scope, authority and run IDs across both surfaces. A recurring occurrence uses schedule ID and scheduled instant, an external event uses source and event ID. Propagate the cause chain across Workflow calls and reject a repeated ancestor.

## Local project worker activity

Open Steps and expand an attempt to inspect optional `metrics`. The daemon counts batches of overlapping tool calls from structured CLI events. The time spent in recognized wait-only batches is part of tool time. Estimated model time includes CLI and network overhead outside tool batches. Missing telemetry means the adapter did not report it. Last input size is available only for message-level usage. The snapshot stores aggregate counters, timestamps and a warning. It omits tool inputs and outputs.

Project settings accept `limits.progress_window` from 1 to 10000. The default is 15 repeated tool rounds. New inputs or results and advancing progress reset the count. Wait-only batches break the streak. Elapsed time alone never triggers this detector. For isolated, task-owned Git work without external actions, Lana compares worktree state at each threshold. With unchanged state, Lana checkpoints and requests a strategy from the lead after two windows when lead answers are enabled. Otherwise it tries one fresh session after three windows. A changed or unreadable worktree prevents intervention at that threshold.

Workers run focused regressions after edits. Lana checks scope, expected outputs and configured step commands independently. Review commands run against the combined candidate. A deterministic Done When command or automated review gate can opt into reuse with `cache_key`, for example `"cache_key": "go1.26-local-fixtures-v3"`. Change this identifier whenever untracked dependencies, tool versions or fixtures change. Leave it unset for live or stateful commands. The runtime looks for a successful, valid check of the same task, clean Git tree, command, key and process environment in the current daemon lifetime. Each reused check records `details.reused`. Existing acceptance of a met Done When item for its current candidate still applies. Worker step checks run fresh.
