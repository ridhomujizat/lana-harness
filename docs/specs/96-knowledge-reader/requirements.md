# Spec 96: Knowledge reader

- **Status**: Approved r1 (the owner approved the design on 2026-12-23)
- **Design**: FigCraft page "Knowledge · Reader" in `design/lana-design-system.figcraft`, frames KN·1 to KN·12
- **Related**: spec 48 (graph, review, activity), spec 57 (phone access), spec 95 (laptops), [Knowledge in Lana](../../knowledge-wiki.md)

## Goal

The owner reads what the agents know, in the way of Obsidian: a file tree, tabs, a text column and the links
around a note. Reading only: the app has no page editor.

## Frame

- **REQ-KRD-001** The address names the shown note. Every address in use before this spec keeps working:
  `?scope=`, `?q=`, `?tab=pages&page=`, `?open=`, `?tab=sources&source=`, `?tab=memory&project=&note=`.
- **REQ-KRD-002** Knowledge fills the window. The sidebar folds to its icon rail there, without changing the saved
  choice, and the app's top bar is hidden.
- **REQ-KRD-010** The files panel lists Wiki (by page type), Agent notes, Journal, Shared memory (by project),
  Sources and the pages of online laptops. The folders of the open note open by themselves. A folder that could not
  be read says so and offers Try again. A queued or failed source has a mark.
- **REQ-KRD-011** A note opens in the current tab. ⌘ or Ctrl with a click, or ⌘↵ in the search, opens a new one. The open
  tabs return on the next visit in the same browser. Back and Forward follow the browser history.
- **REQ-KRD-012** The foot of the files panel shows the state of the nightly run, and starts one with Run now.

## Reading

- **REQ-KRD-020** A wiki page shows its title, properties (type, agent, updated, learned from, laptop) and text. The
  details panel shows its outline, nearby notes, the notes that link to it and its original sources. The panel can be
  hidden, and lies over the note below 1181 px.
- **REQ-KRD-021** Pointing at a link to a note shows its first lines. A link without a note is marked.
- **REQ-KRD-022** Loading, a missing note, a failed request, an offline laptop and an empty tab each have their own state.
  A failed request is never shown as an empty list.
- **REQ-KRD-030** ⌘K finds a note by title at once and by its text after a short pause, in the wiki, the journals, the
  sources and shared memory. When the text search fails, the title matches stay.

## Shared memory

- **REQ-KRD-040** A project has a search, a "Last saved by" filter and Active, Expired and All. The counts include only
  the notes that match the search and the writer, and the page says so. When the other status has matches, the empty
  state points there. Filters and scroll position survive reading a note.
- **REQ-KRD-041** A note says who saved it last, and that this comes from the client setup and is not verified. An imported
  note says that the original writer is unknown.
- **REQ-KRD-042** Prompt preview is marked as an example that depends on the prompt. Agent access (who can read and write)
  is separate from Your access (the owner reads every project on the device).
- **REQ-KRD-043** Add to wiki shows the full text and its effect before anything is saved. An expired note cannot be added.

## Phone

- **REQ-KRD-050** Below 901 px the page shows either the files or one note, with a named way back. The bottom bar holds the
  actions of the note, and the details open as a sheet.

## API

- **API-KRD-001** `GET /v1/knowledge/search?q=&limit=` finds notes by their text while the owner types.
  - `q`: at most 200 characters. Every word must match, as the start of a word. An empty `q` gives no hits.
  - `limit`: 1 to 50, default 12.
  - Response: `{"hits":[{"path","title","kind","type","scope","heading","snippet","updated"}]}`, best first, one hit per
    file, `Cache-Control: no-store`. `kind` is `page`, `journal` or `source`.
  - It uses the keyword index only: no model call and no cost.
  - A phone over Tailscale and a linked laptop get no source text, the same limit as `/v1/knowledge/sources`.
  - `503 unavailable` when the knowledge service is not running.

## Checks

| Requirement | Test |
|---|---|
| REQ-KRD-001, 010, 011 | `web/ui/src/views/knowledge-model.test.ts` |
| REQ-KRD-011, 020, 022, 030, 050 | `web/ui/src/views/knowledge-pages.test.tsx` |
| REQ-KRD-040 to 043 | `web/ui/src/views/knowledge-memory.test.tsx` |
| REQ-KRD-002 | `web/ui/src/app/Sidebar.test.tsx` |
| API-KRD-001 | `TestKnowledgeSearchRoute` in `web/`, `TestFindText` in `internal/knowledge/` |
