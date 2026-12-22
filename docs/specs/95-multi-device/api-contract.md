# Spec 95 · API contract

- **Status**: Approved r2 (2026-12-22: implemented on development in d65c910a, which the owner pushed and released). r1 approved ("approve semua"); r2 adds the home network path: config `lan_port`,
  link fields, API-MDV-011, discover/link changes, §4a LAN peer listener.
- Every stream codes against this file. Do not change a name here without the orchestrator.
- Prefix `/v1/`. Error envelope `{"error":{"code","message","details"}}` as everywhere.
- "Owner route" = today's browser auth (session cookie + CSRF + `checkHost`/`checkOrigin`), local or spec 57 remote.
- "Peer route" = daemon-to-daemon, through Tailscale Serve, authenticated by `Authorization: Lana-Peer <secret>`
  (API-MDV-040). A peer route never accepts a browser cookie, and an owner route never accepts a peer secret,
  except the proxied routes of API-MDV-050.

## 1. Config

```toml
[devices]
# Agents on this laptop get the remote tools of linked laptops (REQ-MDV-050).
use_linked = true
# Linked laptops' agents may use this laptop's tools (REQ-MDV-055).
allow_inbound = true
# Port of the home-network peer listener (REQ-MDV-092). 1024-65535.
lan_port = 18301
```

- Go: `core.DevicesConfig{UseLinked bool \`toml:"use_linked"\`; AllowInbound bool \`toml:"allow_inbound"\`}` on
  `core.Config.Devices`, plus `LanPort int \`toml:"lan_port"\``. Defaults `true`, `true`, `18301`. A missing table means defaults.
- Saved by `PUT /v1/devices/settings` with the same versioned rewrite as `PUT /v1/web/remote`.

## 2. Link store

File `<home>/devices.json`, mode 0600, written atomically (temp + rename). Missing file = no links.

```json
{
  "version": 1,
  "self_id": "d_7f3a9c2e",
  "peers": [
    {
      "id": "d_91be04aa",
      "name": "NixOS laptop",
      "host": "nixos-laptop.tail3f2a1.ts.net",
      "login": "nadia@github",
      "linked_at": "2026-12-21T18:00:00Z",
      "secret_in": "<base64url 32 bytes: the peer sends this to us>",
      "secret_out": "<base64url 32 bytes: we send this to the peer>",
      "connection": "auto",
      "lan_addrs": ["192.168.1.12"],
      "lan_port": 18301,
      "cert_sha256": "<hex SHA-256 of the peer's LAN certificate>"
    }
  ]
}
```

- `connection`: `auto` | `lan` | `tailscale` (REQ-MDV-090). `host` is empty for a laptop linked only on the home
  network until a status answer reports its ts.net name.
- The LAN certificate is `<home>/devices-cert.pem` + `devices-key.pem` (0600): ECDSA P-256, self-signed, 10 years,
  made at first need.

- `self_id` is made once (`d_` + 8 hex). `name` defaults to the macOS computer name or the Linux host name; the
  owner can rename it in Settings › Devices (r1: rename not in the UI; field kept).
- Secrets are compared in constant time. They are never returned by any route, never logged, never in the audit
  log.

## 3. Owner routes (browser → own daemon)

### API-MDV-001 `GET /v1/devices`

```json
{
  "self": {"id": "d_7f3a9c2e", "name": "MacBook Pro", "host": "ridhos-macbook-pro.tail3f2a1.ts.net", "version": "0.6.0-beta.39"},
  "settings": {"use_linked": true, "allow_inbound": true},
  "tailscale": {"running": true, "login": "nadia@github", "serving": true},
  "peers": [
    {
      "id": "d_91be04aa", "name": "NixOS laptop", "host": "nixos-laptop.tail3f2a1.ts.net",
      "linked_at": "2026-12-21T18:00:00Z",
      "status": "online", "last_seen": "2026-12-21T18:20:03Z", "latency_ms": 38,
      "version": "0.6.0-beta.39", "protocol": 1,
      "features": ["workbench", "chats", "tools", "knowledge", "router_copy"],
      "missing": [],
      "counts": {"agents": 4, "spaces": 2}
    }
  ]
}
```

`status` is `online` | `offline`. Each peer also has `"connection": "auto"`. `latency_ms` and the path in use are
for diagnostics only; the UI never shows them (REQ-MDV-096). `counts` is present only while online. `missing` lists features this laptop
supports and the peer does not (REQ-MDV-021); the UI shows "Older Lana" when it is not empty.

