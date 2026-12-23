# Knowledge in Lana

Use **Knowledge** in the local owner dashboard to collect sources, read linked pages, and manage what the knowledge agent writes. Lana stores Markdown and builds the index locally. The model configured for the knowledge agent processes the material you submit.

[Reader](../design/export/knowledge-reader.png) · [Source reader](../design/export/knowledge-sources.png) · [Add source](../design/export/knowledge-add-source.png) · [Wiki rules](../design/export/knowledge-rules.png) · [Shared memory](../design/export/knowledge-memory.png) · [Mobile](../design/export/knowledge-sources-mobile.png)

## Read your notes

The files panel on the left lists everything on this device: **Wiki** by page type, **Agent notes**, **Journal**, **Shared memory** by project and **Sources**. Select a note to read it. The panel on the right shows its outline, nearby notes, the notes that link to it and its original sources.

- **⌘K** (Ctrl K) finds a note by its title or by the text inside it.
- **⌘-click** opens a note in a new tab. Your tabs are still open on the next visit.
- Point at a link to see the first lines of the note behind it.
- On a phone, the bottom bar holds the files, links and graph of the open note.

Pages are read-only here. Agents write them, and you steer them with sources and wiki rules.

## Save a source

Start the Lana daemon with a configured knowledge agent. Choose one of the following ways to add information.

- **Add source** (the + at the top of the files panel) opens a note editor. Give your note a title, enter Markdown, and select **Save and compile**. Use this for a decision, a journal excerpt, or a useful answer from a chat.
- **Add source → Public article URL** fetches the readable content of a public article. Select **Preview article**. Review the converted Markdown, keep its origin URL, and edit the text before saving. The preview alone does not add the article or send it to the model. For a page behind a login or requiring JavaScript, paste the relevant text instead.
- **Upload** accepts Markdown, text, HTML and PDF files up to 30 MB each. The daemon processes uploads through its inbox. If a file is still waiting, check **Activity** and refresh **Sources** after processing.
- **Shared memory** shows the managed projects on this device. Open an active project note, choose **Review and add to wiki**, check the Markdown and select **Save and compile**. Use **Read source** to see the saved version inside Lana.

**Sources** shows queued, compiled and failed entries. While work is queued, the list refreshes every five seconds while open. Read the original in sections, or switch to **Raw Markdown**. PDFs use the browser's PDF viewer. A saved source stays available even if compilation fails.

## Follow the evidence

1. Open a compiled source. **Used in** links to the pages made from it.
2. In a wiki page, follow links between topics, projects and people. **Original sources** opens the evidence behind a page. **Ask** starts a conversation with a Lana agent.
3. Explore connections in **Graph**, including source nodes. Use **Review** for pending proposals.
4. Check **Activity** for changes, failures and the latest lint report. **Run now** starts a consolidation pass.

To adjust how future sources are compiled, choose **Wiki rules** at the top of the files panel. For example, ask Lana to write in Indonesian, cite decisions with their dates, link each person to the relevant project, and flag unresolved contradictions. Saving rules leaves existing pages unchanged. Only the local owner can edit the rules. If a second editor saved a newer revision, copy your draft and reopen the editor before merging changes.

## Sharing and context

A project keeps its own reader and writer permissions. The shared wiki can be read beyond that list. Keep private material in the project. Publication copies the selected revision, including project ID, note ID, last writer, update date, optional expiry, description and body. Lana rejects stale or expired selections. Publishing the same successful revision again reuses its source. A later revision becomes a new source. Archiving or expiring the original does not retract an existing wiki copy.

**Prompt preview** shows how the shared memory hook formats one match. It is an example: an agent gets the line only when its prompt matches the note. The hook sends up to three summaries of 240 Unicode characters each and never adds the full wiki to every prompt. External clients keep their existing project scope. See [shared memory setup](eval/shared-memory.md#set-up-a-project) for initial client configuration.

Existing files remain under the configured knowledge directory, normally `$LANA_HOME/knowledge`. The dashboard uses the same sources, pages, rules, index and log. No folder conversion or external application is required.

## Verification

Run in the project development shell with dashboard dependencies installed.

```sh
go test ./internal/sharedmemory ./web ./agent/knowledge ./tools -run 'TestLibrary|TestKnowledgeSearch|TestOwnerCatalog|TestMemoryPublication|TestMemorySource|TestArticleClip'
(cd web/ui && npx vitest run src/views/knowledge)
```

The integration tests use temporary Markdown and SQLite storage and a simulated model. The design follows the [LLM wiki pattern](https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f).
