# Spec 95: Multi-device (Lana on two laptops)

- **Status**: Approved r2 (2026-12-22: implemented on development in d65c910a, which the owner pushed and released). r1 approved by the owner ("approve semua"); r2 adds the home network path and
  the per-laptop Connection setting (D2 revised, D13, D14, REQ-MDV-090…097), asked by the owner the same day.
  REQ-MDV-061 was corrected in r1: Knowledge pages have no edit action today, so remote pages are read-only.
- **Branch**: `docs/multi-device`, from `development` (0.6.0-beta.38, a64f1dd2).
- **Design**: FigCraft page "Multi-device" in `design/lana-design-system.figcraft`, frames MD·0 to MD·13
  (r3, after two design audits). MD·0 holds the decisions and the rule below.
- **Related**: spec 57 (remote access over Tailscale), spec 63 (hardline floor), spec 48 (Knowledge page),
  UX r2 Workbench (space list, tab strip, ⌘T launcher).

## Problem

The owner works on two laptops: a MacBook Pro and a NixOS laptop. Each can run its own Lana, but the two do not
know about each other. To use an agent, a terminal or a note from the other laptop, the owner must walk over to it
or open its web UI in a separate browser tab through spec 57.

## Decisions (owner interview, 2026-12-21)

| # | Question | Answer |
|---|---|---|
| D1 | How do the two Lanas relate? | Equal peers. Each Lana is complete and keeps working when the other is off. |
| D2 | Network (revised r2) | The home network (same LAN) or Tailscale, chosen per laptop (D13). No SSH. |
| D3 | First link | Settings › Devices › Link a laptop: pick a Lana found on the tailnet, type the 6-digit code it shows. |
| D4 | Workbench | Terminals of both laptops in one list, grouped per laptop. A new terminal can start on either laptop. Full control, no unlock. |
| D5 | Agents | An agent runs on the laptop where it is stored. Agents of the other laptop show in Chats with a laptop label and can be chatted with. |
| D6 | Knowledge and memory | Each laptop keeps its own, as today. While the other laptop is online, its knowledge shows with a laptop label and agents can read it. |
| D7 | Remote tools | Agents may use the terminal, files and MCP servers of a linked laptop. **No approval step.** Only the hardline floor of the laptop that runs the call applies. |
| D8 | Remote chat history | Read live from the agent's own laptop. Never cached on the viewing laptop. |
| D9 | Laptop offline | Treated as not linked: its agents, terminals and knowledge are hidden. Nothing is queued or cached. |
| D10 | Router | Accounts stay per laptop. An API key can be copied to a linked laptop that is online. Sign-ins (Claude, Codex, Antigravity) cannot be copied. |
| D11 | Install on NixOS | A NixOS module in the Lana flake, and `lana service install` for other Linux and macOS. |
| D12 | Older Lana on the other laptop | Stay linked. Hide what the older one cannot do and say how to update. |
| D13 | Path between laptops (r2) | Manual per laptop: Auto (home network when both are on it, Tailscale when apart), Home network only, Tailscale only. |
| D14 | What the owner sees of the path (r2) | Only Online or Offline, never the path or latency. A toast when a laptop goes offline. |

## The baseline rule

- **REQ-MDV-001** With no linked laptop, or with every linked laptop offline, every screen, menu, tool list and
  API response that a single-laptop owner sees is the same as Lana 0.6.0-beta.38. No laptop filter, banner,
  group, "Run on"/"on" chip, "Copy to…" item, laptop label, or extra agent tool appears.
- **REQ-MDV-002** Multi-device parts appear only while at least one linked laptop is online, and only where they
  are needed: laptop groups and chips in Workbench, the "on" chip in the ⌘T launcher, laptop labels on remote
  agents, knowledge pages and tool calls, "Copy to…" in Router, the remote tools of agents.
- **REQ-MDV-003** The local laptop is never named outside Settings › Devices. The sidebar brand stays as today.
- **REQ-MDV-004** Offline is shown only (a) for a remote terminal or remote chat that was open when its laptop went
  away, (b) in Settings › Devices, which always lists every linked laptop, and (c) as one toast when a laptop goes
  offline (REQ-MDV-097).

## Linking

