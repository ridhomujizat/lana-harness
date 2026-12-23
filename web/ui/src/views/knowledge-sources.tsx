import { useMemo, useState } from "react";
import { errorMessage, request } from "../api/client";
import { useKnowledgeResource } from "../api/knowledge-resource";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import { Button, Drawer, EmptyState, Field, Input, Textarea } from "../ui/gr8r";
import { fullDate, outlineOf, refHref, sourceKind, sourceName } from "./knowledge-model";
import type { SourceItem } from "./knowledge-model";
import { openHref, pageHref } from "./knowledge-shared";
import {
  LinkRows,
  NoteBar,
  NoteFailed,
  NoteGone,
  NoteLoading,
  NoteSide,
  PhoneBar,
  Properties,
  useOutline,
  useScrollMemory,
  useShell,
} from "./knowledge-shell";

/* The original files behind the wiki: add one, edit the rules Lana follows
   when it compiles them, and read each file with the notes made from it. */

type Document = SourceItem & {
  text: string;
  next?: number;
  error?: string;
  pages: { title: string; path: string }[];
};
type Rules = { text: string; revision: string };
type Capture = { title: string; text: string };
const base = "/v1/knowledge/";

export function SourceEditor({ agent, close, saved }: {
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

export function RulesEditor({ close, saved }: { close: () => void; saved: () => void }) {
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

function statusText(status: string): string {
  return status === "done" ? "Compiled" : status === "pending" ? "Queued" : "Failed";
}

const SOURCES = { label: "Sources", href: refHref({ kind: "sources" }) };

export function SourceView({ path }: { path: string }) {
  const { library, setSheet } = useShell();
  const [positions, setPositions] = useState([0]);
  const [plain, setPlain] = useState(false);
  const [again, setAgain] = useState(0);
  const offset = positions.at(-1) || 0;
  const listed = library.sources.data?.find((item) => item.path === path);
  /* A queued source is read again once Lana has compiled it. */
  const compiled = listed && listed.status !== "pending" ? 1 : 0;
  const { data, error, status } = useKnowledgeResource<Document>(
    "source?" + new URLSearchParams({ path, offset: String(offset) }), 0, again * 2 + compiled
  );
  /* Only the first section lists the notes that cite the source. */
  const [citing, setCiting] = useState<Document["pages"]>([]);
  if (data && offset === 0 && data.pages !== citing) setCiting(data.pages);
  const { ref, onScroll } = useScrollMemory(openHref(path) + "@" + offset, Boolean(data));

  const pdf = path.endsWith(".pdf");
  const pdfUrl = base + "pdf?" + new URLSearchParams({ path });
  const markdown = path.endsWith(".md");
  /* Show the URL as provenance while preserving the saved Markdown verbatim. */
  const clipped = markdown && offset === 0
    ? /^---\nsource_url: "([^"\n]+)"\n---\n\n/.exec(data?.text || "")
    : null;
  const articleURL = clipped?.[1] && /^https?:\/\//i.test(clipped[1]) ? clipped[1] : "";
  const text = articleURL && clipped ? (data?.text || "").slice(clipped[0].length) : data?.text || "";
  const reading = markdown && !plain;
  const outline = useMemo(() => (reading ? outlineOf(text) : []), [reading, text]);
  const { track, section } = useOutline(ref, outline);
  const rawButton = markdown && data ? (
    <Button size="sm" variant="secondary" onClick={() => setPlain(!plain)}>
      {plain ? "Reading view" : "Raw Markdown"}
    </Button>
  ) : null;

  return (
    <>
      <section className="kn-view">
        <NoteBar crumbs={[SOURCES, { label: sourceName(path) }]} back={SOURCES} actions={rawButton} phoneActions={rawButton} />
        <div
          ref={ref}
          className="kn-scroll"
          tabIndex={-1}
          onScroll={() => {
            onScroll();
            track();
          }}
        >
          {status === 404 ? (
            <NoteGone text="It was removed, or it was never saved through Lana." back={SOURCES} />
          ) : error ? (
            <NoteFailed title="Could not open this source" text={error} onRetry={() => setAgain(again + 1)} />
          ) : !data ? (
            <NoteLoading label="Opening source…" />
          ) : (
            <article className={"kn-column" + (pdf ? " is-wide" : "")} aria-label={sourceName(path)}>
              <h1 className="kn-title">{sourceName(path)}</h1>
              <Properties
                rows={[
                  { icon: "file-text", label: "File", value: <code className="kn-path">{path}</code> },
                  {
                    icon: "activity",
                    label: "Status",
                    value: (
                      <>
                        <span className={data.status === "done" ? "kn-ok" : "kn-warn"}>{statusText(data.status)}</span>
                        <span className="kn-quiet">{fullDate(data.updated)}</span>
                      </>
                    ),
                  },
                  ...(articleURL || pdf ? [{
                    icon: "link",
                    label: "Original",
                    value: articleURL
                      ? <a className="kn-link" href={articleURL} target="_blank" rel="noreferrer">Original article</a>
                      : <a className="kn-link" href={pdfUrl} target="_blank" rel="noreferrer">Open PDF</a>,
                  }] : []),
                ]}
              />
              {data.error ? <p className="kn-notice is-red" role="alert">{data.error}</p> : null}
              <div className="kn-prose">
                {pdf ? <iframe className="kn-pdf" src={pdfUrl} title={sourceName(path)} /> : reading ? (
                  <Markdown
                    text={text}
                    wikiLink={(target, written) => <a className="kg-wikilink" href={openHref(target)}>{written || target}</a>}
                  />
                ) : <pre className="kn-raw">{data.text}</pre>}
              </div>
              {positions.length > 1 || data.next ? (
                <div className="kn-acts">
                  {positions.length > 1 ? (
                    <Button variant="secondary" onClick={() => setPositions(positions.slice(0, -1))}>Previous section</Button>
                  ) : null}
                  {data.next ? (
                    <Button variant="secondary" onClick={() => setPositions([...positions, data.next || 0])}>Next section</Button>
                  ) : null}
                </div>
              ) : null}
            </article>
          )}
        </div>
        {data ? (
          <PhoneBar
            actions={[
              { icon: "folder", label: "Files", href: refHref({ kind: "files" }) },
              { icon: "list", label: "On this page", onClick: () => setSheet("outline") },
              { icon: "link", label: "Used in · " + citing.length, onClick: () => setSheet("links") },
            ]}
          />
        ) : null}
      </section>
      {data ? (
        <NoteSide
          sections={[
            ...(reading ? [section(() => setSheet(""))] : [{
              id: "outline",
              title: "On this page",
              body: <p className="kn-quiet">{markdown ? "Raw Markdown has no outline." : "This file has no headings."}</p>,
            }]),
            {
              id: "links",
              title: "Used in · " + citing.length,
              body: (
                <LinkRows
                  empty={data.status === "pending" ? "Lana has not compiled this source yet." : "No note cites this source yet."}
                  items={citing.map((page) => ({ key: page.path, href: pageHref(page.path), title: page.title, preview: true }))}
                />
              ),
            },
          ]}
        />
      ) : null}
    </>
  );
}

export function SourcesView() {
  const { library, addSource, defaultAgent } = useShell();
  const { data, error } = library.sources;
  const { ref, onScroll } = useScrollMemory(SOURCES.href, Boolean(data));
  const add = (
    <Button variant="primary" size="sm" icon="plus" disabled={!defaultAgent} onClick={addSource}>Add source</Button>
  );
  return (
    <section className="kn-view">
      <NoteBar crumbs={[{ label: SOURCES.label }]} back={{ label: "Notes", href: refHref({ kind: "files" }) }} actions={add} phoneActions={add} />
      <div ref={ref} onScroll={onScroll} className="kn-scroll" tabIndex={-1}>
        {!data && error ? (
          <NoteFailed title="Could not read your sources" text={error} onRetry={library.refresh} />
        ) : !data ? (
          <NoteLoading label="Loading sources…" />
        ) : data.length === 0 ? (
          <div className="kn-state">
            <EmptyState
              icon="bookmark"
              title="Save your first source"
              text={defaultAgent
                ? "Add a note, paste an article link or upload a document. Lana writes wiki notes from it."
                : "Configure a knowledge agent to compile new sources."}
            />
          </div>
        ) : (
          <div className="kn-column">
            <h1 className="kn-title">Sources</h1>
            <p className="kn-sub">The original notes, articles and files. Lana writes the wiki from them.</p>
            <ul className="kn-list" aria-label="Sources">
              {data.map((item) => (
                <li key={item.path}>
                  <a href={openHref(item.path)}>
                    <Ic name="file-text" size={16} />
                    <span className="kn-list-t">
                      <strong className="trunc">{sourceName(item.path)}</strong>
                      <span className="kn-quiet">
                        {sourceKind(item.path)} · <span className={item.status === "done" ? "" : "kn-warn"}>{statusText(item.status)}</span>
                      </span>
                    </span>
                    <span className="kn-quiet">{fullDate(item.updated)}</span>
                  </a>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </section>
  );
}