### API-MDV-002 `PUT /v1/devices/settings`

Body `{"use_linked": bool, "allow_inbound": bool}` (both optional). → 200 the new settings. Remote browsers get
403 `remote_forbidden` (spec 57 REQ-RA-040 list grows by this route). Peers cannot call it.

### API-MDV-003 `GET /v1/devices/discover`

Opens the LAN peer listener while discovery runs (REQ-MDV-092), browses mDNS for 2 s, and lists tailnet devices of
the same login, each probed with API-MDV-041 (2 s timeout each, in parallel). A Lana found both ways (same `id`) is
one entry with `"via": ["lan", "tailscale"]`.

```json
{"devices": [
  {"id": "d_91be04aa", "host": "nixos-laptop.tail3f2a1.ts.net", "lan_addr": "192.168.1.12:18301", "via": ["lan", "tailscale"],
   "name": "nixos-laptop", "os": "linux", "kind": "lana", "version": "0.6.0-beta.39", "linked": false},
  {"host": "home-server.tail3f2a1.ts.net", "name": "home-server", "os": "linux", "kind": "no_lana"},
  {"host": "pixel-9.tail3f2a1.ts.net", "name": "pixel-9", "os": "android", "kind": "phone"}
]}
```

`kind`: `lana` | `no_lana` | `phone` (os android/ios) | `offline` (Tailscale says the device is offline). Linked
devices carry `"linked": true`. Errors: 409 `tailscale_not_running`.

### API-MDV-004 `POST /v1/devices/link`

Body `{"host": "nixos-laptop.tail3f2a1.ts.net"}` or `{"lan_addr": "192.168.1.12:18301"}` (one of them; prefer
`lan_addr` when discover gave both). Over Tailscale it turns on Serve first when it is off (REQ-MDV-016). Then it
calls API-MDV-042 on that address. The new link starts with `connection = "auto"`. → 202 `{"request_id": "pr_…", "peer_name": "NixOS laptop", "expires_at": "…"}`.
Errors: 409 `already_linked`, 409 `pair_pending` (one outgoing request at a time), 403 `login_mismatch`,
502 `not_lana`, 502 `peer_unreachable`, 409 `tailscale_not_running`.

### API-MDV-005 `POST /v1/devices/link/{request_id}/code`

Body `{"code": "482913"}`. Calls API-MDV-043. → 200 `{"peer": <peer as in API-MDV-001>}`.
Errors: 401 `invalid_code` with `details.tries_left`, 410 `pair_expired`, 410 `pair_cancelled` (declined, 5 wrong
tries, or expired on the other side), 404 `not_found`.

### API-MDV-006 `DELETE /v1/devices/link/{request_id}`

Cancels an outgoing request (and tells the other laptop). → 204.

### API-MDV-007 `GET /v1/devices/pairing` and `POST /v1/devices/pairing/{id}/decline`

Incoming requests shown on this laptop (MD·3 right): `{"requests": [{"id": "pr_…", "from_name": "MacBook Pro",
"from_host": "…", "from_login": "nadia@github", "code": "482913", "expires_at": "…"}]}`. Decline → 204.

### API-MDV-008 `DELETE /v1/devices/{id}`

Unlinks (REQ-MDV-015): removes the peer here, then calls API-MDV-045 on it best effort. → 204. Remote browsers get
403 `remote_forbidden`.

### API-MDV-011 `PUT /v1/devices/{id}`

Body `{"connection": "auto" | "lan" | "tailscale"}`. → 200 the peer (API-MDV-001 shape). Applies at once
(REQ-MDV-090) and opens or closes the LAN listener as needed. Remote browsers get 403 `remote_forbidden`.

### API-MDV-009 `GET /v1/devices/stream`

SSE, same framing as `/v1/rooms/stream`. Events:

| event | data |
|---|---|
| `device/status` | `{"id", "status", "last_seen", "version", "features", "missing", "counts", "connection"}`. Sent only when one of these changes; a path switch alone sends nothing |
| `device/pairing` | `{"request": <API-MDV-007 row>}` (a new incoming request) |
| `device/pairing_closed` | `{"id", "reason": "linked" \| "declined" \| "expired" \| "cancelled" \| "too_many_tries"}` |
| `device/linked` | `{"peer": <API-MDV-001 peer>}` |
| `device/unlinked` | `{"id"}` |

