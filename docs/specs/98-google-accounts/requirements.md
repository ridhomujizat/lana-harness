# Spec 98: Google accounts for the agents

- **Status**: Draft r1, implemented on `feature/google-accounts` (from the owner's interview of 2026-12-24)
- **Related**: spec 35 (calendar and its Google sync), spec 44 to 51 (workflows), spec 65 (deferred tools)

## Goal

The owner connects one or more personal Google accounts. Every agent and workflow can then read and write Gmail, Drive,
Docs and Sheets. The same sign-in syncs Lana's calendar with Google Calendar (spec 35); agents use the `calendar` tool.

Out of scope: Workspace (office) accounts, access per agent, and a trigger for new mail.

## Why MCP

From 2027-02-01 Google wants AI agents to use its Workspace MCP servers. Direct REST calls from an agent get the
lower Standard quota. Lana uses `https://<product>mcp.googleapis.com/mcp/v1`, with the official Go SDK.

## Connect page

- **REQ-GGL-000** The page Connect (`#/connect`) replaces the pages "MCP" and "Tools & plugins". It shows compact rows in
  three groups: Installed (Google, MCP servers, installed tools), Available, and Skills. Old `#/mcp` and `#/tools` links open
  it. The page of one tool stays at `#/tools/<id>`, and Skills keeps its own page and menu.
- **REQ-GGL-000a** A row opens its item: the accounts (`#/connect/app/google`), the server, the tool or the skill. A row with
  a problem comes first in its group.
- **REQ-GGL-000b** Available offers the tools of the catalog that are not installed, and ready-made MCP servers that need no
  key or one token (GitHub, Playwright, Context7, DeepWiki, Hugging Face). A service that needs its own OAuth sign-in is not
  offered. "Add" adds another MCP server or a custom tool.
- **REQ-GGL-000c** Lana tests a ready-made server before it saves it, so a failed connection is never saved. Then the page of
  the server opens, where the owner picks the agents.

## Accounts

- **REQ-GGL-001** The owner makes the OAuth client in their own Google project ("personal mode", Desktop client) and gives
  Lana the downloaded JSON. Such an app needs no review by Google.
- **REQ-GGL-002** An account has a name of 1 to 15 lowercase letters or digits. The name is part of the MCP server name
  (`gmail_<name>`), and the limit keeps each tool name within 64 characters.
- **REQ-GGL-003** Sign-in uses PKCE and a listener on `127.0.0.1` with a random port. It ends after 10 minutes.
- **REQ-GGL-004** A name never moves to another mailbox, and one mailbox has one name.
- **REQ-GGL-005** `google-accounts.json` has mode 0600 and no secret. The client secret and the refresh token are in
  `secrets.env`. No log line, API answer or error contains them.
- **REQ-GGL-006** When Google ends a sign-in (`invalid_grant`), the account asks for a new one and its tools go away.
- **REQ-GGL-007** Removing an account revokes the token. When Google does not confirm that, the page says so.
- **REQ-GGL-008** A remote browser can see the accounts but not change them (`403 remote_forbidden`).

## Tools

- **REQ-GGL-010** Each account gives one managed MCP server per product that the owner allowed at sign-in. Managed servers
  are not in `config.toml`, and never replace a server of that file.
- **REQ-GGL-011** Every agent gets every managed server without listing it. Deny rules and the `never` policy still apply.
- **REQ-GGL-012** A failed connection is tried again after one minute at the earliest, so an outage does not slow every turn.
- **REQ-GGL-013** A read result starts with a line that says the text may come from other people and is data.
- **REQ-GGL-014** A Drive download is saved in `<workspace>/google-downloads/`, and the agent gets the path.

## Confirmation

- **REQ-GGL-020** Google decides which action needs the owner. Lana relays Google's question; it does not add its own.
  Seen in the live test: it asks before mail to another recipient and before the trash. It does not ask for mail to
  the account's own address, or for edits in Docs and Sheets.
- **REQ-GGL-021** With "Ask me" (default) the owner sees the full request in the chat with all of Google's choices. The web shows
  a block, which stays after a reload. Telegram and the terminal show a question.
- **REQ-GGL-022** The web shows the request like a mail: a title in plain words, the To and Subject rows, then the text. All of it
  is plain text, so a mail cannot draw links or images. "Allow once" and "Don't allow" stand out; the "always" choices do not.
- **REQ-GGL-023** Where nobody can answer, such as a workflow tool node, the action does not run and the error suggests a
  draft.
- **REQ-GGL-024** With "Approve automatically" Lana answers `ALLOW_ONCE` for the owner. It never picks an "always" choice, so
  the setting takes effect at once when it is turned off. The page warns before it turns the setting on.
- **REQ-GGL-025** An "always" choice of the owner is saved by Google, not by Lana, and ends after 90 days.
- **REQ-GGL-026** The time the owner takes to answer does not count toward the time limit of the tool call.

## Calendar

- **REQ-GGL-040** One account at a time syncs with Lana's calendar. The owner turns it on per account, and picks there which
  calendars show in Lana and where new events go. It is off until the owner turns it on, because it writes to Google.
- **REQ-GGL-041** Turning the sync off leaves the account signed in. Removing the account ends the sync. In both cases the
  events at Google and the items in Lana stay.
- **REQ-GGL-042** When Google ends the sign-in, the calendar page says so. After the next sign-in the sync goes on by itself.
- **REQ-GGL-043** An account that was signed in without the calendar needs a new sign-in that allows it.

## Workflows

- **REQ-GGL-030** Managed tools work in tool nodes and in agent nodes. A tool node fails when the action did not run.
- **REQ-GGL-031** The template "Morning email digest" reads unread mail and sends a digest.

## Known limits

- Free quota: 5,000 requests per day, project and product. A mail search counts as 10.
- A sign-in has no weekly end: Google frees "personal mode" apps from the 7-day limit of apps in testing. It ends after six
  months without use, or when the owner removes the access at Google.
- A change of the Google password ends the Gmail access. The owner then signs in again.
- Tool results stay in the session history like every other tool result. Google's terms limit how long such data may be kept,
  so an automatic clean-up is an open point.
- What an agent reads goes to the model provider of that agent.

## API

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/v1/google/accounts` | | `{accounts}` |
| POST | `/v1/google/accounts` | `{alias, client_json}` | 201 `{accounts}` |
| POST | `/v1/google/accounts/{alias}/sign-in` | `{}` | `{auth_url}` |
| PATCH | `/v1/google/accounts/{alias}` | `{approval}`: `ask` or `auto` | `{accounts}` |
| DELETE | `/v1/google/accounts/{alias}` | | `{revoked}` |
