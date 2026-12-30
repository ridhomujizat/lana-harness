# Lana design system

The rules for every screen in `web/ui`. Tokens live in `web/ui/src/styles/gr8r/tokens.css`,
shared components in `web/ui/src/ui/gr8r/`. `web/ui/src/styles/design-scale.test.ts` fails
when a sheet leaves the scale.

## Principles

Two books set the direction: *The Design of Everyday Things* (Norman) and *Don't Make Me
Think* (Krug). In Lana they mean:

1. **One look, one meaning.** Two things that look the same do the same. One icon stands
   for one idea, and one border weight for one kind of edge.
2. **Show what can be used.** A control has a visible edge, fill or chevron before the
   pointer reaches it. Text that is not a control never looks like one.
3. **Keep things where they were.** The title, the main action and the search field sit in
   the same place on every page.
4. **Close means related.** The space inside a group is smaller than the space between
   groups. Use space first, a divider second, a box last.
5. **Answer every action.** Hover, pressed, focus, busy and disabled all look different.
   A disabled control says why, or is not shown.
6. **One main action per view.** Only one filled button. The rest are secondary or ghost.
7. **Say it in words.** An icon alone is for actions everybody knows (close, search, more).
   It always has a `data-tip` and an accessible name.

## Spacing

| Token | px | Use |
|---|---|---|
| `--s-05` | 2 | title to its caption |
| `--s-1` | 4 | inside a badge, stacked text |
| `--s-15` | 6 | icon to its label |
| `--s-2` | 8 | controls next to each other, compact row padding |
| `--s-3` | 12 | cards in a list, row padding top and bottom |
| `--s-4` | 16 | card padding, row padding left and right, grid gap |
| `--s-5` | 20 | page header to content |
| `--s-6` | 24 | page gutter, between sections |
| `--s-8` and up | 32, 40, 48 | empty states, sign-in and setup |

- Padding of a container: card and panel `16px`; row `12px 16px`; compact row, menu and
  toolbar `8px 12px`; small control `0 8px`; button and field `0 12px`.
- Padding, margin and gap up to 24px use only these values (plus 0 and 1). Larger values are
  room for something else on the page, such as a phone bar, and are free.
- A row at the edge of a card lines up with the card title: both start 16px from the edge.

## Borders

| Token | Means | Use |
|---|---|---|
| `--divider` | same group | between rows in one container |
| `--border` | a container | edge of a card, panel or table |
| `--border-strong` | you can use this | edge of a field, select, secondary button or checkbox |
| `--accent-ink` | chosen | whole edge of the selected card or option |

- Borders are 1px. Checkbox and radio use 1.5px. A dashed `--border-strong` edge means
  "add something here" or "drop something here".
- A container is set apart by a border, a tint or a shadow: pick one. Shadows are for things
  that float (`--shadow-pop`).
- No card inside a card. Split a card with a divider or a tint.
- No coloured bar on the left edge. State is a tint, a badge or the whole edge.
- The last row of a container has no divider.

## Radius

`--r-2xs` 2, `--r-xs` 4, `--r-sm` 6, `--r` 8, `--r-lg` 10, `--r-xl` 12, `--r-2xl` 16,
`--r-full`.

Badge and small tag `--r-xs`; button, field and row `--r-sm`; tile, note and menu `--r`; card
and panel `--r-lg`; dialog `--r-xl`; phone sheet and composer `--r-2xl`; pill, dot and avatar
`--r-full`. A child inside a padded parent takes a smaller step, so the corners stay parallel.

## Page layout

- `.page` starts 24px from the left and top, right under the breadcrumb. Do not set another
  `max-width` or side padding on a page.
- Widths: `--page-w` 1440 for lists and dashboards, `.page-form` 880 for forms and detail
  pages, `.page-read` 720 for text.
- Header (`.ph`): title, one line that says what the page is for, actions on the right with
  the main one last.
- Toolbar below it: search, then filter, then a space, then count and sort.
- Panel with sections (a task, a step): two columns only. A 16px icon at the edge, and every
  title, text and button at 24px. A line above each section, 36px when closed, and more room
  under the content (16px) than inside it (4 to 8px). A row line starts under the text.
