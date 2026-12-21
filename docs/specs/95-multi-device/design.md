# Spec 95 · Design

- **Status**: Approved r2 (2026-12-22: implemented on development in d65c910a, which the owner pushed and released). r1 approved ("approve semua"); r2 adds the home network path (D13, D14).
- Reads with: `requirements.md` (REQ-MDV-*), `api-contract.md` (API-MDV-*), FigCraft page "Multi-device" (MD·0–13).

## Shape

```mermaid
flowchart LR
  subgraph Mac["MacBook Pro"]
    B1[Browser] -->|owner routes| D1[lana daemon]
    D1 --> S1[(devices.json)]
  end
  subgraph Nix["NixOS laptop"]
    D2[lana daemon] --> S2[(devices.json)]
    B2[Browser] -->|owner routes| D2
  end
  D1 -- "Tailscale: HTTPS via Serve\nAuthorization: Lana-Peer" --> D2
  D1 -. "Home network: TLS :18301\npinned cert + Lana-Peer" .-> D2
  D2 -- "same, other direction" --> D1
```

- A browser only ever talks to its own daemon. Remote things go through the proxy route
  `/v1/devices/{id}/api/...` (API-MDV-050). This keeps one cookie, one CSRF token and one origin per browser, and
  spec 57 phones get the other laptop for free.
- Daemons talk on one of two paths, chosen per link (D13): over Tailscale, HTTPS to the other's ts.net name, where
  Tailscale Serve terminates TLS and forwards to loopback; on the home network, TLS to the other's LAN peer listener
  (port 18301), which serves peer routes only. Browser routes stay on loopback (REQ-MDV-010).
- Each laptop is complete. There is no shared store: every call is live, nothing is cached (D8, D9).

## Components

### `internal/tailscale` (extended)

- `Peers(ctx) ([]TailnetDevice, error)` from `tailscale status --json`: `HostName`, `DNSName` (trailing dot
  dropped), `OS`, `Online`, owner login (via `User[UserID].LoginName`), tagged or not. Self is excluded. Same 5 s
  timeout and runner as today, so tests use the fake runner.

### `internal/devices` (new)

| File | Job |
|---|---|
| `store.go` | `devices.json` load/save (0600, atomic), `Self`, `Peers`, `Add`, `Remove`, `FindBySecret` (constant-time) |
| `pairing.go` | Incoming requests: random 6-digit code (crypto/rand), 5 min expiry, 5 tries, one at a time, 5 starts / 10 min. Outgoing requests: one at a time. Emits events |
| `client.go` | `Client{Store, HTTP}`: `Hello(host)`, `PairStart`, `PairFinish`, `Status(peer)`, `Unlink(peer)`, `Tools(peer)`, `CallTool(peer, req)`, `KnowledgeSearch`, `KnowledgeRead`, `CopyProvider`, and `Transport(peer)` for the proxy. Adds `Authorization: Lana-Peer <secret_out>`. 10 s timeout for control calls; tool calls use the tool's own timeout + 10 s |
| `monitor.go` | One goroutine: every 15 s `Status` each peer in parallel. Online after 1 good answer, Offline after 3 failures or a connect error reported by `client.go` (`MarkFailed`). Keeps `features`, `missing`, `counts`, `latency_ms`, `last_seen`. Publishes `device/status` only on change, plus a `Online() []Peer` snapshot for tools and routes |
| `lan.go` | LAN certificate (ECDSA P-256, self-signed, made once, 0600), the LAN peer listener lifecycle (open while a link allows LAN or while discover/pairing runs, closed 2 min after), mDNS announce and browse (`_lana._tcp`) |
| `path.go` | Per-peer path choice (contract §4a): `Dial(peer)` returns an `http.RoundTripper` for the path to try now; LAN transports pin `cert_sha256`; Auto tries LAN with a 1 s connect timeout, then Tailscale; remembers the path that last worked; `MarkFailed` moves to the next allowed path before the peer counts a failure |
| `features.go` | The feature list of this build (`workbench`, `chats`, `tools`, `knowledge`, `router_copy`) and `Missing(self, peer)` |

