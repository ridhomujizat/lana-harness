import { useEffect, useState } from "react";
import { errorMessage, request } from "../api/client";
import { Markdown } from "../lib/markdown";
import { Button, EmptyState, SearchInput, Select } from "../ui/gr8r";
import { knowledgeHref, openHref } from "./knowledge-shared";

const base = "/v1/knowledge/memory/";
type Project = { id: string; readers: string[]; writers: string[] };
type Note = {
  id: string;
  source: string;
  updated: string;
  description: string;
  active: boolean;
  expires?: string;
  revision: string;
  body?: string;
  preview?: string;
};
type Publication = { path: string; queued: boolean; duplicate: boolean };

type Wiki = { agent: string; path: string };

function obsidianHref(vault: string, file: string) {
  return "obsidian://open?path=" + encodeURIComponent(vault.replace(/[/\\]$/, "") + "/" + file);
}

function ObsidianGuide({ path }: { path: string }) {
  return (
    <details className="kg-obsidian">
      <summary>Use with Obsidian</summary>
      <p>On the device running Lana, open this folder as a vault once.</p>
      <code>{path}</code>
      <p>Save Web Clipper files in <code>inbox/</code>. Lana moves processed clips into <code>sources/</code> and builds linked pages in <code>wiki/</code>. Only clip material you want to share with your knowledge agent.</p>
      <div className="kg-toolbar">
        <a href={obsidianHref(path, "index.md")}>Open index</a>
        <a href={obsidianHref(path, "KNOWLEDGE.md")}>Edit wiki rules</a>
        <a href={obsidianHref(path, "log.md")}>Read log</a>
      </div>
    </details>
  );
}

// Changing the project, search or note hides stale results immediately.
function useMemory<T>(path: string, delay = 0): { data?: T; error?: string } {
  const [result, setResult] = useState<{ path: string; data?: T; error?: string }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(() => {
      request<T>("GET", base + path, undefined, { signal })
        .then((data) => { if (!signal.aborted) setResult({ path, data }); })
        .catch((e) => { if (!signal.aborted) setResult({ path, error: errorMessage(e) }); });
    }, delay);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [path, delay]);
  return result?.path === path ? result : {};
}

function writer(name: string) {
  const names = new Map([
    ["claude", "Claude Code"], ["codex", "Codex"], ["agy", "Antigravity"],
    ["import", "Imported"], ["local-owner", "Owner"],
  ]);
  return names.get(name) || name.replace(/^lana:/, "Lana · ") || "Unknown";
}

function title(id: string) {
  return id.replace(/[-_]+/g, " ").replace(/^./, (c) => c.toUpperCase());
}

