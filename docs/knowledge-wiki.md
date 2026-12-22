# Building a wiki from project notes

Lana uses the [LLM wiki pattern](https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f). Keep original evidence, let the knowledge agent maintain linked Markdown pages, and inspect the results in Knowledge or Obsidian. The [MindStudio walkthrough](https://www.mindstudio.ai/blog/andrej-karpathy-llm-wiki-obsidian-codeex-second-brain) describes a similar workflow with a separate automation.

[Desktop](../design/export/knowledge-memory.png) · [Publication review](../design/export/knowledge-memory-review.png) · [Mobile](../design/export/knowledge-memory-mobile.png)

## Try one decision

1. Use a build that includes **Knowledge → Shared memory**. Run `lana memory status` from a bound project. For a new project, follow [shared memory setup](eval/shared-memory.md#set-up-a-project). Claude Code imports are snapshots. Private sessions, unbound folders and external read-only catalogs stay outside the reader.
2. Run Lana's daemon and open the local owner dashboard. Pick a project and search its notes. **Full note** shows the description and body. **Agent view** shows how the recall hook formats one match. It does not record who actually saw it. **Project access** shows the project's agent permissions.
3. Select an active decision and choose **Add to wiki**. Review the Markdown and choose **Save and compile**. This sends the note to the configured knowledge agent's model. The global vault can be read beyond the project's reader list. Keep private material in the project. If compilation is unavailable, configure a knowledge agent and check **Knowledge → Activity**.
4. Inspect the source and watch Activity for failures. When compilation finishes, find the resulting topic, project or person in **Pages** and explore its links in **Graph**. Ask a Lana agent with knowledge tools to explain the decision, cite the source, and flag conflicts.
5. To keep a useful answer, review it, add supporting links, then save it as Markdown in the inbox. Review the new pages and the periodic lint report for missing links or contradictory claims.

Publication stores a versioned snapshot with the project, note ID, revision, writer, date, optional expiry, description and body. A stale or expired selection is rejected. Repeating a successful publication of the same revision reuses the source. A newer revision becomes another source. Archiving or expiring the original does not retract evidence already copied into the wiki.

## Use the same folder in Obsidian

Expand **Use with Obsidian** on the Shared memory tab. On the daemon's computer, open the displayed folder as an Obsidian vault once. The default is `$LANA_HOME/knowledge`, usually `~/.lana/knowledge`. The [Obsidian links](https://help.obsidian.md/uri) in Lana use absolute paths on that computer.

| Location | Purpose |
| --- | --- |
| `inbox/` | Incoming clips and notes. Set this as the Web Clipper template's destination. |
| `sources/` | Original evidence saved by Lana. Leave these files unchanged. |
| `wiki/` | Compiled pages with source references and links such as `[[Branch policy]]`. |
| `KNOWLEDGE.md` | Editable conventions for the compiler. |
| `index.md` | Generated catalog. Lana regenerates it after page changes. |
| `log.md` | Append-only record of changes and upkeep. |
| `journal/` | Journal entries maintained by Lana's existing knowledge passes. |

With a knowledge agent configured, the daemon normally scans the inbox every five minutes. Drop regular Markdown, text, HTML or PDF files directly into it. A newly changed file waits at least ten seconds. Once saved as a source, the inbox copy is removed. Compilation runs in the background. Check Activity if a source fails. Do not drop files directly into `sources/` to request compilation.

For contacts, keep one linked person page per person. An example convention for `KNOWLEDGE.md` is “When a meeting names a contact, update the existing person page with a dated interaction, its source, and the related project. Keep uncertain identities separate.” This uses the existing person and journal features. There is no separate CRM collection, automatic Git push, or ingestion of every private conversation.

## Context and verification

Claude Code, Codex, Antigravity and Lana continue using the same per-project recall path. Up to three matching project summaries of 240 Unicode characters each may be added automatically. The wiki and its index are never appended by the shared-memory hook. External clients do not gain general access to the global wiki through publication.

Run the following from the project development shell with the dashboard dependencies installed.

```sh
go test ./internal/sharedmemory ./web ./agent/knowledge -run 'TestOwnerCatalog|TestMemoryPublication|TestMemorySource'
go test ./internal/sharedmemory -run '^$' -bench BenchmarkOwnerCatalog
(cd web/ui && npx vitest run src/views/knowledge*.test.tsx)
```

The compiler integration test uses a simulated model and real temporary Markdown and SQLite storage. The benchmark measures local searches across 100 synthetic notes of about 2 KB each and reading a single note. It excludes HTTP, browser rendering and model calls.