`devices` imports only `core`, `internal/tailscale`, the standard library and one pure-Go mDNS library (no cgo;
the md-core stream picks it, `github.com/grandcat/zeroconf` is the first candidate, and records the choice). The web server and the tools module
get it through small interfaces so tests can fake it.

### Web server (`web/`)

| File | Job |
|---|---|
| `devices.go` | Owner routes API-MDV-001…010 and the `/v1/devices/stream` SSE |
| `peer.go` | `peerAuth` middleware (API-MDV-040), peer routes API-MDV-041…048 |
| `peerproxy.go` | API-MDV-050: allowlist match, `httputil.ReverseProxy` with `FlushInterval: -1` for SSE, and a WebSocket bridge (`coder/websocket` accept on our side, dial with the peer transport on theirs, two pumps) for Workbench attach |
| `remote.go` | `remoteGate`: a classified remote request with a valid peer secret, the own ts.net host and the own login passes even when `[web.remote]` is off, carrying a `peerContext` instead of `remoteContext` |
| `auth.go` | `authenticate`, `checkOrigin`, CSRF: a request with `peerContext` on an allowlisted route is authenticated as the owner, without cookie, CSRF or Origin. Off the allowlist a peer gets 401 |
| `workbench.go` | Workbench control check: `peerContext` counts as `terminal = full` (REQ-MDV-034) |
| `peerlan.go` | Builds the handler the LAN peer listener serves: the peer routes and the proxied target routes behind `peerAuth` in LAN mode (TLS + secret, no Tailscale headers), 404 for everything else |

The own ts.net host and login come from `tailscale status` (cached 30 s), not from `[web.remote] host`, because
peers work with browser remote access off (REQ-MDV-016). Link turns on Serve through the existing
`tailscale.Serve`, the same call spec 57 Enable makes.

### Remote tools (`tools/`, `tools/permission/`)

- `tools/laptop.go`: `laptop_bash`, `laptop_files`, `laptop_mcp` (API contract §6). A `LaptopTools` controller
  subscribes to the monitor and to `[devices] use_linked`; on a change it rebuilds the `laptop` enum and the
  descriptions and calls `Registry.Register`/`Unregister`. With no eligible laptop the three tools are
  unregistered, so the tool list equals today's (REQ-MDV-001).