### API-MDV-010 `POST /v1/devices/{id}/copy-provider`

Body `{"provider": "openrouter-personal"}`. Reads the provider config and its key secret here and sends both with
API-MDV-047. → 201 `{"name": "openrouter-personal"}` (the name used there). Errors: 409 `laptop_offline`,
422 `not_copyable` (sign-in kinds: `claude-code`, `codex`, `antigravity`), 404 `not_found`.

## 4. Peer routes (daemon → daemon)

### API-MDV-040 Peer authentication

Over Tailscale, a peer request must (all of):

1. arrive through Tailscale Serve (spec 57 `classify` says remote) with host = this laptop's own ts.net name
   (from `tailscale status`, not `[web.remote] host`);
2. carry `Tailscale-User-Login` equal to this laptop's own Tailscale login;
3. carry `Authorization: Lana-Peer <secret>` equal to some peer's `secret_in`.

Then the request runs with a peer context `{peer_id, peer_name}` and passes the spec 57 gate even when
`[web.remote] enabled = false`. Failing 1 or 2 → 403 `remote_disabled` (as today). Failing 3 → 401
`peer_unknown`. API-MDV-041/042/043 need only 1 and 2.

On the LAN peer listener (§4a), checks 1 and 2 are replaced by TLS: the caller pins the listener's certificate
(`cert_sha256`, except during pairing), and the listener requires check 3. API-MDV-041/042/043 need no secret there;
pairing is guarded by the code (REQ-MDV-094) and the rate limit of API-MDV-042.

### API-MDV-041 `GET /v1/peer/hello`

→ 200 `{"lana": true, "id": "d_…", "name": "NixOS laptop", "version": "0.6.0-beta.39", "protocol": 1,
"cert_sha256": "<hex>", "ts_host": "<ts.net name or empty>"}`.

### API-MDV-042 `POST /v1/peer/pair/start`

Body `{"from": {"id", "name", "host", "version"}}`. Makes a request with a random 6-digit code, shows it
(API-MDV-009 `device/pairing` + a system notification) and answers 202 `{"request_id", "expires_at"}`.
Errors: 409 `already_linked`, 409 `pair_pending` (one incoming request per laptop), 429 `too_many_requests`
(more than 5 starts in 10 minutes).

### API-MDV-043 `POST /v1/peer/pair/finish`

