# Spec 95 · Tasks and streams

- **Status**: Approved r2 (2026-12-22: implemented on development in d65c910a, which the owner pushed and released). r2 adds the home network path to T-01, T-02, T-04, T-05 and T-12.
- Feature branch: `feature/multi-device`, from `development`. Each stream runs in its own worktree
  `../lana-harness-worktree/md-<stream>` on branch `md/<stream>`, branched from `feature/multi-device`, and merges
  back into it. All code is written through the `dsh-coder` subagent (CLAUDE.md). Copy `.claude/implementer.local`
  into each new worktree.
- Read `requirements.md`, `api-contract.md` and `design.md` first. FigCraft page "Multi-device", frames MD·0–13.

## Rules for every stream

- Touch only the files your stream owns. Another stream owns the rest.
- Names, routes, JSON and TS signatures come from `api-contract.md`. If something is missing, add the smallest
  local helper inside your own files and say so in the report.
- A STUB for you: create it with the exported names only, first line
  `// STUB(<stream>): replaced at merge by <owner stream>.` and the smallest body that compiles.
- Go: `nix develop -c go build ./...` and `nix develop -c go test` for the packages you touched (add `./cmd/lana`
  when you touch it). Check the exit status, never through `| tail`.
- Web: from `web/ui`, `npm run typecheck`, `npx vitest run <your tests>`, `npm run lint`. Gr8r components only,
  Lucide via `Ic`, tooltips only with `data-tip` (CLAUDE.md), light and dark through the existing tokens.
- Baseline rule (REQ-MDV-001): every changed view and every changed tool list gets a test with no online laptop that
  asserts today's output.
- Do not commit. Do not edit `docs/`.

## Wave A (no dependencies)

| ID | Stream | Owns | Task | Covers |
|---|---|---|---|---|
| T-01 | md-core | `internal/devices/**`, `internal/tailscale/tailscale.go` (+ `Peers`), their tests | Design "internal/devices" and `tailscale.Peers`. Store, pairing, client, monitor, features, `lan.go` (cert, listener lifecycle, mDNS), `path.go` (path choice, pinning, fallback) | REQ-MDV-013…015, 020, 021, 091…095; API §2, §4a |
| T-02 | md-cli-nix | `cmd/lana/service.go`, `cmd/lana/main.go` (one `case "service"` + help line), `flake.nix`, `nix/module.nix`, tests | API §7, §8 (incl. `openFirewall`). `nix build .#lana` must succeed; `nix flake check` passes | REQ-MDV-081, 082 |
| T-03 | md-linux | Linux fixes only where found (report each file), `Makefile` if needed | Run `go test ./...` in a Linux container on Kiri (`kiri run` with the flake's Go); run the daemon there with a scratch home and open Workbench through a port forward; list and fix Linux failures in the Workbench core, shell start, agent CLI lookup, notifications (`notify-send`) | REQ-MDV-080 |
| T-04 | md-ui-settings | `web/ui/src/api/devices.ts`, `views/settings-devices.tsx`, `views/settings-pages.tsx` (nav item + dispatch), `app/pairing-dialog.tsx`, `app/App.tsx` (mount + stream start), `styles/pages/devices.css`, `preview/devices-fixtures.ts`, tests | Contract §9 API module; MD·1, MD·2 (both sections), MD·3 (both sides), MD·9 banner, MD·14 Connection select, MD·15 toast (`app/device-toasts.tsx`) | REQ-MDV-011…016, 021, 090, 096, 097 |

## Wave B (after T-01 merges)

| ID | Stream | Owns | Task | Covers |
|---|---|---|---|---|
| T-05 | md-web | `web/devices.go`, `web/peer.go`, `web/peerproxy.go`, `web/remote.go`, `web/auth.go`, `web/workbench.go` (control check line), `web/server.go` (routes + `SetDevices`), `web/peerlan.go`, `core/config.go` (`DevicesConfig`), `cmd/lana` daemon wiring file, tests incl. the two-daemon test | API §1, §3 (incl. 011), §4 (except 046/048 handlers' tool and knowledge bodies: call the `PeerToolRunner` and `PeerKnowledge` interfaces), §4a listener handler, §5 | REQ-MDV-010…022, 034, 092 |
| T-06 | md-tools | `tools/laptop.go`, `tools/knowledge.go` (laptop field), `tools/permission/evaluator.go` (RiskRemote), `core/tool.go` (`RiskRemote`), `tools/peer_runner.go` (implements `PeerToolRunner`, `PeerKnowledge`), tool event payload (`laptop`), tests | API §6, 046, 048; design "Remote tools"; audit lines | REQ-MDV-050…055, 062 |

## Wave C (after T-04 and T-05 merge; may start on the contract with fixtures)

| ID | Stream | Owns | Task | Covers |
|---|---|---|---|---|
| T-07 | md-ui-workbench | `views/workbench.tsx`, `workbench-model.ts`, `workbench-spaces.tsx`, `workbench-launcher.tsx`, `workbench-tile.tsx`, `workbench-term-cache.ts`, `api/workbench.ts`, `api/workbench-git.ts`, `api/workbench-chat.ts`, `api/workbench-figcraft.ts`, workbench CSS, tests | MD·4, MD·5, MD·8 pane, MD·11/12 unchanged | REQ-MDV-030…034 |
| T-08 | md-ui-chats | `views/chats.tsx` and the room views it uses, `api/rooms.ts`, `api/sessions.ts`, `api/approvals.ts`, `api/questions.ts`, `views/home.tsx`, chat tool row component, tests | MD·6, MD·7, MD·8 chat, Home needs-you merge, read-only remote profile | REQ-MDV-040…043, 052 (chip) |
| T-09 | md-ui-knowledge-router | `views/knowledge*.tsx`, `api/knowledge.ts`, router provider views, `api/router.ts`, tests | MD·13, MD·9 Copy to | REQ-MDV-061, 063, 070…072 |

## Wave D (after C)

| ID | Task | Evidence |
|---|---|---|
| T-10 | Merge all streams into `feature/multi-device`; full `go test ./...`, web typecheck, vitest, lint; `golangci-lint` | command outputs |
| T-11 | Baseline check: a scratch daemon with no `devices.json`; compare Sidebar, Chats, Workbench, ⌘T, Knowledge, Router, Settings and `GET /v1/tools` with 0.6.0-beta.38 | screenshots + JSON diff |
| T-12 | Live test on the owner's MacBook Pro and NixOS laptop: AC-MDV-02…11 (home network with Tailscale off, away on Tailscale, each Connection value), scratch homes, Command Code provider only, `env -u DEEPSEEK_API_KEY` | notes per AC |
| T-13 | Owner review, then merge into `development` | owner OK |

## Evidence

Filled in per task when it is done.