- `core.RiskRemote`. In `permission.Engine.Evaluate`, a `RiskRemote` call runs the deny rules (including the
  parent's), then returns allow without hardline matching, approval, grants or policy. The target laptop does the
  safety work.
- Target side (`web/peer.go` → `PeerToolRunner`, wired in `cmd/lana`): checks `allow_inbound`, finds the local tool
  (`bash`, file tools, or an MCP tool), runs `permission.MatchHardline(tool, input, workspace, home)` with the
  workspace = `$HOME`. Any match (block or escalate) is refused with the reason (REQ-MDV-051). Otherwise it runs
  the tool with the request context, the local tool's limits and a synthetic session id `peer:<peer_id>:<call_id>`.
- Audit: both sides call `webfiles.AppendAudit` with `{action: "remote_tool", laptop, agent, tool, args (masked by
  the existing secretlike masker), bytes, outcome}` (REQ-MDV-052).
- Knowledge: `knowledge_search` asks every online laptop in parallel (2 s budget each) through API-MDV-048 and
  appends their hits with `laptop`. `knowledge_read` with `laptop` reads through the peer. Their specs gain the
  `laptop` field only while a laptop is online.
- Chat events: the tool pipeline adds `laptop` to the `tool/call` / `tool/result` payloads of the three tools and of
  remote knowledge reads.

### Daemon wiring (`cmd/lana`)

- Build `devices.Store` at `<home>/devices.json`, `devices.Client`, `devices.Monitor` at start; stop the monitor on
  drain. Pass them to the web server (`SetDevices`) and to the tools module (`SetLaptops`).
- Pairing notification: macOS uses today's notifier; Linux uses `notify-send` when present, else only the in-app
  dialog.
- `cmd/lana/service.go`: `lana service install|uninstall|status` (API §7). On macOS it reuses the plist writer of
  the app installer if one exists; else writes the same plist shape.

### Nix

- `flake.nix`: `packages.lana` with `buildGoModule` (`subPackages = ["cmd/lana"]`, `vendorHash` pinned, `CGO_ENABLED
  = 0`, ldflags for the version like the Makefile), `packages.default = lana`, and `nixosModules.lana` from
  `nix/module.nix`.
- `nix/module.nix`: options and `systemd.user.services.lana` (API §8). The service runs only for `services.lana.user`
  via `ConditionUser`.

### Web UI (`web/ui`)

| Area | Change |
|---|---|
| Toast | `app/device-toasts.tsx`, mounted in `App`: one toast per Online → Offline change from the stream (REQ-MDV-097, MD·15). Nothing for online or path changes |
| `api/devices.ts` | Contract §9. `useOnlineDevices()` is a tiny store fed by `/v1/devices/stream`, started once in `App` |
| Settings | `settings-pages.tsx`: Devices in the Workspace group after Remote access. `settings-devices.tsx`: MD·1 list, toggles, the per-laptop Connection select (MD·14), MD·2 Link dialog with "On this network" and "On Tailscale", MD·3 code dialog, MD·9 Older Lana banner |
| Pairing on the other laptop | `app/pairing-dialog.tsx`, mounted in `App`, shows the MD·3 right dialog for `device/pairing` events on any page |
| Workbench | `workbench-model.ts`: a space and a session carry `device?: string`. `workbench.tsx` loads each online laptop's sessions, layout and events through `devicePath`, and lists its spaces under a laptop group after Other spaces (MD·4). Space switcher and pane header get the laptop chip. `workbench-launcher.tsx`: the "on" chip and menu (MD·5), shown only with an online laptop. `workbench-term-cache.ts`: `attachURL(..., device)`. Offline: pane state of MD·8 |
| Chats | Rooms list merges each online laptop's `GET rooms` with a laptop label (MD·6). A remote room's segments, messages, stream, approvals and questions go through `devicePath`. Offline: notice + disabled composer (MD·8). View profile read-only |
| Home | "Needs your decision" merges remote approvals and questions with the label (REQ-MDV-042) |
| Chat tool rows | A `laptop` field on a tool event renders the laptop chip (MD·7) |
| Knowledge | Pages and Graph merge each online laptop's pages with a label; reader shows "Saved on <laptop>"; "Ask <agent>" opens the remote room (MD·13) |
| Router | Provider row menu: "Copy to <laptop>…" per online laptop, dialog of MD·9 |

Rule for every UI change: when `useOnlineDevices()` is empty, the component renders exactly what it renders today
(REQ-MDV-001). Each changed view gets a test that asserts this.

## Failure handling

| Case | Behavior |
|---|---|
| Path switch (left home, Auto) | The request on the old path fails; `path.go` moves to Tailscale and the monitor does not count a failure if Tailscale answers. SSE and WS close with 4409 `path changed`; the UI reconnects at once like any dropped stream. No toast, no visible change (REQ-MDV-096) |
| Home network only, away | Every LAN dial fails; after 3 checks the peer is Offline and one toast shows |
| LAN address changed (DHCP) | Auto/LAN: try other `lan_addrs`, then mDNS lookup by `id`; status answers refresh `lan_addrs` |
| Peer offline mid-proxy | Proxy answers 409 `laptop_offline`, calls `Monitor.MarkFailed`; SSE ends; WS closes with 4410 `laptop offline`; UI shows the MD·8 states |
| Peer offline mid-tool call | `CallTool` returns `laptop_offline`; the tool result says so; no retry (REQ-MDV-054) |
| Peer older (missing feature) | Monitor fills `missing`; proxy answers 501 `feature_missing`; UI hides the part and Devices shows the banner |
| Secret rejected (unlinked on the other side) | 401 `peer_unknown`: the peer is marked Offline with `unlinked_remotely: true`, Devices shows "Unlinked on the other laptop" and Unlink |
| Tailscale stopped | Monitor marks every peer Offline; Devices shows Tailscale not running; baseline UI elsewhere |
| Clock skew | Expiry is checked only on the laptop that made the code |
| Two links at once | One outgoing and one incoming request per laptop; others answer 409 `pair_pending` |

## Security

- Three checks per peer request: Tailscale Serve path, same Tailscale login, per-direction 256-bit secret
  (API-MDV-040). A device of another login, a browser, or a leaked ts.net name gets nothing.
- Remote tools have no approval by owner decision (D7). The target's hardline floor refuses every match, and
  `allow_inbound` turns the whole surface off per laptop. Both audit logs record every call.
- The LAN peer listener is a new open port. It is closed when no link allows the home network; it serves only peer
  routes; a request needs TLS to the pinned certificate (the caller side) and a valid secret (the listener side);
  pairing needs the code shown on the other laptop, rate-limited (5 starts / 10 min, 5 tries per code). On a
  network the owner does not trust (a café), "Tailscale only" closes it. mDNS announces the laptop name while the
  listener is open; the name is the only thing it leaks.
- Pairing on the home network is trust-on-first-use for the certificate: the code proves the person typing it can see
  the other laptop's screen, and the fingerprints exchanged in API-MDV-043 are pinned from then on.
- Peers cannot reach settings routes (`refuseRemote` already covers spec 57's list; the proxy allowlist does not
  include settings, secrets, router, MCP or agent edits).
- Secrets never leave `devices.json`, are never logged, and are masked if they appear in tool output.

## Linux

- Firewalls: the NixOS module opens `lan_port`/tcp and 5353/udp when `services.lana.openFirewall` is true (default
  true, as the owner wants it to work at home without extra steps). macOS asks once to allow incoming connections
  for the signed app; the Link dialog says so when the LAN probe fails on macOS.
- `GOOS=linux` builds today (Makefile). Missing on Linux: a service manager entry (added here), notifications
  (`notify-send`), and verification of the Workbench core (pty, shell detection, `LANG`), agent CLIs paths
  (claude, codex, agy) and Files/Changes. Tasks wave A runs the Go test suite in a Linux container on Kiri and a
  manual run on the NixOS laptop.
- macOS-only UI (menu bar settings, app window chrome) is hidden when `GET /v1/daemon` reports `os = "linux"`.

## Verification

- Go unit tests: store (0600, atomic, broken file), pairing (expiry, 5 tries, rate limit, one at a time), monitor
  (thresholds, change-only events), client (headers, timeouts), peer auth (all three checks, wrong host, wrong
  login, no secret, unlinked), proxy (allowlist, SSE flush, WS bridge, offline mapping), tools (registration on
  online/offline, enum, RiskRemote skips approval, target hardline refusal, `inbound_off`, audit lines), router
  copy (numbered names, sign-in kinds refused).
- Path tests: Auto picks LAN when it answers, falls back to Tailscale without an Offline event, Home network only goes
  Offline after 3 failures, a wrong certificate is refused, `lan_addrs` refresh, listener open/close rules.
- Two-daemon test: two `httptest` servers wired as peers with a fake Tailscale classify (headers set by a test
  transport) cover link, status, proxy, tool call and unlink end to end.
- Web: vitest for every changed view with `useOnlineDevices() = []` (baseline) and with one online device;
  typecheck and lint.
- Live: the owner's MacBook Pro and NixOS laptop, scratch homes, Command Code provider (no DeepSeek), each
  AC-MDV-02…09.
