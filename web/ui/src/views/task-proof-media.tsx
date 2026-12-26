import { useEffect, useState } from "react";
import { evidenceURL, type Evidence, type EvidenceKind, type Task, type TaskScope } from "../api/orchestration";
import { formatBytes } from "../lib/attachment-blocks";
import { FileIcon } from "../ui/file-icon";
import { Badge } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { PdfPreview } from "./file-preview-body";
import { ImageViewer } from "./message-files";
import { clockOf, summaryText } from "./task-model";
import { ProofChanges } from "./task-proof-changes";

interface Context {
  task: Task;
  scope: TaskScope;
  labelOf: (name: string) => string;
}

const KIND_ORDER: Record<EvidenceKind, number> = {
  image: 0,
  video: 1,
  text: 2,
  file: 3,
  link: 4,
};

export function isChanges(item: Evidence): boolean {
  return item.origin === "runtime" && item.title === "Candidate diff";
}

export function changesSummary(excerpt = ""): string {
  const match = excerpt.match(
    /^\s*(\d+)\s+files?\s+changed(?:,\s*(\d+)\s+insertions?\(\+\))?(?:,\s*(\d+)\s+deletions?\(-\))?\s*$/m,
  );
  if (!match) return "";
  const files = Number(match[1]);
  const ins = match[2] ? Number(match[2]) : 0;
  const del = match[3] ? Number(match[3]) : 0;
  return `${files} ${files === 1 ? "file" : "files"} changed, +${ins} -${del}`;
}

export function proofTitle(item: Evidence): string {
  return isChanges(item) ? "Changes" : item.title || item.kind;
}

export function sortProof(items: Evidence[]): Evidence[] {
  return [...items].sort((a, b) => {
    const rankA = isChanges(a) ? 5 : KIND_ORDER[a.kind];
    const rankB = isChanges(b) ? 5 : KIND_ORDER[b.kind];
    return rankA - rankB;
  });
}

export function credit(item: Evidence, labelOf: Context["labelOf"]) {
  const by = item.origin === "runtime" ? "Recorded by Lana"
    : item.origin === "owner" && !item.producer ? "Provided by you"
    : item.producer ? "Provided by " + labelOf(item.producer) : "";
  return [by, clockOf(item.created_at ?? "")].filter(Boolean).join(", ");
}

function Download({ url, title }: { url: string; title: string }) {
  return <a className="proof-download" href={url + "?download=1"} download={title}
    aria-label={"Download " + title} data-tip="Download"><Ic name="download" size={15} /></a>;
}

function Thumbnail({ item, url, small = false }: { item: Evidence; url: string; small?: boolean }) {
  const [state, setState] = useState("loading");
  if (isChanges(item)) {
    const counts = small ? changesSummary(item.excerpt).split(", ")[1] : "";
    return counts ? <span className="proof-thumb-changes"><Ic name="file-text" size={14} />{counts}</span>
      : <Ic name="file-text" size={small ? 16 : 18} />;
  }
  if (item.kind === "text") return <span className="proof-code">{summaryText(item.excerpt ?? "")}</span>;
  if (item.kind === "file") return <FileIcon name={item.title || "File"} size={20} />;
  if (item.kind === "link") return <Ic name="external-link" size={17} />;
  if (state === "failed") return <span>Unavailable</span>;
  const ready = () => setState("ready");
  const failed = () => setState("failed");
  return <>
    {state === "loading" && !small && <span className="proof-loading" role="status">Loading…</span>}
    {item.kind === "video" ? <>
      <video src={url} preload="metadata" muted playsInline onLoadedMetadata={ready} onError={failed} />
      {(state !== "loading" || small) && <span className="proof-play"><Ic name="play" size={15} /></span>}
    </> : <img src={url} loading="lazy" alt="" onLoad={ready} onError={failed} />}
  </>;
}

function Player({ url, title }: { url: string; title: string }) {
  const [failed, setFailed] = useState(false);
  return failed ? <span role="status">This video is unavailable or cannot play here.</span>
    : <video controls playsInline preload="metadata" aria-label={title} src={url} onError={() => setFailed(true)} />;
}

