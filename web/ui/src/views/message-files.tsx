import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { attachmentURL } from "../api/attachments";
import {
  fileFamily,
  fileMeta,
  fileTypeLabel,
  fileTypeName,
  formatBytes,
  type MessageFile,
} from "../lib/attachment-blocks";
import { Markdown } from "../lib/markdown";
import { Button, IconButton, Modal, Seg } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { ZoomImage } from "./zoom-image";
import { useSessionDevice } from "./session-device";

/* REQ-CHF-002..REQ-CHF-005: the files of an owner message. Files sit above the
   text bubble as cards; images stay thumbnails. A stored file's card opens a
   preview of the served file (API-ATT-003). */

/* UserAttachment is the renderable form of an attachment: a local object URL
   for a pending file, or a served URL for a stored one. */
export interface UserAttachment {
  key: string;
  name: string;
  /* The served URL (stored files and images) or an image's object URL. */
  src: string;
  alt: string;
  isImage: boolean;
  /* The workspace path of a stored file. */
  path?: string;
  /* The text block the agent got for a stored non-image file. */
  file?: MessageFile;
  /* The card's second line, e.g. "Markdown · 14 KB". */
  meta?: string;
  warn?: boolean;
}

/* More than this many files fold into "+N more". */
const FOLD_OVER = 6;
const FOLD_SHOW = 4;

export function FileTypeTile({
  name,
  mediaType = "",
  size = "md",
}: {
  name: string;
  mediaType?: string;
  size?: "md" | "lg";
}) {
  return (
    <span
      className={"ft-tile ft-" + fileFamily(name, mediaType) + (size === "lg" ? " ft-lg" : "")}
      aria-hidden="true"
    >
      {fileTypeLabel(name, mediaType)}
    </span>
  );
}

function FileCard({
  attachment,
  onOpen,
}: {
  attachment: UserAttachment;
  onOpen: (() => void) | null;
}) {
  const mediaType = attachment.file?.mediaType || "";
  const body = (
    <>
      <FileTypeTile name={attachment.name} mediaType={mediaType} />
      <span className="mf-card-text">
        <span className="mf-card-name" title={attachment.name}>
          {attachment.name}
        </span>
        {attachment.meta ? (
          <span className={"mf-card-meta" + (attachment.warn ? " is-warn" : "")}>
            {attachment.meta}
          </span>
        ) : null}
      </span>
    </>
  );
  if (!onOpen) {
    return <span className="mf-card">{body}</span>;
  }
  return (
    <button
      type="button"
      className="mf-card is-button"
      aria-label={"Open " + attachment.name}
      onClick={onOpen}
    >
      {body}
    </button>
  );
}