Body `{"request_id", "code", "secret": "<the caller's secret_in, i.e. what we will send it>", "cert_sha256",
"ts_host", "lan_addrs"}` (the caller's own LAN certificate and addresses). A right code stores
the caller as a peer with `secret_out = body.secret` and a new `secret_in`, closes the request (`linked`) and
answers 200 `{"secret": "<our new secret_in>", "peer": {"id", "name", "host", "version", "cert_sha256",
"lan_addrs"}}`. A wrong code → 401
`invalid_code` (`details.tries_left`); the 5th wrong code closes the request (`too_many_tries`) → 410
`pair_cancelled`. Expired → 410 `pair_expired`.

### API-MDV-044 `GET /v1/peer/status`

→ 200 `{"id", "name", "version", "protocol": 1, "features": [...], "counts": {"agents", "spaces"},
"allow_inbound": bool, "ts_host": "<ts.net name or empty>", "lan_addrs": ["192.168.1.12"], "lan_port": 18301}`. Called every 15 s by each linked laptop (REQ-MDV-020).

### API-MDV-045 `POST /v1/peer/unlink`

Removes the caller from this laptop's peers. → 204. Emits `device/unlinked`.

### API-MDV-046 Remote tools

`GET /v1/peer/tools` → `{"tools": [{"name": "mcp__dbx__dbx_query", "description", "input_schema"}]}`: this
laptop's MCP tools. 403 `inbound_off` when `allow_inbound` is false.

`POST /v1/peer/tools/call`

```json
{"tool": "bash", "input": {"command": "nix build .#lana", "cwd": "~/code/lana-harness"},
 "caller": {"laptop": "MacBook Pro", "agent": "lana", "session_id": "s_…", "call_id": "tc_…"}}
```

`tool` is one of `bash`, `read_file`, `write_file`, `edit_file`, `glob`, `grep`, or an MCP tool name from
`GET /v1/peer/tools`. `input` is that local tool's input. → 200
`{"output": "...", "is_error": false, "truncated": false, "duration_ms": 112000}` or, when the hardline floor
matches, 200 `{"output": "Refused on NixOS laptop: <reason> (<rule>)", "is_error": true, "refused": {"rule", "tier",
"reason"}}`. Errors: 403 `inbound_off`, 404 `unknown_tool`, 422 `bad_input`.
Cancelling the HTTP request cancels the call.

### API-MDV-047 `POST /v1/peer/providers`

Body `{"name", "config": <provider config as in PUT /v1/providers/{name}>, "key": "<secret value>"}`. Saves the key as
a new secret and the provider pointing at it; a taken name gets `-2`, `-3`. → 201 `{"name"}`. 403 `inbound_off` is
not used here (copying is an owner action on the sending laptop).

### API-MDV-048 Knowledge for agents

`POST /v1/peer/knowledge/search` body `{"query", "limit"?: 10}` → `{"results": [{"path", "title", "scope", "snippet",
"score"}]}`, the same hits `knowledge_search` returns locally. `GET /v1/peer/knowledge/read?path=` → `{"path",
"title", "scope", "body"}`. 403 `inbound_off` when `allow_inbound` is false.

## 4a. LAN peer listener (REQ-MDV-092…095)

- Listens on `0.0.0.0:<lan_port>` and `[::]:<lan_port>` with TLS 1.3 and the LAN certificate, only while a link has
  `connection` `auto` or `lan`, or while discover or a pairing request runs (closed 2 minutes after it ends).
- Serves `/v1/peer/*` and the proxied target routes of API-MDV-050 for peer requests. Every other path → 404. No
  cookie, no browser.
- mDNS service `_lana._tcp.local.` on `lan_port`, TXT `id=<self_id>`, `name=<name>`, `v=<version>`, `p=1`, announced
  only while the listener is open.
- Path choice per request (REQ-MDV-091): `lan` → the last good LAN address, then other `lan_addrs`, then an mDNS
  lookup by `id`; `tailscale` → `https://<host>`; `auto` → LAN first with a 1 s connect timeout, then Tailscale.
  The path that last worked is tried first until it fails.

## 5. Proxy (browser → own daemon → peer)

### API-MDV-050 `ANY /v1/devices/{id}/api/{path...}`

Owner route. Forwards to the peer's `/v1/{path...}` on the path chosen by §4a with the query string, body, `Accept`, `Content-Type`,
`Last-Event-ID` and `Range` headers, and `Authorization: Lana-Peer <secret_out>`. Streams the answer back without
buffering: SSE (`text/event-stream`) is flushed per chunk, and a WebSocket upgrade on
`workbench/sessions/{sid}/attach` is bridged frame by frame.

Allowed paths (anything else → 403 `peer_route_forbidden`):

| Prefix | Methods |
|---|---|
| `workbench/` (everything except `workbench/agent-hook`, `workbench/core` POST) | all |
| `router/claude-agent`, `router/antigravity`, `router/codex` (the account lists; they hold no tokens) | GET |
| `rooms`, `rooms/stream`, `rooms/{name}/segments`, `rooms/{name}/messages`, `rooms/{name}/read`, `rooms/{name}/attachments` | as today |
| `sessions/{id}`, `sessions/{id}/events…`, `sessions/{id}/stream`, `sessions/{id}/attachments/…`, `sessions/{id}/cancel` | as today |
| `agents` (GET), `agents/{name}/overview` (GET), `agents/{name}/avatar.svg` (GET) | GET |
| `approvals/{id}`, `approvals/{id}/code`, `questions/{request_id}` | POST |
| `knowledge/pages`, `knowledge/page`, `knowledge/graph` | GET |

On the peer, these routes accept the peer context in place of a browser session (API-MDV-040), skip CSRF and
Origin checks for peer requests, and treat Workbench control as `full` (REQ-MDV-034). Every other route answers
401 to a peer.

Errors from the proxy itself: 404 `peer_unknown`, 409 `laptop_offline` (`details.last_seen`), 501
`feature_missing` (`details.feature`), 502 `peer_unreachable`.

## 6. Agent tools (shown only while REQ-MDV-050 holds)

| Tool | Input | Notes |
|---|---|---|
| `laptop_bash` | `{"laptop": "<name>", "command": string, "cwd"?: string, "timeout_s"?: int}` | `bash` there |
| `laptop_files` | `{"laptop", "op": "read" \| "write" \| "edit" \| "glob" \| "grep", ...that op's input}` | file tools there |
| `laptop_mcp` | `{"laptop", "tool": "mcp__…", "input": object}` | MCP tools there; description lists them |

- `laptop` is an enum of the online linked laptops that allow inbound. The tool descriptions are rebuilt when that
  set changes. With an empty set the three tools are not registered.
- Risk class `remote` (new `core.RiskRemote`). The caller's permission engine applies only its deny rules to them, never asks, and never
  matches its own hardline (REQ-MDV-051). The target laptop applies its hardline and rejects every match.
- `knowledge_search` results gain `"laptop": "<name>"` on remote hits while a laptop is online.
  `knowledge_read` gains an optional `laptop` input then. Writes are unchanged.
- Chat events: the existing `tool/call` and `tool/result` payloads gain `"laptop": "<name>"` for these calls, which
  the chat renders as the laptop chip (MD·7).

## 7. CLI

```text
lana service install     # systemd user unit (Linux) or launchd agent (macOS) for this binary; starts it
lana service uninstall   # stops and removes it
lana service status      # prints: installed|not installed, running|stopped, unit path
```

Exit codes: 0 ok, 1 failure (message on stderr), 2 usage. Linux unit: `~/.config/systemd/user/lana.service`
(`ExecStart=<abs path> daemon`, `Restart=on-failure`, `WantedBy=default.target`). macOS: today's
`~/Library/LaunchAgents/dev.lana.daemon.plist` shape.

## 8. Nix

`flake.nix` outputs gain `packages.<system>.lana` (= `default`, `buildGoModule` of `./cmd/lana` with the committed
`web/dist`) and `nixosModules.lana`:

```nix
services.lana = {
  enable = true;                 # mkEnableOption
  user = "nadia";                # required: the systemd user service runs for this user
  package = lana.packages.${system}.lana;  # default
  openFirewall = true;           # default: opens lan_port/tcp and 5353/udp (mDNS) for the home network path
};
```

The module installs the package, adds a `systemd.user.services.lana` with `ExecStart = "${package}/bin/lana daemon"`,
`Restart = "on-failure"`, `wantedBy = [ "default.target" ]`. Self-update stays off without extra settings:
`selfupdate.CheckEligibility` already refuses a binary under `/nix/store`.

## 9. Web UI (TypeScript)

`web/ui/src/api/devices.ts`:

```ts
export interface Device { id: string; name: string; host: string; linked_at: string; status: "online" | "offline";
  last_seen?: string; latency_ms?: number; version?: string; protocol?: number; features?: string[];
  missing?: string[]; counts?: { agents: number; spaces: number }; connection: "auto" | "lan" | "tailscale" }
export interface DevicesState { self: { id: string; name: string; host: string; version: string };
  settings: { use_linked: boolean; allow_inbound: boolean };
  tailscale: { running: boolean; login: string; serving: boolean }; peers: Device[] }
export function getDevices(): Promise<DevicesState>;
export function putDeviceSettings(s: Partial<DevicesState["settings"]>): Promise<DevicesState["settings"]>;
export function discoverDevices(): Promise<{ devices: DiscoveredDevice[] }>;
export function startLink(host: string): Promise<{ request_id: string; peer_name: string; expires_at: string }>;
export function sendLinkCode(requestId: string, code: string): Promise<{ peer: Device }>;
export function cancelLink(requestId: string): Promise<void>;
export function getPairing(): Promise<{ requests: PairRequest[] }>;
export function declinePairing(id: string): Promise<void>;
export function unlinkDevice(id: string): Promise<void>;
export function copyProvider(deviceId: string, provider: string): Promise<{ name: string }>;
export function setConnection(deviceId: string, connection: "auto" | "lan" | "tailscale"): Promise<Device>;
export function openDevicesStream(h: DevicesStreamHandlers): { close(): void };
/** "/v1/x" for this laptop, "/v1/devices/{id}/api/x" for a linked one. */
export function devicePath(device: string | undefined, path: string): string;
/** Online peers, kept live from the stream; [] when none (REQ-MDV-001). */
export function useOnlineDevices(): Device[];
```

Workbench, rooms, sessions, approvals, questions and knowledge API functions take an optional
`device?: string` and build their URLs with `devicePath`. `attachURL(id, mode, device?)` likewise.