function Content({ item, url }: { item: Evidence; url: string }) {
  const [text, setText] = useState<string>();
  const [error, setError] = useState("");
  const title = proofTitle(item);
  const pdf = item.kind === "file" && item.media_type === "application/pdf";
  useEffect(() => {
    if (pdf || (item.kind !== "text" && item.kind !== "file")) return;
    const controller = new AbortController();
    async function load() {
      try {
        const response = await fetch(url, {
          signal: controller.signal,
          headers: item.kind === "file" ? { Range: "bytes=0-0" } : undefined,
        });
        if (!response.ok) {
          setError([404, 410].includes(response.status) ? "This proof is no longer available." : "Could not load proof.");
          return;
        }
        if (item.kind === "text") setText(await response.text());
        else {
          await response.body?.cancel();
          setText("");
        }
      } catch {
        if (!controller.signal.aborted) setError("Could not load proof.");
      }
    }
    void load();
    return () => controller.abort();
  }, [item.kind, pdf, url]);
  if (item.kind === "video") return <Player url={url} title={title} />;
  if (pdf) return <PdfPreview data={{ kind: "pdf", name: title, size: item.size ?? 0, url, raw_url: url,
    path: "", dir: "", line: 0, col: 0 }} />;
  if (error) return <span role="alert">{error}</span>;
  if (item.kind !== "link" && text === undefined) return <span role="status">Loading…</span>;
  if (isChanges(item)) return <ProofChanges text={text ?? ""} />;
  if (item.kind === "text") return <pre className="proof-full" tabIndex={0}>{summaryText(text ?? "")}</pre>;
  return url ? <a href={url} target="_blank" rel="noopener noreferrer" className="proof-open">
    <Ic name="external-link" size={16} />Open {title}
  </a> : <span>Link unavailable</span>;
}

export function ProofMedia({ scope, task, item, labelOf, compact, inlineHeader, stepAssignee, open }: Context & {
  item: Evidence; compact: boolean; inlineHeader?: boolean; stepAssignee?: string; open: () => void;
}) {
  const url = evidenceURL(scope, task.id, item);
  const title = proofTitle(item);
  const changes = isChanges(item);
  if (changes) {
    const summary = changesSummary(item.excerpt);
    if (!compact) {
      return <button type="button" className="proof-item is-row is-changes" aria-label={"Open " + title} onClick={open}>
        <span className="proof-tile" aria-hidden="true"><Ic name="file-text" size={18} /></span>
        <span className="proof-info">
          <span className="proof-title">{title}</span>
          {summary && <small>{summary}</small>}
        </span>
      </button>;
    }
    return <div className="proof-item">
      <button type="button" className="proof-tile" aria-label={"Open " + title} onClick={open}>
        <Thumbnail item={item} url={url} />
      </button>
      <div className="proof-info">
        <button type="button" className="proof-title" onClick={open}>{title}</button>
        {summary && <small>{summary}</small>}
      </div>
    </div>;
  }
  if (!compact && item.kind === "text") {
    const meta = credit(item, labelOf);
    return <div className="proof-item is-text">
      {!inlineHeader && <div className="proof-text-head">
        <button type="button" className="proof-title" onClick={open}>{title}</button>
        {meta && <span className="proof-credit">{meta}</span>}
        <button type="button" className="proof-more" onClick={open}>Show all</button>
      </div>}
      <button type="button" className="proof-tile" aria-label={"Open " + title} onClick={open}>
        <Thumbnail item={item} url={url} />
      </button>
    </div>;
  }
  const row = !compact && (item.kind === "file" || item.kind === "link");
  const sameAgent = !compact && !!stepAssignee && item.origin === "agent" && (!item.producer || item.producer === stepAssignee);
  const sub = (item.kind === "image" || item.kind === "video") && sameAgent
    ? clockOf(item.created_at ?? "")
    : credit(item, labelOf) + (item.kind === "file" && item.size ? " · " + formatBytes(item.size) : "");
  return <div className={"proof-item" + (row ? " is-row" : "")}>
    {item.kind === "link" ? url ?
      <a className="proof-tile" href={url} target="_blank" rel="noopener noreferrer" aria-label={"Open " + title}>
        <Ic name="external-link" size={17} />
      </a> : <span>Link unavailable</span>
    : item.kind === "video" && !compact ? <div className="proof-tile"><Player url={url} title={title} /></div>
    : <button type="button" className="proof-tile" aria-label={"Open " + title} onClick={open}>
        <Thumbnail item={item} url={url} />
      </button>}
    <div className="proof-info">
      {item.kind === "link" ? <b>{title}</b> :
        <button type="button" className="proof-title" onClick={open}>{title}</button>}
      {sub && <small>{sub}</small>}
    </div>
    {item.kind === "file" && <Download url={url} title={title} />}
  </div>;
}

