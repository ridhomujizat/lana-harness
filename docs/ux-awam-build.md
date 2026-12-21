# UX for non-technical users: build notes

Source plan: `docs/plan-ux-pengguna-awam.md`. Approved design: FigCraft page
"UX pengguna awam" in `design/lana-design-system.figcraft` (r3, 2026-12-21).
This file is the contract between the parallel build streams. Every stream
works in its own worktree on branch `ux/<stream>`, cut from `feature/ux-awam`.

## Global rules

- UI labels stay in English. Do not translate the product.
- The chat stays clean: no sample prompts, suggestion chips, task cards, tours
  or permanent banners. Hints appear next to the action that needs them and go
  away when the problem is solved.
- Never promise what the system does not guarantee (draft persistence, restart
  duration, resumed tasks, permission scopes the server cannot enforce).
- Use Gr8r components from `web/ui/src/ui/gr8r/` and the existing tokens.
  No native `<select>`. No coloured left-edge accent bars on rows or cards.
- Touch targets on phone widths (≤ 640 px) are at least 44 px tall.
- Tooltips use the existing `data-tip` layer.
- Every change ships with tests (Vitest for UI, `go test` for Go).
- UI checks: `cd web/ui && npx tsc --noEmit && npx vitest run <files>` inside
  `nix develop`. Go checks: `nix develop -c go build ./... && nix develop -c go test ./web/...`.

## Stream map and file ownership

A stream edits only the files it owns. If it must touch another stream's
file, it keeps the change minimal and says so in its report.

| Stream | Plan step | Owns |
|---|---|---|
| go-roomfiles | 1B backend | `web/rooms.go`, new `web/room_attachments.go`, tests |
| ui-firstfile | 1B | `views/room-timeline.tsx` (send + attach path only), `views/attachments.tsx`, `api/rooms.ts`, composer CSS |
| ui-approval | 2A | `views/approval.tsx`, `views/approval.test.tsx`, approval CSS; one small prop wiring hunk in `views/room-timeline.tsx` |
| ui-recovery | 2B | `views/welcome.tsx`, `views/forgot.tsx`, `views/restart-dialog.tsx`, offline/unreachable UI, their CSS and tests |
| ui-connect | 1A + 3 connect | `views/setup-models.tsx` (ConnectStep, ProviderCard, ClaudeCodeCard), `styles/pages-gr8r/setup.css` |
| ui-setupflow | 3 flow | `views/setup.tsx`, `views/setup-shell.tsx`, new `views/setup-review.tsx`, `app/App.tsx` setup routes only |
| ui-nav | 4 nav | `app/Sidebar.tsx`, `app/Sidebar.test.tsx`, `app/router.ts`, `app/App.tsx` (non-setup routes), new `views/tasks.tsx`, sidebar/drawer CSS |
| ui-chats | 4-0 + chats error | `views/chats.tsx`, `views/chats.test.tsx`, chats CSS |
| ui-home | 4-1/4-4/4-5 | `views/home.tsx` (rewritten), new `views/usage-page.tsx` (old dashboard moved), `views/workbench-usage.tsx` import fix, home CSS and tests |

All `views/`, `app/`, `api/`, `styles/` paths are under `web/ui/src/`.

Stub rule: when a stream needs a file another stream creates, it adds a
minimal stub whose first line is `// STUB(<owner stream>)`. At merge the
owner's version wins.

## Contract: first-message attachments (1B)

New endpoint (go-roomfiles):

`POST /v1/rooms/{name}/attachments`, multipart form, same limits and storage
as `POST /v1/sessions/{id}/attachments` (field `files`, 20 MB per file, 10 per
message). Optional form fields: `new_topic` ("true"), `project` (project id;
present-but-empty means no project). Under the room lock it calls
`roomWebSession` (reuse the current web session of the room, or create one),
then stores the files in that session. Response 200:

```json
{ "session_id": "s_…", "created": true, "attachments": [ { "path": "attachments/…", "name": "a.pdf", "media_type": "application/pdf", "size": 123 } ] }
```

Errors: 404 `room_not_found`, 400 `invalid_request`, 413 for size, the same
error codes the session upload uses.

`POST /v1/rooms/{name}/messages` change: `session_id` is now also accepted
for a no-project conversation when that session is a top-level web/owner
session of this room created after the room's clear time (project must match
when `project` is sent). Project topics keep the current rules.