- **REQ-MDV-010** A Lana can be linked to a Lana found on the same home network (REQ-MDV-093) or on the same tailnet
  with the same Tailscale login. Over Tailscale, requests travel through Tailscale Serve (spec 57) over HTTPS. Over
  the home network, they use the peer listener of REQ-MDV-092. Browser routes stay on loopback only.
- **REQ-MDV-011** The Settings nav gets **Devices** in the Workspace group, after Remote access (MD·1). Its header
  has the title, one line of description and a "Link a laptop" button. It lists this laptop ("This laptop"
  tag, host name, Lana version) and every linked laptop (name, host, version, Online or "Offline · last seen …",
  agent and space counts while online, the Connection select of REQ-MDV-090, Unlink).
- **REQ-MDV-012** "Link a laptop" opens a dialog (MD·2) that lists Lanas found on this network ("On this network")
  and tailnet devices of the same login ("On Tailscale"). A laptop found both ways is one row, under "On this
  network", with "also on Tailscale". A device that answers as Lana is linkable. A device without Lana says so ("Lana is not running there"). A phone says "Open
  Lana there in the browser instead". The dialog has Look again and a help text naming the NixOS option.
- **REQ-MDV-013** Pairing (MD·3): choosing Link asks the other Lana to show a 6-digit code. The other laptop shows
  it in a dialog over any Lana page and as a system notification, with "Don't link". The owner types the code on
  the first laptop. A code expires after 5 minutes. 5 wrong codes, "Don't link", or expiry cancel the request.
  At most one pending request per laptop.
- **REQ-MDV-014** A successful link stores a separate secret for each direction on both laptops (owner-only file,
  0600). Every request between linked daemons carries the secret, and is refused (401 `peer_unknown`) without a
  valid one, even from the same tailnet login.
- **REQ-MDV-015** Unlink on either laptop removes the link on that laptop at once and tells the other laptop when it
  is online. After an unlink, the removed laptop's secret is refused on both sides.
- **REQ-MDV-016** A Tailscale path needs Tailscale Serve on both laptops. When a link may use Tailscale (Auto or
  Tailscale only) and Serve is off on this laptop, Lana turns it on the same way spec 57 Enable does. Browser remote access (spec 57 `[web.remote] enabled`) stays a
  separate setting: with it off, browsers from the tailnet are still refused, and only requests from linked
  laptops (REQ-MDV-014) are accepted.
- **REQ-MDV-017** The protocol works for more than two laptops. The UI is tuned for two.

## Online state

- **REQ-MDV-020** Each daemon checks every linked laptop at least every 15 seconds. A laptop is Online after one
  good answer and Offline after 3 failed checks in a row, or at once when a proxied request fails to connect.
- **REQ-MDV-021** Each answer carries the other laptop's Lana version and the list of features it supports
  (D12). A feature the other laptop lacks is hidden for that laptop, and Settings › Devices shows "Older Lana" with
  the update command for NixOS (`nix flake update lana && sudo nixos-rebuild switch`) (MD·9).
- **REQ-MDV-022** Going online or offline updates open pages within 2 seconds, without a reload.

## Workbench

- **REQ-MDV-030** While a laptop is online, its spaces show in the space list under a group named after that
  laptop, after Other spaces (MD·4). Its terminals show inside its spaces exactly like local ones (Needs you,
  Running, Idle, tab strip, pane header, Files, Changes), plus a laptop chip on the space switcher and the pane
  header, and "NixOS laptop online" in the footer.
- **REQ-MDV-031** Opening a remote space shows that laptop's terminals, files, git changes and previews. Typing,
  resize, restart, close, Files, Changes and FigCraft preview all act on that laptop.
- **REQ-MDV-032** The ⌘T launcher (MD·5) gets an "on <laptop>" chip after the folder chip, defaulting to the laptop
  of the focused space. Its menu lists "This Mac" and each online laptop. Agents, accounts, folders and Browse come
  from the chosen laptop. An agent that is not signed in there offers "Sign in there".
- **REQ-MDV-033** A remote terminal that loses its laptop shows "NixOS laptop went offline" in the pane with Close
  pane (MD·8). The terminal is not killed on its laptop. The remote spaces leave the list.
- **REQ-MDV-034** Linked laptops get full terminal control. The spec 57 view-only and unlock rules apply only to
  browsers, not to linked laptops.