- A question that only the owner can answer: one amber card (`.tk-decision`), the colour of the
  "Needs you" badge, with the main answer first. Answers are words without an icon. Amber
  on a card always means "answer this".
- The tasks of a chat are in one bar above its messages (`ChatTaskBar`), in a project and in the
  Workbench. It stays while the chat scrolls. A click opens the task beside the chat; a question
  is answered there.
- Activity: the work of an agent or the owner has a 28px face and a 600 title. The lead always has
  its own face and name. What Lana writes down by itself is a log line: a dot and small grey text.
- Table header: `--fs-xs`, weight 500, `--text-3`, on `--sunken`.

## Type

Geist, and Geist Mono for code, paths and commands. Decided by the owner on 2026-12-30:
the size tokens stay as they are, and three weights are used.

| Token | px | Use |
|---|---|---|
| `--fs-2xs` | 11 | badge count, group label |
| `--fs-xs` | 12 | caption, badge, table header |
| `--fs-sm` | 12.5 | label, button, dense row |
| `--fs` | 13.5 | body |
| `--fs-md` | 14.5 | section and card title |
| `--fs-lg` | 16 | dialog title |
| `--fs-xl` | 19 | title of a side list |
| `--fs-2xl` | 23 | page title, big number |

400 is body, 500 is a label or a control, 600 is a title or a number.

## Icons

Lucide through `Ic`. Decided by the owner on 2026-12-30.

- Sizes: 12 in badges and captions, 14 in buttons and rows, 16 in navigation and icon
  buttons, 20 in tiles and empty states. `Ic` accepts no other size.
- The line is 1.5px on screen at every size.
- One icon per meaning:

| Meaning | Icon | Meaning | Icon |
|---|---|---|---|
| Busy | `loader-circle` | Back to the parent | `arrow-left` |
| Reload, retry, restart | `refresh-cw` | Previous, next | `chevron-left`, `chevron-right` |
| Delete | `trash-2` | Undo, restore | `undo-2` |
| Clear | `eraser` | Go to a page in Lana | `arrow-right` |
| Close, remove from a list | `x` | Opens outside Lana | `external-link` |
| Chat | `messages-square` | Full size | `maximize-2` |
| Comment, question | `message-square` | Settings | `settings` |
| Terminal | `square-terminal` | Rename, edit | `pencil` |
| Warning | `triangle-alert` | Error | `circle-alert` |
| Note | `info` | Done | `circle-check` |

## States

- `--accent` fills (the one filled button, a count). `--accent-ink` is the same
  accent as text, icon or line; in dark mode it is lighter, so it stays readable.
- Hover `--surface-2`, pressed and open `--surface-3`, selected `--accent-soft`.
- Keyboard focus: a 2px `--focus` outline. A field or a card that holds a field uses `--ring`.
- Touch: at least 44px high at phone width.
- Empty state: icon, what is missing, and the button that fixes it.

## One session, one panel

- What belongs to a Workbench session is in one side panel: Tasks, Files,
  Changes and Worktrees are its tabs. They share one width, one open state and
  one set of header buttons. Do not add a second side panel.
- The panel is under the tab strip, beside the panes. With one pane shown, the
  two are one card with a line between them. With split panes the panel is a
  card of its own and follows the focused pane.
- The buttons that open the panel are in the header of the focused terminal.
  The strip of tabs keeps only Usage.
- A terminal header says a state only for "Needs you" and "Exited". The tab and
  the list show working and idle.
- The row under the tabs says what the panel is about: the branch for files,
  the session or the open task for tasks.
- Subagents and background jobs each have one button in the composer's toolbar:
  an icon and a count, side by side, in the Workbench and in agent chats. A
  click shows the list above the field. Do not add rows for them. "Task" means a Lana task; a command that runs behind the chat is a
  "background job".
- A sent message shows once. "Queued" ends when the message is in the
  conversation, or changes to a plain note when the agent is idle without it.