UI flow (ui-firstfile): a room with no web session (or a new topic) accepts
files into the local draft; the paperclip and drop are no longer disabled.
Nothing is created until Send. On Send: lock Send, upload each file in its own
request (first file through the room endpoint, which returns the session id;
the rest through the session endpoint), then send the message with
`session_id`. If any file fails: do not send, keep the text and every file,
mark the failed file ("Upload failed · <reason>") with Retry and Remove, and
show under the composer: "Not sent yet. Retry or remove the failed file, then
press Send. Your text is kept." Retry uploads only; after it succeeds show
"Both files uploaded. Press Send to send your message." (wording adapts to
the count). While uploading, the chip shows "Uploading…" and a "Cancel upload"
text button that drops that file only. A double click sends once.

Phone (≤ 640 px): file chips are full width, names truncate to one line,
Retry/Remove sit on their own row (44 px buttons). The chip area has a max
height (about 40% of the viewport) and scrolls on its own, so the text field
and Send stay visible when the keyboard is open.

## Contract: permission request (2A)

Card layout: icon + title ("<agent> wants to <plain action>") + "Waiting for
you · closes in m:ss"; a divider; three rows Action / Affects / Permission
(label column ~96 px); buttons. Plain words come only from data the card has
(`tool`, `argument` JSON, `risk`, `hardline`). Known file tools show the paths;
bash shows the real command in a code block. When the card cannot tell the
effect, the Effect row says "Lana can't tell what this command changes." with
an "Unknown effect" pill.

Only two answers are offered: Deny and Allow once. Remove "allow for
session" from the card (session grants match by tool name only in
`tools/permission`, so a narrower scope cannot be promised). Hardline rules
from spec 63 stay as they are.

Button hierarchy:

| When | Primary | Secondary |
|---|---|---|
| Clear action | Allow once | Deny |
| Unknown effect | Ask lana to explain | Deny; "Allow once" appears only after "Show details" is opened, never primary |
| Sensitive (hardline escalate/block) | Review details | Deny; the password or code step comes after Review details |
| Expired | Ask again | Dismiss |

"Ask lana to explain" and "Ask again" post a chat message through a new
optional prop (`onSendMessage(text)`), wired in `room-timeline.tsx` to the
normal send path. Texts: "Explain what this command will change before I
decide." and "Please ask again for: <action>."

Phone: buttons fill the width side by side (44 px), "Show details" is a text
link under them.

## Contract: recovery (2B)

- Expired link: with a password set (or when the auth state cannot be loaded,
  the safe default), title "This link has expired", body "You already have a
  password. Sign in with it.", primary "Sign in with password", link "Forgot
  password?", and no new-link rows. Before any password exists, title "This
  setup link has expired", body "Setup links work once and expire after a
  short time. Nothing in Lana changed.", section GET A NEW SETUP LINK with
  rows "Lana app on this Mac" → "Quit Lana from the menu bar and open it again.
  It opens a new setup link." and "Started from Terminal" → "Run
  `lana web reset-login`", and no "Sign in with password" button. Forgot
  password: Terminal row → "Run `lana web reset-login`", followed by "It opens
  a page where you choose a new password. Your old password stops working once
  you save the new one." Never offer restart on a public page.
- Lana not reachable: title "Lana isn't answering", body "This page can't
  reach Lana on this computer. If you typed a message, copy it before you
  reload the page." Rows: "Lana app" → "Open the Lana app. It starts Lana for
  you."; "Terminal" → "Run `lana daemon`". Primary "Try again", note
  "Checking again in 10 s…".
- Restart (signed in only): "Restart Lana?" then "N tasks are still running.
  Lana can wait up to 1 minute for them to finish. Tasks still running after
  that are stopped." List of running tasks. Buttons Cancel and "Wait and
  restart" (primary); text link "Restart now" (danger) + "stops the running
  tasks". Waiting state: "Waiting to restart", "Lana restarts when these tasks
  finish, or in 1 minute at most. You can send new messages once Lana is
  back." Per-task Done/Working, buttons "Cancel restart" and "Restart now".
  This matches the drain in `cmd/lana/drain.go` (60 s, cancel, force). With no
  running tasks keep a simple confirm.