function PublicationAction({ note, project, wiki }: { note: Note; project: string; wiki: Wiki }) {
  const [review, setReview] = useState(false);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<Publication>();
  const [error, setError] = useState("");
  async function publish() {
    setBusy(true);
    setError("");
    try {
      setResult(await request<Publication>("POST", base + "publish", {
        project, id: note.id, revision: note.revision,
      }));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }

  if (!note.active) return null;
  if (!wiki.agent) return <p>Configure a knowledge agent to add this note to the wiki.</p>;
  if (result) return (
    <div role="status">
      {result.queued ? "Source saved. Wiki compilation queued." : "This version is already in the vault."}
      {" "}<a href={obsidianHref(wiki.path, result.path)}>Open source in Obsidian</a>
      {" · "}<a href={knowledgeHref({ tab: "activity" })}>Activity</a>
    </div>
  );
  if (!review) return <Button variant="secondary" icon="plus" onClick={() => setReview(true)}>Add to wiki</Button>;
  return (
    <section className="kg-publish">
      <strong>Share this version beyond {project}?</strong>
      <p>The full note will be saved in the shared vault and sent to the model used by {wiki.agent}.
        Other agents can find the resulting pages. Editing, archiving or expiring the original will not remove this copy.</p>
      <details>
        <summary>Review Markdown</summary>
        <pre>{note.description}{"\n\n"}{note.body}</pre>
      </details>
      {error && <p role="alert">{error}</p>}
      <div className="kg-toolbar">
        <Button loading={busy} disabled={busy} onClick={publish}>Save and compile</Button>
        <Button variant="secondary" disabled={busy} onClick={() => setReview(false)}>Cancel</Button>
      </div>
    </section>
  );
}

function MemoryReader({ project, id, wiki }: { project: Project; id: string; wiki: Wiki }) {
  const { data: note, error } = useMemory<Note>("note?" + new URLSearchParams({ project: project.id, id }));
  const [preview, setPreview] = useState(false);
  if (error) return <p role="alert">{error}</p>;
  if (!note) return <p role="status">Loading note…</p>;
  return (
    <article className="kg-reader" aria-label={title(note.id)}>
      <div className="kg-reader-top">
        <code className="mono kg-reader-path">{project.id} / {note.id}.md</code>
        <div className="kg-chips">
          <button className={"kg-chip" + (!preview ? " on" : "")} aria-pressed={!preview} onClick={() => setPreview(false)}>Full note</button>
          <button className={"kg-chip" + (preview ? " on" : "")} aria-pressed={preview} onClick={() => setPreview(true)}>Agent view</button>
        </div>
      </div>
      <h2 className="kg-reader-title">{title(note.id)}</h2>
      <div className="kg-reader-meta">
        <span>Last writer · {writer(note.source)}</span>
        {note.updated && <span>Updated {note.updated.slice(0, 10)}</span>}
        <span className={note.active ? "active" : "expired"}>
          {note.active ? (note.expires ? "Expires " + note.expires + " UTC" : "Active") : "Expired or invalid expiry"}
        </span>
      </div>
      <div className="kg-reader-body">
        {preview ? (
          <>
            {note.active ? (
              <>
                <p>Prompt preview if this note matches. Up to three summaries are selected, with up to 240 characters each.</p>
                <pre>{note.preview}</pre>
              </>
            ) : <p>Excluded from automatic recall.</p>}
            <p>Readers can request the full note with <code>shared_memory_read</code> using ID <code>{id}</code>.</p>
          </>
        ) : (
          <>
            <p className="kg-memory-lead">{note.description}</p>
            <Markdown text={note.body} wikiLink={(target, label) => <a href={openHref(target)}>{label || target}</a>} />
          </>
        )}
      </div>
      <details className="kg-backlinks">
        <summary>Project access</summary>
        <p>Can read · {project.readers.map(writer).join(", ") || "No agents"}</p>
        <p>Can write · {project.writers.map(writer).join(", ") || "No agents"}</p>
      </details>
      <PublicationAction note={note} project={project.id} wiki={wiki} />
    </article>
  );
}

function Catalog({ project, wiki }: { project: Project; wiki: Wiki }) {
  const [query, setQuery] = useState("");
  const [source, setSource] = useState("");
  const [filter, setFilter] = useState("Active");
  const [selected, setSelected] = useState("");
  const { data, error } = useMemory<Note[]>("notes?" + new URLSearchParams({ project: project.id, q: query.trim() }), query ? 250 : 0);
  const notes = data || [];
  const writers = new Set(notes.map((n) => n.source).filter(Boolean));
  if (source) writers.add(source);
  const matches = notes.filter((n) => !source || source === n.source);
  const groups = new Map([
    ["Active", matches.filter((n) => n.active)],
    ["Expired", matches.filter((n) => !n.active)],
    ["All", matches],
  ]);
  const visible = groups.get(filter) || [];
  const current = visible.find((n) => n.id === selected) || visible[0];
  return (
    <div className={"kg-tab kg-pages-tab" + (selected && current ? " has-page" : "")}>
      <div className="kg-toolbar">
        <SearchInput size="sm" kbd={null} placeholder="Search notes" aria-label="Search notes" value={query}
          onChange={(event) => { setQuery(event.target.value); setSelected(""); }} wrapClassName="kg-search" />
        <Select size="sm" aria-label="Last writer" value={source}
          onChange={(value) => { setSource(value); setSelected(""); }}
          options={[{ value: "", label: "All writers" }, ...Array.from(writers, (v) => ({ value: v, label: writer(v) }))]} />
        <div className="kg-chips">
          {Array.from(groups, ([name, rows]) => (
            <button key={name} className={"kg-chip" + (name === filter ? " on" : "")}
              aria-pressed={name === filter} onClick={() => { setFilter(name); setSelected(""); }}>
              {name} <span className="kg-chip-n">{rows.length}</span>
            </button>
          ))}
        </div>
      </div>
      {error ? <p role="alert">{error}</p> : !data ? <p role="status">Loading notes…</p> : !current ? (
        <EmptyState icon="book-open" title="No matching notes" text="Try another search, writer or status." />
      ) : (
        <div className="kg-pages-grid">
          <div className="kg-list" aria-label="Project notes">
            {visible.map((note) => (
              <button key={note.id} className={"kg-row" + (note === current ? " on" : "")}
                aria-current={note === current} onClick={() => setSelected(note.id)}>
                <span className="kg-row-main">
                  <span className="kg-row-title">{title(note.id)}</span>
                  <span className="kg-memory-summary">{note.description}</span>
                  <span className="kg-row-meta">{writer(note.source)} · {note.updated.slice(0, 10)}{!note.active && " · Expired"}</span>
                </span>
              </button>
            ))}
          </div>
          <div className="kg-reader-wrap">
            <button className="kg-back" onClick={() => setSelected("")}>← Back to notes</button>
            <MemoryReader key={current.id + current.revision} id={current.id} project={project} wiki={wiki} />
          </div>
        </div>
      )}
    </div>
  );
}

export function MemoryTab({ wiki }: { wiki: Wiki }) {
  const [id, setID] = useState("");
  const [version, setVersion] = useState(0);
  const { data, error } = useMemory<Project[]>("projects?refresh=" + version);
  const project = data?.find((p) => p.id === id) || data?.[0];
  return (
    <div className="kg-tab kg-memory">
      <div className="kg-toolbar">
        {project && <Select size="sm" aria-label="Project" value={project.id} onChange={setID}
          options={(data || []).map((p) => ({ value: p.id, label: p.id }))} />}
        <Button variant="secondary" icon="refresh-cw" onClick={() => setVersion(version + 1)}>Refresh notes</Button>
      </div>
      {wiki.path && <ObsidianGuide path={wiki.path} />}
      {error ? <p role="alert">{error}</p> : !data ? <p role="status">Loading projects…</p> : project ? (
        <Catalog key={project.id} project={project} wiki={wiki} />
      ) : (
        <EmptyState icon="book-open" title="No shared projects on this device"
          text="Run lana memory init --readers claude,codex,agy my-project in your project folder, then refresh." />
      )}
    </div>
  );
}
