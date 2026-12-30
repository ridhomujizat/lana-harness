# lana-harness

## Code implementation

Delegate all code writing to the `dsh-coder` subagent. It runs the implementer through `.claude/bin/dsh-implement`: Command Code (`cmd`) when `.claude/implementer.local` contains `cmd` (the current setting), else DeepSeek Harness (`dsh --profile headless`).

- The main session plans, splits the work into scoped tasks, reviews the diff, and verifies the result.
- Do not edit code (Go or the web UI in `web/ui`) directly in the main session, except for trivial one-line fixes after an implementer run.
- Give `dsh-coder` one scoped task per call, with the target files and the acceptance criteria.
- If you are the implementer (dsh or Command Code) running a task from `dsh-implement`, this section does not apply to you. Write the code yourself.

## Web UI: design system

- `docs/design-system.md` is the authority for spacing, borders, radius, page layout, type and icons. Read it before you change `web/ui`.
- Use the tokens and the shared components in `web/ui/src/ui/gr8r`. `web/ui/src/styles/design-scale.test.ts` fails on a value off the scale; fix the value, do not widen the test.
- Ask the owner before you change the type scale, the font weights, or the icon set.

## Web UI: tooltips and popovers

Tooltips that spill out of their box are a recurring bug: they add scrollbars to scrolling lists and dialogs, and they get cut off at the window edge.

- Give an element a tooltip with the `data-tip` attribute only (optional `data-tip-pos="top" | "right"`); the exception is `data-tip-compact`, shown only when the element's own text is hidden or clipped. One global tooltip layer renders it in a fixed-position portal on `document.body`, flips it, and keeps it inside the viewport.
- Never write CSS tooltips (`::before`/`::after` with `content: attr(...)`), and never position a tooltip, menu, or popover with `position: absolute` inside a container that scrolls or has `overflow` set. Use the tooltip layer, or a portal like the Gr8r overlays (`web/ui/src/ui/gr8r/overlays.tsx`).
- Check a new tooltip at the window edges and inside scrolling lists, at narrow widths too.

## Environment

- Use `nix develop -c <cmd>` for Go tooling (`go build`, `go test`, `golangci-lint`).
- `dsh` needs `DEEPSEEK_API_KEY`, set in `~/.zshrc`.

## Design (FigCraft)

- Draw new screens in light mode.
- Add one dark-mode sample per design: a single panel (one frame), not a full dark copy of every screen.