## Chats and agents

- **REQ-MDV-040** While a laptop is online, its agents show in Chats with a laptop label under the role (MD·6). They
  have no laptop filter. Opening one shows its chat read live from that laptop, and sending runs the turn there,
  with that laptop's providers, tools, knowledge and memory.
- **REQ-MDV-041** A remote chat that loses its laptop stays readable with a one-line notice and a disabled
  composer: "NixOS laptop is offline" (MD·8). Nothing is cached after the chat is closed (D8).
- **REQ-MDV-042** Approvals and questions of a remote agent (Needs you) show on Home and in the remote chat with the
  laptop label, and are answered on that laptop.
- **REQ-MDV-043** Creating, editing and deleting a remote agent is not offered. Its View profile is read-only, with
  "Edit on NixOS laptop".

## Remote tools for agents

- **REQ-MDV-050** While at least one linked laptop is online and Settings › Devices "Let agents use linked laptops"
  is on (default on), agents on this laptop get tools to run, on a linked laptop: a terminal command, file read,
  write, edit, glob and grep, and that laptop's MCP tools. With no linked laptop online, the tool list is the same
  as today (REQ-MDV-001).
- **REQ-MDV-051** A remote tool call runs on the target laptop as its Lana user, under that laptop's `auto` trust
  policy and its hardline floor (spec 63). There is no approval step on either laptop (D7). A hardline refusal is
  returned to the calling agent as the tool result, with the laptop's name.
- **REQ-MDV-052** Every remote tool call shows in the chat with a laptop label (MD·7) and is written to the audit
  log of both laptops: calling agent, laptop, tool, arguments (secrets masked as today), result size, outcome.
- **REQ-MDV-053** Output, time and size limits are the target laptop's limits for the same local tool.
- **REQ-MDV-054** If the target laptop goes offline during a call, the call fails with `laptop_offline` and the
  agent is told. A call is never retried on its own.
- **REQ-MDV-055** The target laptop can turn off "Let linked laptops' agents use this laptop" in Settings ›
  Devices. Then its remote tools disappear from the other laptop's agents.

## Knowledge and memory

- **REQ-MDV-060** Each laptop keeps its own knowledge and agent memory, as today (D6). Nothing is copied.
- **REQ-MDV-061** While a laptop is online, Knowledge Graph and Pages also show its pages, with a laptop label in
  the list and the reader, and "Saved on <laptop>" (MD·13). There is no laptop filter. A remote page is read-only
  like every page today; its "Ask <agent>" opens that agent's remote chat. Review and Activity stay local.
- **REQ-MDV-062** An agent's knowledge search and read include the online laptops' pages, labelled with their
  laptop. Knowledge writes, journal passes and memory writes stay on the agent's own laptop.
- **REQ-MDV-063** With every linked laptop offline, Knowledge shows only local pages, as today.

## Router

- **REQ-MDV-070** An API-key account's ⋯ menu gets "Copy to <laptop>…" for each online linked laptop (MD·9). With
  none online the menu is as today.
- **REQ-MDV-071** Copy sends the key to the other laptop over the link and saves it there as a Router account of the
  same kind and name (a numbered name if taken). The key is never shown or logged. Usage is counted per laptop.
- **REQ-MDV-072** Sign-in accounts (Claude Code, Codex, Antigravity) have no Copy item.

## Install and run on Linux

- **REQ-MDV-080** The Lana daemon, the Workbench core and the web UI run on Linux (amd64, arm64) with the features
  this spec needs. macOS-only parts (Lana.app, menu bar, macOS notifications, launchd) are hidden there.
- **REQ-MDV-081** The Lana flake exports `nixosModules.lana` with `services.lana.enable`, `services.lana.user`,
  and `services.lana.package`. It runs the daemon as a systemd user service of that user, starts it at login and
  restarts it on failure. Self-update is off for this install; updates come from the flake.
- **REQ-MDV-082** `lana service install` writes and starts a systemd user unit on Linux and a launchd agent on macOS
  for the running binary. `lana service uninstall` stops and removes it. `lana service status` prints its state.

## Connection (r2)

- **REQ-MDV-090** Each linked laptop has a Connection setting in Settings › Devices (MD·14): **Auto** (default),
  **Home network only**, **Tailscale only**. A change applies at once, without a relink.