- In-page load error (chats list): "Couldn't load chats" + "The list didn't
  load. Try again, or reload the page." + Try again.

## Contract: setup (1A + 3)

Flow is three steps: Unlock → Connect → Review ("Step n of 3"). Model, agent
and persona steps leave the flow; their routes redirect to Review so old
links still work. After Review, "Start chatting" saves and opens the chat.

Connect step:
- No account and no key: three choice cards. "I pay for Claude" (or "ChatGPT
  or Claude" only if an existing API can sign in to a ChatGPT/Codex plan from
  setup; otherwise Claude only) with Sign in; "I have an API key" (OpenAI,
  Anthropic, OpenRouter, Gemini, DeepSeek, xAI; billed per use) with "Paste a
  key"; "I have neither" with "Show me how" (opens provider docs). Continue
  disabled.
- Exactly one ready account: highlight it: name, "Signed in" pill, email,
  cost line ("Uses your Claude plan. Messages count toward the plan's usage
  limits. Lana adds no charge."), big primary "Use Claude Code". Other
  services sit under "Use a different service".
- Chosen account card: name, plan, email, a "✓ Selected" pill, "Change" link.
  An account that is only signed in shows a "Signed in" pill and a "Use for
  Lana" button. Signed in alone never enables Continue; a disabled Continue
  has its reason right above it.
- Error states inside the card: sign-in cancelled ("Sign-in was cancelled.
  Nothing was connected." + Try again), sign-in failed (+ Show error), key
  rejected (red input + "<Provider> rejected this key. Check that you copied
  all of it, and that it isn't revoked."), connected but no models (+ billing
  link, Check again, Use another service).
- Privacy line: "Lana sends your messages, the files you share, and its own
  instructions to the service you pick."
- Phone 375 px: emails wrap, action buttons on their own row, 44 px buttons,
  sticky footer with Back + Continue, no horizontal scroll at 320 px.

Review step: rows with icon, label, value, optional sub line and a Change /
Rename link: Assistant ("lana · general assistant"), AI service, Model
(recommended model for the chosen service, "Recommended for <service>."),
Permissions ("Asks you first" / "Before it changes files, runs commands, or
sends messages for you."). Collapsed "Advanced settings" holds fallback model,
background model, folder and assistant ID. If no valid recommended model
exists, the Model row becomes a required choice ("Choose one" pill) and Start
chatting stays disabled. Defaults keep the existing permission default that
asks first.

## Contract: navigation and Home (4)

Sidebar (compact, the default): Home, Chats, Projects, Workflows, Workbench,
Calendar; at the bottom "All tools" (expandable: Router, Agents, Knowledge,
Skills, Tools & plugins, MCP, Channels, Logs, Schedules, History, Usage &
cost) and Settings. Workflows and Workbench stay as top-level items by owner
decision. Every old route and deep link keeps working (the removed Tasks page
redirects `#/tasks` to `#/workflows` and `#/tasks?tab=schedules` to
`#/schedules`); the active route inside All tools opens the group. Badges:
Chats = rooms whose presence is waiting (Needs you); Workflows = workflows
waiting for the owner. Each item is counted once where it lives; Home shows
the sum. Phone: the drawer uses 44 px rows.

Home `#/home` (`DEFAULT_ROUTE` stays `#/chats`; do not change the
default landing route):
- Header "Good morning, <name>" (morning/afternoon/evening by local time;
  no name → "Good morning") and a summary line "N things need your decision.
  M are running." or "You're all caught up." when both are zero.
- "Needs your decision" cards: avatar, who · where (Chats / Workflows), the
  request label, timing line, one "Review →" button that opens the item. No
  Deny/Allow on Home.
- "Working now" list: Working pill, who, what, elapsed.
- "Recent results": three cards from the latest agent replies/files with a
  link "All results" to Chats.
- One line: "This month: about $X in API use (estimate)." + link "Usage &
  cost" to `#/usage`.
- Empty Home shows only the greeting and "You're all caught up."
- The old usage dashboard moves unchanged to `#/usage` (`views/usage-page.tsx`,
  export `UsagePage`).

Chats list (4-0): a "History" row pinned at the bottom of the list column
(icon, "History", "Older and archived conversations", chevron) linking to
`#/sessions`.