function kindIcon(item: Evidence, title: string) {
  if (isChanges(item)) return <Ic name="file-text" size={15} />;
  if (item.kind === "file") return <FileIcon name={title} size={15} />;
  if (item.kind === "image") return <Ic name="image" size={15} />;
  if (item.kind === "video") return <Ic name="video" size={15} />;
  if (item.kind === "link") return <Ic name="external-link" size={15} />;
  return <Ic name="square-terminal" size={15} />;
}

export function EarlierVersions({ scope, task, items, open, onToggle, onOpen }: {
  scope: TaskScope; task: Task; items: Evidence[]; open: boolean; onToggle: () => void; onOpen: (id: string) => void;
}) {
  return <div className="proof-earlier">
    <button type="button" className="proof-earlier-toggle" aria-expanded={open} onClick={onToggle}>
      <Ic name={open ? "chevron-down" : "chevron-right"} size={14} />
      <span>Earlier versions ({items.length})</span>
    </button>
    {open && <div className="proof-earlier-list">
      {items.map((item) => {
        const title = proofTitle(item);
        const url = evidenceURL(scope, task.id, item);
        const detail = isChanges(item) ? changesSummary(item.excerpt) : clockOf(item.created_at ?? "");
        const body = <>
          <span className="proof-earlier-icon" aria-hidden="true">{kindIcon(item, title)}</span>
          <span className="proof-earlier-title">{title}</span>
          {detail && <span className="proof-earlier-meta">{detail}</span>}
          <Badge tone="amber">Outdated</Badge>
        </>;
        if (item.kind === "link") {
          return url ? (
            <a key={item.id} className="proof-earlier-row" href={url} target="_blank" rel="noopener noreferrer"
              aria-label={"Open " + title}>{body}</a>
          ) : <div key={item.id} className="proof-earlier-row">{body}</div>;
        }
        return <button key={item.id} type="button" className="proof-earlier-row"
          aria-label={"Open " + title} onClick={() => onOpen(item.id)}>{body}</button>;
      })}
    </div>}
  </div>;
}

export function ProofViewer({ scope, task, media, index, labelOf, move }: Context & {
  media: Evidence[]; index: number; move: (at: number) => void;
}) {
  useEffect(() => {
    const dialog = document.querySelector(".proof-gallery");
    dialog?.querySelector(".iv-thumb.is-on")?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    const wrapFocus = (event: KeyboardEvent) => {
      if (event.key !== "Tab") return;
      const controls = dialog?.querySelectorAll<HTMLElement>("button:enabled, a[href], video[controls], [tabindex='0']");
      const first = controls?.[0];
      const last = controls?.[controls.length - 1];
      if (event.shiftKey && first === document.activeElement) {
        event.preventDefault();
        last?.focus();
      } else if (!event.shiftKey && last === document.activeElement) {
        event.preventDefault();
        first?.focus();
      }
    };
    document.addEventListener("keydown", wrapFocus);
    return () => document.removeEventListener("keydown", wrapFocus);
  }, [index]);
  const item = media[index]!;
  const title = proofTitle(item);
  const url = evidenceURL(scope, task.id, item);
  const step = task.plan.nodes.find((n) => n.id === item.node_id);
  const images = media.map((entry) => ({
    key: entry.id, path: evidenceURL(scope, task.id, entry), name: proofTitle(entry),
    mediaType: entry.media_type ?? "", size: entry.size ?? 0, caption: "", at: 0,
  }));
  return <ImageViewer sessionId="" sender="" images={images} index={index} onMove={move} onClose={() => move(-1)}
    gallery={{
      meta: [step?.title, credit(item, labelOf)].filter(Boolean).join(". "),
      actions: <>
        {item.status === "valid" && <Badge tone="green">Matches the current changes</Badge>}
        {item.status === "outdated" && <Badge tone="amber">Outdated</Badge>}
        {item.kind !== "link" && <Download url={url} title={title} />}
      </>,
      body: item.kind === "image" ? undefined : <Content key={item.id} item={item} url={url} />,
      thumbnail: (at) => <Thumbnail item={media[at]!} url={images[at]!.path} small />,
    }} />;
}
