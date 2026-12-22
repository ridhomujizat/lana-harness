# Knowledge in Lana

Use **Knowledge** in the local owner dashboard to collect sources, read linked pages, and manage what the knowledge agent writes. Lana stores Markdown and builds the index locally. The model configured for the knowledge agent processes the material you submit.

[Source reader](../design/export/knowledge-sources.png) · [Add source](../design/export/knowledge-add-source.png) · [Wiki rules](../design/export/knowledge-rules.png) · [Shared memory](../design/export/knowledge-memory.png) · [Mobile](../design/export/knowledge-sources-mobile.png)

## Save a source

Start the Lana daemon with a configured knowledge agent. Choose one of the following ways to add information.

- **Sources → Add source** opens a note editor. Give your note a title, enter Markdown, and select **Save and compile**. Use this for a decision, a journal excerpt, or a useful answer from a chat.
- **Sources → Add source → Public article URL** fetches the readable content of a public article. Select **Preview article**. Review the converted Markdown, keep its origin URL, and edit the text before saving. The preview alone does not add the article or send it to the model. For a page behind a login or requiring JavaScript, paste the relevant text instead.
- **Upload** accepts Markdown, text, HTML and PDF files up to 30 MB each. The daemon processes uploads through its inbox. If a file is still waiting, check **Activity** and refresh **Sources** after processing.
- **Shared memory** shows the managed projects on this device. Select an active project note, choose **Add to wiki**, review the Markdown and select **Save and compile**. Use **Read source** to see the saved version inside Lana.

**Sources** shows queued, compiled and failed entries. While work is queued, the list refreshes every five seconds while open. Search by title, read the original in sections, or switch to **Raw Markdown**. PDFs use the browser's PDF viewer. A saved source stays available even if compilation fails.

## Follow the evidence

1. Open a compiled source. **Pages citing this source** links to related pages.
2. In **Pages**, search the index and follow links between topics, projects and people. **Original sources** opens the evidence behind a page. **Ask** starts a conversation with a Lana agent.
3. Explore connections in **Graph**, including source nodes. Use **Review** for pending proposals.
4. Check **Activity** for changes, failures and the latest lint report. **Run now** starts a consolidation pass.

To adjust how future sources are compiled, go to **Sources → Wiki rules**. For example, ask Lana to write in Indonesian, cite decisions with their dates, link each person to the relevant project, and flag unresolved contradictions. Saving rules leaves existing pages unchanged. Only the local owner can edit the rules. If a second editor saved a newer revision, copy your draft and reopen the editor before merging changes.

## Sharing and context

A project keeps its own reader and writer permissions. The shared wiki can be read beyond that list. Keep private material in the project. Publication copies the selected revision, including project ID, note ID, last writer, update date, optional expiry, description and body. Lana rejects stale or expired selections. Publishing the same successful revision again reuses its source. A later revision becomes a new source. Archiving or expiring the original does not retract an existing wiki copy.

**Agent view** shows how the shared memory hook formats one match. The hook sends up to three summaries of 240 Unicode characters each and never adds the full wiki to every prompt. External clients keep their existing project scope. See [shared memory setup](eval/shared-memory.md#set-up-a-project) for initial client configuration.

Existing files remain under the configured knowledge directory, normally `$LANA_HOME/knowledge`. The dashboard uses the same sources, pages, rules, index and log. No folder conversion or external application is required.

## Verification

Run in the project development shell with dashboard dependencies installed.

```sh
go test ./internal/sharedmemory ./web ./agent/knowledge ./tools -run 'TestLibrary|TestOwnerCatalog|TestMemoryPublication|TestMemorySource|TestArticleClip'
(cd web/ui && npx vitest run src/views/knowledge*.test.tsx)
```

The integration tests use temporary Markdown and SQLite storage and a simulated model. The design follows the [LLM wiki pattern](https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f).
