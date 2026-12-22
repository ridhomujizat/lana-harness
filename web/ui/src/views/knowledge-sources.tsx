import { useState } from "react";
import { errorMessage, request } from "../api/client";
import { useKnowledgeResource } from "../api/knowledge-resource";
import { Markdown } from "../lib/markdown";
import { Button, Drawer, EmptyState, Field, Input, SearchInput, Textarea } from "../ui/gr8r";
import { knowledgeHref, openHref, pageHref } from "./knowledge-shared";

type Source = { path: string; status: string; updated: number };
type Document = Source & {
  text: string;
  next?: number;
  error?: string;
  pages: { title: string; path: string }[];
};
type Rules = { text: string; revision: string };
type Capture = { title: string; text: string };
const base = "/v1/knowledge/";

function SourceEditor({ agent, close, saved }: {
  agent: string;
  close: () => void;
  saved: (path: string, message: string) => void;
}) {
  const [url, setUrl] = useState("");
  const [title, setTitle] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const clipping = !!url.trim();

  async function submit() {
    setError("");
    setBusy(true);
    try {
      if (clipping) {
        const draft = await request<Capture>("POST", base + "clip", { url: url.trim() });
        setTitle(draft.title);
        setText(draft.text);
        setUrl("");
      } else {
        const result = await request<{ path: string; queued: boolean }>("POST", base + "sources", { title, text });
        saved(result.path, result.queued ? "Source saved. Lana will compile it in the background." : "This source is already saved.");
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Drawer full title="Add source" header={<strong>Add source</strong>} dismissible={!busy} onClose={close} className="kg-editor">
      <form onSubmit={(event) => { event.preventDefault(); void submit(); }}>
        {!text && !title && (
          <Field label="Public article URL" hint="Preview an article or write a note below.">
            <Input type="url" placeholder="https://..." value={url} disabled={busy} onChange={(e) => setUrl(e.target.value)} />
          </Field>
        )}
        {!clipping && (
          <>
            <Field label="Title"><Input value={title} required disabled={busy} onChange={(e) => setTitle(e.target.value)} /></Field>
            <Field label="Note or article" hint="Markdown and [[page links]] are supported.">
              <Textarea rows={14} value={text} required disabled={busy} onChange={(e) => setText(e.target.value)} />
            </Field>
            <p>Saving shares this source with the wiki and sends it to the model used by {agent}.</p>
          </>
        )}
        {error && <p role="alert">{error}</p>}
        <div className="kg-toolbar">
          <Button variant="primary" type="submit" disabled={busy || (!clipping && (!title.trim() || !text.trim()))} loading={busy}>
            {clipping ? "Preview article" : "Save and compile"}
          </Button>
          <Button variant="secondary" onClick={close} disabled={busy}>Cancel</Button>
        </div>
      </form>
    </Drawer>
  );
}

function RulesEditor({ close, saved }: { close: () => void; saved: () => void }) {
  const { data, error } = useKnowledgeResource<Rules>("rules");
  const [draft, setDraft] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  async function save() {
    if (!data || !draft) return;
    setBusy(true);
    try {
      await request<Rules>("PUT", base + "rules", { text: draft, revision: data.revision });
      saved();
    } catch (err) {
      setFailure(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Drawer full title="Wiki rules" header={<strong>Wiki rules</strong>} dismissible={!busy} onClose={close} className="kg-editor">
      {error ? <p role="alert">{error}</p> : !data ? <p role="status">Loading rules…</p> : (
        <form onSubmit={(event) => { event.preventDefault(); void save(); }}>
          <p>These instructions guide how Lana compiles future sources. Existing pages stay unchanged.</p>
          <Field label="Writing and linking rules" hint="Markdown · 32 KiB maximum">
            <Textarea rows={20} value={draft ?? data.text} disabled={busy} onChange={(e) => setDraft(e.target.value)} />
          </Field>
          {failure && <p role="alert">{failure}</p>}
          <div className="kg-toolbar">
            <Button variant="primary" type="submit" disabled={busy || !draft?.trim() || draft === data.text} loading={busy}>Save rules</Button>
            <Button variant="secondary" disabled={busy} onClick={close}>Cancel</Button>
          </div>
        </form>
      )}
    </Drawer>
  );
}

function sourceName(path: string) {
  return path.replace(/^sources\/(?:\d{4}-\d{2}-\d{2} )?/, "").replace(/\.(md|txt|pdf)$/i, "");
}

function hasPendingSources(items: Source[]) {
  return items.some((item) => item.status === "pending");
}

function state(status: string) {
  return status === "done" ? "Compiled" : status === "pending" ? "Queued" : "Failed";
}

function SourceReader({ path }: { path: string }) {
  const [positions, setPositions] = useState([0]);
  const [plain, setPlain] = useState(false);
  const params = new URLSearchParams({ path, offset: String(positions.at(-1)) });
  const { data, error } = useKnowledgeResource<Document>("source?" + params);
  const pdf = path.endsWith(".pdf");
  const pdfUrl = base + "pdf?" + new URLSearchParams({ path });
  const markdown = path.endsWith(".md");
  if (error) return <p role="alert">{error}</p>;
  if (!data) return <p role="status">Opening source…</p>;
  // Show the URL as provenance while preserving the saved Markdown verbatim.
  const clipped = markdown && positions.length === 1
    ? /^---\nsource_url: "([^"\n]+)"\n---\n\n/.exec(data.text)
    : null;
  const articleURL = clipped?.[1] && /^https?:\/\//i.test(clipped[1]) ? clipped[1] : "";
  return (
    <article className="kg-reader" aria-label={sourceName(path)}>
      <div className="kg-reader-top">
        <code className="mono kg-reader-path">{path}</code>
        {markdown && (
          <Button size="sm" variant="secondary" onClick={() => setPlain(!plain)}>
            {plain ? "Reading view" : "Raw Markdown"}
          </Button>
        )}
      </div>
      <h2 className="kg-reader-title">{sourceName(path)}</h2>
      <div className="kg-reader-meta">
        <span>{state(data.status)}</span>
        <span>{new Date(data.updated).toLocaleString()}</span>
        {articleURL && <a href={articleURL} target="_blank" rel="noreferrer">Original article</a>}
        {pdf && <a href={pdfUrl} target="_blank" rel="noreferrer">Open PDF</a>}
      </div>
      {data.error && <p role="alert">{data.error}</p>}
      {data.pages.length > 0 && (
        <section className="kg-source-links">
          <h3 className="kg-lbl">Pages citing this source</h3>
          {data.pages.map((page) => <a key={page.path} href={pageHref(page.path)}>{page.title}</a>)}
        </section>
      )}
      <div className="kg-reader-body knowledge-report">
        {pdf ? <iframe src={pdfUrl} title={sourceName(path)} /> : markdown && !plain ? (
          <Markdown text={articleURL && clipped ? data.text.slice(clipped[0].length) : data.text} wikiLink={(target, label) => <a href={openHref(target)}>{label || target}</a>} />
        ) : <pre>{data.text}</pre>}
      </div>
      <div className="kg-toolbar">
        {positions.length > 1 && <Button variant="secondary" onClick={() => setPositions(positions.slice(0, -1))}>Previous section</Button>}
        {data.next && <Button variant="secondary" onClick={() => setPositions([...positions, data.next!])}>Next section</Button>}
      </div>
    </article>
  );
}

export function SourcesTab({ source, agent, reload }: { source?: string; agent: string; reload: number }) {
  const [editor, setEditor] = useState<"source" | "rules">();
  const [query, setQuery] = useState("");
  const [message, setMessage] = useState("");
  const [version, setVersion] = useState(0);
  const { data, error } = useKnowledgeResource<Source[]>("sources?refresh=" + reload + "-" + version, 0, hasPendingSources);
  const visible = (data || []).filter((item) => item.path.toLowerCase().includes(query.trim().toLowerCase()));
  const selected = source || visible[0]?.path;
  const current = data?.find((item) => item.path === selected);
  const close = () => setEditor(undefined);
  function refresh() {
    setMessage("");
    setVersion((v) => v + 1);
  }
  return (
    <div className={"kg-tab kg-pages-tab kg-library" + (source ? " has-page" : "")}>
      <div className="kg-toolbar">
        <SearchInput size="sm" kbd={null} placeholder="Find a source" aria-label="Find a source"
          wrapClassName="kg-search" value={query} onChange={(event) => {
            setQuery(event.target.value);
            if (source) window.location.hash = knowledgeHref({ tab: "sources" });
          }} />
        <Button variant="secondary" icon="refresh-cw" onClick={refresh}>Refresh</Button>
        <Button variant="secondary" onClick={() => setEditor("rules")}>Wiki rules</Button>
        <Button variant="primary" icon="plus" disabled={!agent} onClick={() => setEditor("source")}>Add source</Button>
      </div>
      {!agent && <p>Configure a knowledge agent to compile new sources.</p>}
      {message && <p role="status">{message}</p>}
      {editor === "source" && <SourceEditor agent={agent} close={close} saved={(path, note) => {
        close();
        refresh();
        setQuery("");
        setMessage(note);
        window.location.hash = openHref(path);
      }} />}
      {editor === "rules" && <RulesEditor close={close} saved={() => { close(); setMessage("Wiki rules saved."); }} />}
      {error ? <p role="alert">{error}</p> : !data ? <p role="status">Loading sources…</p> : !selected ? (
        <EmptyState icon="book-open" title={query ? "No matching sources" : "Save your first source"}
          text={query ? "Try another title." : "Add a note, paste an article link or upload a document."} />
      ) : (
        <div className="kg-pages-grid">
          <nav className="kg-list" aria-label="Sources">
            {visible.map((item) => (
              <a key={item.path} className={"kg-row" + (item.path === selected ? " on" : "")}
                href={openHref(item.path)} aria-current={item.path === selected}>
                <span className="kg-row-main">
                  <span className="kg-row-title">{sourceName(item.path)}</span>
                  <span className="kg-row-meta">{state(item.status)} · {new Date(item.updated).toLocaleDateString()}</span>
                </span>
                <span className="kg-type-chip">{item.path.split(".").at(-1)?.toUpperCase()}</span>
              </a>
            ))}
          </nav>
          <div className="kg-reader-wrap">
            <a className="kg-back" href={knowledgeHref({ tab: "sources" })}>← All sources</a>
            <SourceReader key={selected + current?.status} path={selected} />
          </div>
        </div>
      )}
    </div>
  );
}