/* MessageFiles lays out the cards of one owner message, right aligned. */
export function MessageFiles({ attachments }: { attachments: UserAttachment[] }) {
  const [expanded, setExpanded] = useState(false);
  const [open, setOpen] = useState<number | null>(null);
  const images = attachments.filter((item) => item.isImage && item.src);
  const files = attachments.filter((item) => !(item.isImage && item.src));
  const folded = !expanded && files.length > FOLD_OVER;
  const shown = folded ? files.slice(0, FOLD_SHOW) : files;
  const hidden = files.slice(FOLD_SHOW);
  const previewable = files.filter((item) => item.src && item.file);
  const openFile = open === null ? null : previewable[open] || null;

  return (
    <div className="mf">
      {images.length > 0 ? (
        <div className="mf-images">
          {images.map((image) => (
            <a
              className="chat-attachment-image"
              key={image.key}
              href={image.src}
              target="_blank"
              rel="noopener noreferrer"
            >
              <img src={image.src} loading="lazy" alt={image.alt} />
            </a>
          ))}
        </div>
      ) : null}
      {files.length > 0 ? (
        <div className={"mf-files" + (files.length === 1 ? " is-single" : "")}>
          {shown.map((item) => {
            const index = previewable.indexOf(item);
            return (
              <FileCard
                key={item.key}
                attachment={item}
                onOpen={index >= 0 ? () => setOpen(index) : null}
              />
            );
          })}
          {folded ? (
            <button
              type="button"
              className="mf-more"
              onClick={() => setExpanded(true)}
            >
              <span className="mf-more-count">
                {"+ " + hidden.length + " more files"}
              </span>
              <span className="mf-more-names">
                {hidden.map((item) => item.name).join(", ")}
              </span>
            </button>
          ) : null}
        </div>
      ) : null}
      {openFile && open !== null ? (
        <FilePreview
          attachment={openFile}
          index={open}
          count={previewable.length}
          onMove={(next) => setOpen(next)}
          onClose={() => setOpen(null)}
        />
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Preview                                                            */
/* ------------------------------------------------------------------ */

type Loaded =
  | { state: "loading" }
  | { state: "ready"; text: string; bytes: number }
  | { state: "failed" };

type PreviewKind = "markdown" | "text" | "pdf" | "none";

function previewKind(file: MessageFile): PreviewKind {
  if (file.status !== "ok") {
    return file.mediaType === "application/pdf" ? "pdf" : "none";
  }
  if (file.pages > 0 || file.mediaType === "application/pdf") {
    return "pdf";
  }
  const name = file.name.toLowerCase();
  if (name.endsWith(".md") || name.endsWith(".markdown") || file.mediaType === "text/markdown") {
    return "markdown";
  }
  return "text";
}

function lineCount(text: string): number {
  if (!text) return 0;
  return text.split("\n").length;
}

/* useFileText fetches a text file through the session route. The block text
   the agent got stays the fallback when the request fails. */
function useFileText(src: string, enabled: boolean): Loaded {
  /* The result is kept with its URL, so moving to another file reads as
     loading until that file's request settles. */
  const [result, setResult] = useState<{ src: string; loaded: Loaded } | null>(null);
  useEffect(() => {
    if (!enabled) {
      return undefined;
    }
    let live = true;
    fetch(src, { credentials: "same-origin" })
      .then((response) => {
        if (!response.ok) {
          throw new Error("status " + response.status);
        }
        return response.blob();
      })
      .then((blob) => blob.text().then((text) => ({ text, bytes: blob.size })))
      .then((value) => {
        if (live) setResult({ src, loaded: { state: "ready", ...value } });
      })
      .catch(() => {
        if (live) setResult({ src, loaded: { state: "failed" } });
      });
    return () => {
      live = false;
    };
  }, [src, enabled]);
  return result && result.src === src ? result.loaded : { state: "loading" };
}

export function FilePreview({
  attachment,
  index,
  count,
  onMove,
  onClose,
  scope = "in this message",
}: {
  attachment: UserAttachment;
  index: number;
  count: number;
  onMove: (index: number) => void;
  onClose: () => void;
  /* Where the files come from, e.g. "in this message" or "in this reply". */
  scope?: string;
}) {
  const file = attachment.file as MessageFile;
  const kind = previewKind(file);
  const textual = kind === "markdown" || kind === "text";
  const loaded = useFileText(attachment.src, textual);
  /* View and "Copied" belong to one file; another file starts fresh. */
  const [viewState, setViewState] = useState({ key: "", view: "preview", copied: false });
  const own = viewState.key === attachment.key;
  const view = own ? viewState.view : "preview";
  const copied = own && viewState.copied;
  const setView = (next: "preview" | "source") =>
    setViewState({ key: attachment.key, view: next, copied });
  const setCopied = (next: boolean) =>
    setViewState({ key: attachment.key, view, copied: next });

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA")) {
        return;
      }
      if (event.key === "ArrowLeft" && index > 0) onMove(index - 1);
      if (event.key === "ArrowRight" && index < count - 1) onMove(index + 1);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [index, count, onMove]);

  const text = loaded.state === "ready" ? loaded.text : file.text;
  /* REQ-AGF-007: with no text to fall back on, a failed load means the file
     is gone from the workspace. */
  const missing = textual && loaded.state === "failed" && !file.text;
  const fallback = textual && loaded.state === "failed" && !missing;

  const metaParts: string[] = [];
  if (kind === "pdf" && file.pages > 0) {
    metaParts.push("PDF · " + file.pages + (file.pages === 1 ? " page" : " pages"));
  } else if (loaded.state === "ready") {
    metaParts.push(fileTypeName(file.name, file.mediaType) + " · " + formatBytes(loaded.bytes));
    metaParts.push(lineCount(loaded.text) + " lines");
  } else {
    metaParts.push(attachment.meta || fileMeta(file).text);
  }

  async function copyPath() {
    try {
      await navigator.clipboard.writeText(file.path);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  const canToggle = kind === "markdown";

  let body;
  if (missing) {
    body = (
      <div className="fp-empty">
        <p>This file was moved or deleted.</p>
        <p className="muted">It is no longer in the agent's workspace.</p>
      </div>
    );
  } else if (kind === "none") {
    body = (
      <div className="fp-empty">
        <p>
          {file.status === "error"
            ? "Lana could not read this file" + (file.note ? ": " + file.note + "." : ".")
            : "Lana saved this file but cannot show this type."}
        </p>
        <p className="muted">Download it to open it on this device.</p>
      </div>
    );
  } else if (kind === "pdf") {
    /* The dashboard forbids framing, so a PDF shows the text the agent read,
       page by page, and opens in its own tab. */
    body =
      file.status === "ok" && !file.text ? (
        <div className="fp-empty">
          <p>Open the PDF to read it.</p>
          <p className="muted">The dashboard does not show PDFs inside the page.</p>
        </div>
      ) : file.status === "scan" ? (
        <div className="fp-empty">
          <p>This PDF is a scan with no text layer, so the agent could not read it.</p>
          <p className="muted">Open it to look at the pages, or send photos of them instead.</p>
        </div>
      ) : (
        <PdfPages text={file.text} truncated={file.truncated} />
      );
  } else if (loaded.state === "loading" && !file.text) {
    body = <p className="muted">Loading…</p>;
  } else if (kind === "markdown" && view === "preview") {
    body = (
      <div className="fp-md">
        <Markdown text={text} />
      </div>
    );
  } else {
    body = <pre className="fp-source">{text}</pre>;
  }

  return (
    <Modal
      size="lg"
      className="file-preview"
      onClose={onClose}
      title={
        <span className="fp-title">
          <FileTypeTile name={file.name} mediaType={file.mediaType} size="lg" />
          <span className="fp-title-text">
            <span className="fp-name" title={file.name}>
              {file.name}
            </span>
            <span className="fp-meta">{metaParts.join(" · ")}</span>
          </span>
        </span>
      }
      footer={
        <>
          <span className="fp-count">
            {count > 1 ? "File " + (index + 1) + " of " + count + " " + scope : "1 file " + scope}
          </span>
          <span className="sp" />
          {count > 1 ? (
            <>
              <IconButton
                icon="chevron-left"
                size="sm"
                label="Previous file"
                disabled={index === 0}
                onClick={() => onMove(index - 1)}
              />
              <IconButton
                icon="chevron-right"
                size="sm"
                label="Next file"
                disabled={index >= count - 1}
                onClick={() => onMove(index + 1)}
              />
            </>
          ) : null}
        </>
      }
    >
      <div className="fp-bar">
        {canToggle ? (
          <Seg
            options={[
              { value: "preview", label: "Preview" },
              { value: "source", label: "Source" },
            ]}
            value={view}
            onChange={(value) => setView(value === "source" ? "source" : "preview")}
          />
        ) : (
          <span />
        )}
        <span className="fp-actions">
          {kind === "pdf" ? (
            <a
              className="btn btn-secondary btn-sm"
              href={attachment.src}
              target="_blank"
              rel="noopener noreferrer"
            >
              <Ic name="external-link" size={14} />
              Open PDF
            </a>
          ) : null}
          <Button size="sm" icon="copy" onClick={copyPath}>
            {copied ? "Copied" : "Copy path"}
          </Button>
          <a className="btn btn-secondary btn-sm" href={attachment.src} download={file.name}>
            <Ic name="download" size={14} />
            Download
          </a>
        </span>
      </div>
      {fallback ? (
        <p className="fp-note">
          The file could not be loaded, so this shows the text the agent read
          {file.truncated ? " (the first part only)." : "."}
        </p>
      ) : null}
      <div className="fp-body">{body}</div>
    </Modal>
  );
}

const PAGE_MARK = /^--- page (\d+) ---$/;

/* PdfPages splits the extracted text on the "--- page N ---" lines that
   internal/attach writes. */
function PdfPages({ text, truncated }: { text: string; truncated: boolean }) {
  const pages: { n: string; lines: string[] }[] = [];
  for (const line of text.split("\n")) {
    const mark = PAGE_MARK.exec(line);
    if (mark) {
      pages.push({ n: mark[1] ?? "", lines: [] });
    } else if (pages.length > 0) {
      pages[pages.length - 1]?.lines.push(line);
    } else {
      pages.push({ n: "", lines: [line] });
    }
  }
  return (
    <div className="fp-pages">
      {pages.map((page, index) => (
        <section className="fp-page" key={index}>
          {page.n ? <h4 className="fp-page-n">{"Page " + page.n}</h4> : null}
          <pre className="fp-source">{page.lines.join("\n").trim()}</pre>
        </section>
      ))}
      {truncated ? <p className="fp-note">The agent got the first part of this PDF only.</p> : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Long text                                                          */
/* ------------------------------------------------------------------ */

const FOLD_LINES = 12;
const FOLD_CHARS = 1200;

/* REQ-CHF-006: an owner text over 12 lines folds with a fade. */
export function FoldText({ text, children }: { text: string; children?: React.ReactNode }) {
  const [open, setOpen] = useState(false);
  const lines = lineCount(text);
  const long = lines > FOLD_LINES || text.length > FOLD_CHARS;
  if (!long) {
    return <span className="chat-bubble-text">{children ?? text}</span>;
  }
  return (
    <>
      <span className={"chat-bubble-text" + (open ? "" : " is-folded")}>{children ?? text}</span>
      <button
        type="button"
        className="chat-bubble-more"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {open ? "Show less" : "Show more · " + lines + (lines === 1 ? " line" : " lines")}
      </button>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Files from an agent (spec 50)                                      */
/* ------------------------------------------------------------------ */

export interface SentFile {
  key: string;
  path: string;
  name: string;
  mediaType: string;
  size: number;
  caption: string;
  at: number;
}

const VIEWABLE_IMAGES = new Set(["image/jpeg", "image/png", "image/webp", "image/gif"]);

function isViewableImage(file: SentFile): boolean {
  return VIEWABLE_IMAGES.has(file.mediaType) || fileFamily(file.name, file.mediaType) === "image";
}

function sentTime(at: number): string {
  if (!at) return "";
  const ms = at > 1e12 ? at : at * 1000;
  return new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function sentAttachment(
  sessionId: string,
  file: SentFile,
  device?: string
): UserAttachment {
  return {
    key: file.key,
    name: file.name,
    src: device ? attachmentURL(sessionId, file.path, device) : attachmentURL(sessionId, file.path),
    alt: file.caption || file.name,
    isImage: false,
    path: file.path,
    file: {
      path: file.path,
      name: file.name,
      mediaType: file.mediaType,
      pages: 0,
      text: "",
      truncated: false,
      status: "ok",
      note: "",
    },
    meta:
      fileTypeName(file.name, file.mediaType) +
      (file.size > 0 ? " · " + formatBytes(file.size) : ""),
  };
}

function AgentImage({ src, image, onOpen }: { src: string; image: SentFile; onOpen: () => void }) {
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  return (
    <button
      type="button"
      className={"af-img" + (failed ? " is-failed" : "")}
      aria-label={(failed ? "Retry loading " : "View ") + image.name}
      title={image.caption || image.name}
      onClick={failed ? () => {
        setAttempt((n) => n + 1);
        setFailed(false);
      } : onOpen}
    >
      {failed ? (
        <span>Could not load {image.name}. <strong>Retry</strong></span>
      ) : (
        <img
          src={attempt ? src + "?retry=" + attempt : src}
          loading="lazy"
          alt={image.caption || image.name}
          onError={() => setFailed(true)}
        />
      )}
    </button>
  );
}

/* AgentFiles shows the files of one agent turn under its reply: images as a
   grid, other files as cards with a download button (REQ-AGF-005). */
export function AgentFiles({
  sessionId,
  files,
  sender,
}: {
  sessionId: string;
  files: SentFile[];
  sender: string;
}) {
  const device = useSessionDevice();
  const [openFile, setOpenFile] = useState<number | null>(null);
  const [openImage, setOpenImage] = useState<number | null>(null);
  const images = files.filter(isViewableImage);
  const others = files.filter((file) => !isViewableImage(file));
  const cards = others.map((file) =>
    device ? sentAttachment(sessionId, file, device) : sentAttachment(sessionId, file)
  );
  const current = openFile === null ? null : cards[openFile] || null;

  return (
    <div className="af">
      {images.length > 0 ? (
        <div className={"af-grid" + (images.length === 1 ? " is-single" : "")}>
          {images.map((image, index) => (
            <AgentImage
              key={sessionId + ":" + image.key}
              src={device ? attachmentURL(sessionId, image.path, device) : attachmentURL(sessionId, image.path)}
              image={image}
              onOpen={() => setOpenImage(index)}
            />
          ))}
        </div>
      ) : null}
      {cards.length > 0 ? (
        <div className="af-files">
          {cards.map((card, index) => (
            <div className="mf-card is-agent" key={card.key} title={others[index]?.caption || undefined}>
              <button
                type="button"
                className="mf-card-open"
                aria-label={"Open " + card.name}
                onClick={() => setOpenFile(index)}
              >
                <FileTypeTile name={card.name} mediaType={card.file?.mediaType || ""} />
                <span className="mf-card-text">
                  <span className="mf-card-name">{card.name}</span>
                  <span className="mf-card-meta">{card.meta}</span>
                </span>
              </button>
              <a
                className="mf-card-download"
                href={card.src}
                download={card.name}
                aria-label={"Download " + card.name}
              >
                <Ic name="download" size={14} />
              </a>
            </div>
          ))}
        </div>
      ) : null}
      {current && openFile !== null ? (
        <FilePreview
          attachment={current}
          index={openFile}
          count={cards.length}
          onMove={setOpenFile}
          onClose={() => setOpenFile(null)}
          scope="in this reply"
        />
      ) : null}
      {openImage !== null && images[openImage] ? (
        <ImageViewer
          sessionId={sessionId}
          images={images}
          index={openImage}
          sender={sender}
          onMove={setOpenImage}
          onClose={() => setOpenImage(null)}
        />
      ) : null}
    </div>
  );
}

/* ImageViewer is the full-screen image view of REQ-AGF-005. */
export function ImageViewer({
  gallery,
  sessionId,
  images,
  index,
  sender,
  onMove,
  onClose,
}: {
  sessionId: string;
  images: SentFile[];
  gallery?: {
    meta: string;
    actions: React.ReactNode;
    body?: React.ReactNode;
    thumbnail: (index: number) => React.ReactNode;
  };
  index: number;
  sender: string;
  onMove: (index: number) => void;
  onClose: () => void;
}) {
  const device = useSessionDevice();
  const image = images[index] as SentFile;
  const capture = Boolean(gallery);
  const src = gallery ? image.path : device
    ? attachmentURL(sessionId, image.path, device)
    : attachmentURL(sessionId, image.path);
  const [dims, setDims] = useState<{ key: string; text: string }>({ key: "", text: "" });
  const closeRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    const previous = document.activeElement;
    closeRef.current?.focus({ preventScroll: true });
    return () => {
      if (previous instanceof HTMLElement) previous.focus({ preventScroll: true });
    };
  }, []);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        if (capture) event.stopPropagation();
        onClose();
      } else if (event.target instanceof HTMLVideoElement) {
        return;
      } else if (event.key === "ArrowLeft" && index > 0) {
        onMove(index - 1);
      } else if (event.key === "ArrowRight" && index < images.length - 1) {
        onMove(index + 1);
      }
    };
    document.addEventListener("keydown", onKey, capture);
    return () => document.removeEventListener("keydown", onKey, capture);
  }, [index, images.length, onMove, onClose, capture]);

  const meta = [
    fileTypeLabel(image.name, image.mediaType),
    dims.key === image.key ? dims.text : "",
    image.size > 0 ? formatBytes(image.size) : "",
    ["sent by " + sender, sentTime(image.at)].filter(Boolean).join(" "),
  ].filter(Boolean);

  return createPortal(
    <>
    {gallery && <div className="proof-scrim" onMouseDown={onClose} />}
    <div
      className={gallery ? "iv proof-gallery" : "iv"}
      role="dialog"
      aria-modal="true"
      aria-label={image.name}
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <div className="iv-bar">
        {gallery && <span className="proof-index">{index + 1} of {images.length}</span>}
        <div className="iv-title">
          <span className="iv-name">{image.name}</span>
          <span className="iv-meta">{gallery?.meta ?? meta.join(" · ")}</span>
        </div>
        <div className="iv-actions">
          {gallery ? gallery.actions : <>
          <a className="iv-btn iv-btn-text" href={src} target="_blank" rel="noopener noreferrer">
            Open original
          </a>
          <a className="iv-btn iv-btn-text" href={src} download={image.name} aria-label={"Download " + image.name}>
            <Ic name="download" size={16} />
            <span className="iv-btn-label">Download</span>
          </a>
          </>}
          <button ref={closeRef} type="button" className="iv-btn iv-close" aria-label="Close" onClick={onClose}>
            <Ic name="x" size={20} />
          </button>
        </div>
      </div>
      <div
        className="iv-stage"
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) onClose();
        }}
      >
        {images.length > 1 ? (
          <button
            type="button"
            className="iv-nav iv-prev"
            aria-label={gallery ? "Previous proof" : "Previous image"}
            disabled={index === 0}
            onClick={() => onMove(index - 1)}
          >
            <Ic name="chevron-left" size={20} />
          </button>
        ) : null}
        {gallery?.body ?? <ZoomImage
          key={image.key}
          src={src}
          alt={image.caption || image.name}
          imgClassName="iv-img"
          keys
          onBackdrop={onClose}
          onLoad={(img) => setDims({ key: image.key, text: img.naturalWidth + " × " + img.naturalHeight })}
        />}
        {images.length > 1 ? (
          <button
            type="button"
            className="iv-nav iv-next"
            aria-label={gallery ? "Next proof" : "Next image"}
            disabled={index >= images.length - 1}
            onClick={() => onMove(index + 1)}
          >
            <Ic name="chevron-right" size={20} />
          </button>
        ) : null}
      </div>
      {image.caption ? <p className="iv-caption">{image.caption}</p> : null}
      {images.length > 1 ? (
        <div className="iv-strip">
          {images.map((thumb, at) => (
            <button
              type="button"
              key={thumb.key}
              className={"iv-thumb" + (at === index ? " is-on" : "")}
              aria-label={(gallery ? "Proof " : "Image ") + (at + 1) + " of " + images.length}
              aria-current={at === index ? "true" : undefined}
              onClick={() => onMove(at)}
            >
              {gallery ? gallery.thumbnail(at) : <img
                src={device ? attachmentURL(sessionId, thumb.path, device) : attachmentURL(sessionId, thumb.path)}
                alt=""
                loading="lazy"
              />}
            </button>
          ))}
        </div>
      ) : null}
      <p className="iv-hint">
        {(index + 1) + " of " + images.length + (images.length > 1 ? " · ← → to move" : "") + " · pinch or ⌘ scroll to zoom · Esc to close"}
      </p>
    </div>
    </>,
    document.body
  );
}