- **REQ-MDV-091** Auto uses the home network when the other laptop answers there (its last known LAN address, or a
  fresh discovery), and Tailscale otherwise. Lana re-checks the path on every status check (REQ-MDV-020) and after
  any failed request. Home network only never uses Tailscale; Tailscale only never uses the home network.
- **REQ-MDV-092** While at least one link may use the home network, or while the Link dialog is open, the daemon
  opens a peer listener on its LAN addresses (default port 18301). It serves only the peer routes and proxied
  targets of the API contract, over TLS with a certificate made by Lana. Browser routes are never served there.
  When no link may use the home network, the listener is closed.
- **REQ-MDV-093** While the peer listener is open, Lana announces itself on the home network (mDNS) with its id,
  name and version, and finds other Lanas the same way.
- **REQ-MDV-094** Linking over the home network uses the same code flow (REQ-MDV-013) and works without Tailscale.
  At link time each laptop stores the other's certificate fingerprint and from then on accepts only that
  certificate on the home network. A link made on one path can use the other path later without relinking.
- **REQ-MDV-095** Status answers carry the laptop's current LAN addresses, so Auto can find it again after its
  address changes.
- **REQ-MDV-096** The owner never sees the path or latency (D14). A path switch is silent: open terminals, chats and
  streams reconnect by themselves, and the laptop stays Online as long as one allowed path answers.
- **REQ-MDV-097** When a linked laptop goes from Online to Offline, one toast says "<laptop> is offline" with one line
  of what is hidden (MD·15). No toast for coming online or for a path switch. The toast shows on every open Lana
  page, once per change. It stays until the owner closes it with ×, and has a Reconnect button; when the laptop is
  online again it says "<laptop> is back online".

## Non-goals

- Copying chats, agents, workflows, skills or MCP settings between laptops.
- Editing a remote agent, remote workflows, remote calendar, remote Router (beyond copying a key) or remote MCP
  settings.
- System notifications for remote Needs you (the Home and chat rows are enough for r1).
- A cache or queue for offline laptops (D9).
- SSH transport (D2).
- Showing the path or latency anywhere (D14).

## Acceptance

- **AC-MDV-01** A single-laptop install (no links) shows no visible or API difference from 0.6.0-beta.38
  (REQ-MDV-001). Checked by snapshot tests of the sidebar, Chats, Workbench, launcher, Knowledge and Router views,
  and by the agent tool list.
- **AC-MDV-02** The Mac and the NixOS laptop link with the code flow. A wrong code 5 times cancels. Unlink on one
  side stops all calls from the other.
- **AC-MDV-03** From the Mac, the owner starts Claude Code on the NixOS laptop through ⌘T, types in it, and sees
  Files and Changes of the NixOS folder.
- **AC-MDV-04** From the Mac, the owner chats with an agent stored on the NixOS laptop. The turn runs there.
- **AC-MDV-05** An agent on the Mac runs `nix build` on the NixOS laptop with no approval. A command that the NixOS
  hardline floor blocks is refused there and reported to the agent.
- **AC-MDV-06** Knowledge on the Mac lists the NixOS pages with a label while it is online, and only local pages
  when it is off.
- **AC-MDV-07** Turning the NixOS laptop off hides its agents, spaces and pages on the Mac within 45 seconds. An
  open remote pane and chat show the offline state. Turning it on brings them back without a reload.
- **AC-MDV-08** A NixOS laptop with an older Lana stays linked, its remote tools are hidden, and Devices shows the
  update hint.
- **AC-MDV-09** On NixOS, `services.lana.enable = true` and `nixos-rebuild switch` start Lana as a user service.
- **AC-MDV-10** With Connection = Auto, at home with Tailscale stopped on both laptops, the link stays Online and a
  remote terminal keeps working. Taking the NixOS laptop away (Tailscale on) keeps it Online with no toast; the open
  terminal reconnects within 10 seconds.
- **AC-MDV-11** With Connection = Home network only, away from home the laptop is Offline and one toast says so.
  With Tailscale only, at home the link works with the LAN peer listener closed.

## Open questions

None blocking. Raised in the design notes, decided by the owner: no approval for remote tools (D7), live remote
chat history (D8). Asked in MD·0 for later: tuning the UI for more than two laptops.
