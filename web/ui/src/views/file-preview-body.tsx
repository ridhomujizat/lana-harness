import { useEffect, useId, useState, type ReactNode } from "react";

import { openDesktopFile, type WorkbenchPreview } from "../api/workbench";
import { themedUrl, usePageTheme } from "../app/theme";
import { parseDocx, type DocxBlock, type DocxDocument, type DocxRun } from "../lib/docx-preview";
import { parsePptx, type PptxBlock, type PptxDeck, type PptxParagraph, type PptxRun } from "../lib/pptx-preview";
import { indexToColLetters, parseXlsx, type XlsxWorkbook } from "../lib/xlsx-preview";
import { FileIcon } from "../ui/file-icon";
import { Ic } from "../ui/icons";
import { humanSize } from "./workbench-preview";
import { FigcraftView } from "./workbench-figcraft";
import { isFigcraftPath } from "./workbench-figcraft-model";
import { ZoomImage, ZoomOverlay } from "./zoom-image";

/* Unified rich file preview shared by Project Files, Workbench Files, and the
   terminal link preview panel. Supports images (with transparency checkerboard
   and zoom/pan), PDFs (via same-origin Blob URL so CSP sandbox does not block
   native PDF viewers), Word (.docx rendered safely as structured HTML), audio,
   video, fonts (live specimen), HTML/Markdown iframes, and a polished binary
   fallback with Download / Open actions. */

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "bmp", "avif", "heic", "tiff"]);
const AUDIO_EXTS = new Set(["mp3", "wav", "ogg", "m4a", "flac", "aac"]);
const VIDEO_EXTS = new Set(["mp4", "mov", "webm", "m4v", "ogv", "mkv", "avi", "3gp"]);
const FONT_EXTS = new Set(["woff", "woff2", "ttf", "otf"]);
const DOCX_EXTS = new Set(["docx"]);
const LEGACY_DOC_EXTS = new Set(["doc", "rtf"]);
const XLSX_EXTS = new Set(["xlsx", "xlsm"]);
const LEGACY_XLS_EXTS = new Set(["xls"]);
const PPTX_EXTS = new Set(["pptx", "pptm"]);
const LEGACY_PPT_EXTS = new Set(["ppt"]);

function extOf(name: string): string {
  const dot = name.lastIndexOf(".");
  return dot >= 0 ? name.slice(dot + 1).toLowerCase() : "";
}

type PreviewMode =
  | "figcraft"
  | "image"
  | "pdf"
  | "docx"
  | "legacy-doc"
  | "xlsx"
  | "legacy-xls"
  | "pptx"
  | "legacy-ppt"
  | "audio"
  | "video"
  | "font"
  | "iframe"
  | "binary";

export function previewModeOf(data: Pick<WorkbenchPreview, "name" | "kind">): PreviewMode {
  if (isFigcraftPath(data.name)) return "figcraft";
  const ext = extOf(data.name);
  if (data.kind === "image" || IMAGE_EXTS.has(ext)) return "image";
  if (data.kind === "pdf" || ext === "pdf") return "pdf";
  if (DOCX_EXTS.has(ext)) return "docx";
  if (LEGACY_DOC_EXTS.has(ext)) return "legacy-doc";
  if (XLSX_EXTS.has(ext)) return "xlsx";
  if (LEGACY_XLS_EXTS.has(ext)) return "legacy-xls";
  if (PPTX_EXTS.has(ext)) return "pptx";
  if (LEGACY_PPT_EXTS.has(ext)) return "legacy-ppt";
  if (AUDIO_EXTS.has(ext)) return "audio";
  if (VIDEO_EXTS.has(ext)) return "video";
  if (FONT_EXTS.has(ext)) return "font";
  if (data.kind === "html" || data.kind === "markdown") return "iframe";
  return "binary";
}

export function DesktopOpenButtons({
  path,
  phone,
  compact,
}: {
  path: string;
  phone?: boolean;
  compact?: boolean;
}) {
  const [busy, setBusy] = useState<"" | "open" | "reveal">("");
  const [notice, setNotice] = useState("");
  if (phone || !path) return null;

  const run = (mode: "open" | "reveal") => {
    if (busy) return;
    setBusy(mode);
    setNotice("");
    openDesktopFile(path, mode)
      .catch((err: unknown) => {
        setNotice(err instanceof Error ? err.message : "Failed");
      })
      .finally(() => {
        setBusy("");
      });
  };

  if (compact) {
    return (
      <>
        <button
          type="button"
          className="wbg-icon-btn"
          aria-label="Open with default app"
          data-tip="Open with default app"
          disabled={!!busy}
          onClick={() => run("open")}
        >
          <Ic name="app-window" size={14} />
        </button>
        <button
          type="button"
          className="wbg-icon-btn"
          aria-label="Reveal in Finder"
          data-tip="Reveal in Finder"
          disabled={!!busy}
          onClick={() => run("reveal")}
        >
          <Ic name="folder-open" size={14} />
        </button>
      </>
    );
  }
  return (
    <>
      <button
        type="button"
        className="fp-action"
        title={notice || "Open with default app"}
        disabled={!!busy}
        onClick={() => run("open")}
      >
        <Ic name="app-window" size={13} /> Open app
      </button>
      <button
        type="button"
        className="fp-action"
        title={notice || "Reveal in Finder"}
        disabled={!!busy}
        onClick={() => run("reveal")}
      >
        <Ic name="folder-open" size={13} /> Finder
      </button>
    </>
  );
}

function ImagePreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const [dims, setDims] = useState("");
  const detail = [dims, humanSize(data.size)].filter(Boolean).join(" · ");
  const isIconLike = /\.(png|svg|ico|webp|gif)$/i.test(data.name);
  return (
    <div className="fp-doc-wrap">
      {!phone && data.path ? (
        <div className="fp-pdf-bar">
          <span className="fp-pdf-meta">
            <FileIcon name={data.name} size={14} />
            <span>{[dims, humanSize(data.size)].filter(Boolean).join(" · ")}</span>
          </span>
          <div className="fp-pdf-actions">
            <DesktopOpenButtons path={data.path} phone={phone} />
            <a className="fp-action" href={data.raw_url} download={data.name}>
              <Ic name="download" size={13} /> Download
            </a>
          </div>
        </div>
      ) : null}
      <div className={"wbg-image fp-image" + (isIconLike ? " is-checker" : "")}>
        <ZoomImage
          key={data.raw_url}
          src={data.raw_url}
          alt={data.name}
          onLoad={(img) => setDims(img.naturalWidth + " × " + img.naturalHeight)}
          onExpand={() => setExpanded(true)}
        />
        {expanded ? <ZoomOverlay src={data.raw_url} name={data.name} detail={detail} onClose={() => setExpanded(false)} /> : null}
      </div>
    </div>
  );
}

function PdfPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    let created: string | null = null;
    setBlobUrl(null);
    setError("");
    fetch(data.raw_url)
      .then((res) => {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.blob();
      })
      .then((blob) => {
        if (!active) return;
        const typed = blob.type === "application/pdf" ? blob : new Blob([blob], { type: "application/pdf" });
        created = URL.createObjectURL(typed);
        setBlobUrl(created);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setError(err instanceof Error ? err.message : "Could not load PDF.");
      });
    return () => {
      active = false;
      if (created) URL.revokeObjectURL(created);
    };
  }, [data.raw_url]);

  if (error) {
    return (
      <FallbackCard
        data={data}
        note={"Could not render PDF inline (" + error + ")."}
      />
    );
  }
  if (!blobUrl) {
    return (
      <div className="fp-state">
        <span>Loading PDF…</span>
      </div>
    );
  }
  return (
    <div className="fp-pdf">
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>PDF · {humanSize(data.size)}</span>
        </span>
        <div className="fp-pdf-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={blobUrl} target="_blank" rel="noopener noreferrer">
            <Ic name="external-link" size={13} /> Open
          </a>
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
      <iframe className="fp-pdf-frame" src={blobUrl} title={data.name} />
    </div>
  );
}

function renderDocxRuns(runs: DocxRun[]): ReactNode {
  return runs.map((run, idx) => {
    if (run.br) return <br key={idx} />;
    let node: ReactNode = run.text;
    if (run.code) node = <code>{node}</code>;
    if (run.bold) node = <strong>{node}</strong>;
    if (run.italic) node = <em>{node}</em>;
    if (run.underline) node = <u>{node}</u>;
    if (run.strike) node = <s>{node}</s>;
    if (run.href) {
      node = (
        <a key={idx} href={run.href} target="_blank" rel="noopener noreferrer">
          {node}
        </a>
      );
      return node;
    }
    return <span key={idx}>{node}</span>;
  });
}

function renderDocxBlocks(blocks: DocxBlock[]): ReactNode[] {
  const out: ReactNode[] = [];
  let i = 0;
  while (i < blocks.length) {
    const b = blocks[i];
    if (!b) {
      i++;
      continue;
    }
    if (b.kind === "heading") {
      const tag = Math.min(4, Math.max(1, b.level));
      const content = renderDocxRuns(b.runs);
      if (tag === 1) out.push(<h1 key={i}>{content}</h1>);
      else if (tag === 2) out.push(<h2 key={i}>{content}</h2>);
      else if (tag === 3) out.push(<h3 key={i}>{content}</h3>);
      else out.push(<h4 key={i}>{content}</h4>);
      i++;
      continue;
    }
    if (b.kind === "paragraph" && b.list) {
      const listType = b.list;
      const items: ReactNode[] = [];
      const startIdx = i;
      while (i < blocks.length) {
        const cur = blocks[i];
        if (!cur || cur.kind !== "paragraph" || cur.list !== listType) break;
        items.push(
          <li key={i} style={cur.indent ? { marginLeft: cur.indent * 18 } : undefined}>
            {renderDocxRuns(cur.runs)}
          </li>
        );
        i++;
      }
      out.push(listType === "number" ? <ol key={startIdx}>{items}</ol> : <ul key={startIdx}>{items}</ul>);
      continue;
    }
    if (b.kind === "table") {
      out.push(
        <div key={i} className="fp-doc-table-wrap">
          <table className="fp-doc-table">
            <tbody>
              {b.rows.map((row, ri) => (
                <tr key={ri}>
                  {row.map((cell, ci) =>
                    ri === 0 ? <th key={ci}>{renderDocxRuns(cell)}</th> : <td key={ci}>{renderDocxRuns(cell)}</td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
      i++;
      continue;
    }
    out.push(<p key={i}>{renderDocxRuns(b.runs)}</p>);
    i++;
  }
  return out;
}

function DocxPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [doc, setDoc] = useState<DocxDocument | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    setDoc(null);
    setError("");
    fetch(data.raw_url)
      .then((res) => {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.arrayBuffer();
      })
      .then((buf) => parseDocx(buf))
      .then((parsed) => {
        if (active) setDoc(parsed);
      })
      .catch((err: unknown) => {
        if (active) setError(err instanceof Error ? err.message : "Could not read document.");
      });
    return () => {
      active = false;
    };
  }, [data.raw_url]);

  if (error) {
    return <FallbackCard data={data} note={"Could not preview this Word document (" + error + ")."} />;
  }
  if (!doc) {
    return (
      <div className="fp-state">
        <span>Reading document…</span>
      </div>
    );
  }
  return (
    <div className="fp-doc-wrap">
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>Word document · {humanSize(data.size)}</span>
        </span>
        <div className="fp-pdf-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
      <div className="fp-doc-scroll">
        <article className="fp-doc-sheet">
          {doc.blocks.length ? renderDocxBlocks(doc.blocks) : <p className="fp-doc-empty">This document appears empty.</p>}
        </article>
      </div>
    </div>
  );
}

function XlsxPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [wb, setWb] = useState<XlsxWorkbook | null>(null);
  const [sheetIdx, setSheetIdx] = useState(0);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    setWb(null);
    setSheetIdx(0);
    setError("");
    fetch(data.raw_url)
      .then((res) => {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.arrayBuffer();
      })
      .then((buf) => parseXlsx(buf))
      .then((parsed) => {
        if (active) setWb(parsed);
      })
      .catch((err: unknown) => {
        if (active) setError(err instanceof Error ? err.message : "Could not read workbook.");
      });
    return () => {
      active = false;
    };
  }, [data.raw_url]);

  if (error) {
    return <FallbackCard data={data} note={"Could not preview this Excel workbook (" + error + ")."} />;
  }
  if (!wb) {
    return (
      <div className="fp-state">
        <span>Reading spreadsheet…</span>
      </div>
    );
  }
  const sheet = wb.sheets[Math.min(sheetIdx, wb.sheets.length - 1)]!;
  const colCount = sheet.rows.reduce((max, r) => Math.max(max, r.length), 0);

  return (
    <div className="fp-doc-wrap">
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>
            Excel · {sheet.totalRows} rows × {sheet.totalCols} cols · {humanSize(data.size)}
          </span>
        </span>
        <div className="fp-pdf-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
      {sheet.truncatedRows || sheet.truncatedCols ? (
        <div className="fp-trunc-note">
          Showing first {sheet.rows.length} of {sheet.totalRows} rows and {colCount} of {sheet.totalCols} columns. Download for the full workbook.
        </div>
      ) : null}
      <div className="fp-sheet-scroll">
        {sheet.rows.length && colCount ? (
          <table className="fp-sheet-table">
            <thead>
              <tr>
                <th className="fp-sheet-corner" aria-hidden="true" />
                {Array.from({ length: colCount }, (_, ci) => (
                  <th key={ci} className="fp-sheet-col">
                    {indexToColLetters(ci)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {sheet.rows.map((row, ri) => (
                <tr key={ri}>
                  <th className="fp-sheet-rowh">{ri + 1}</th>
                  {Array.from({ length: colCount }, (_, ci) => (
                    <td key={ci}>{row[ci] ?? ""}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <div className="fp-state">
            <span>This sheet is empty.</span>
          </div>
        )}
      </div>
      {wb.sheets.length > 1 ? (
        <div className="fp-sheet-tabs" role="tablist" aria-label="Worksheets">
          {wb.sheets.map((s, idx) => (
            <button
              key={s.name + ":" + idx}
              type="button"
              role="tab"
              aria-selected={idx === sheetIdx}
              className={"fp-sheet-tab" + (idx === sheetIdx ? " is-on" : "")}
              onClick={() => setSheetIdx(idx)}
            >
              {s.name}
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function renderPptxRuns(runs: PptxRun[]): ReactNode {
  return runs.map((run, idx) => {
    if (run.text === "\n") return <br key={idx} />;
    let node: ReactNode = run.text;
    if (run.bold) node = <strong>{node}</strong>;
    if (run.italic) node = <em>{node}</em>;
    if (run.underline) node = <u>{node}</u>;
    return <span key={idx}>{node}</span>;
  });
}

function renderPptxParagraphs(paras: PptxParagraph[], role: "title" | "subtitle" | "body"): ReactNode {
  if (role === "title") {
    return paras.map((p, idx) => (
      <h2 key={idx} className="fp-slide-title">
        {renderPptxRuns(p.runs)}
      </h2>
    ));
  }
  if (role === "subtitle") {
    return paras.map((p, idx) => (
      <p key={idx} className="fp-slide-subtitle">
        {renderPptxRuns(p.runs)}
      </p>
    ));
  }
  const out: ReactNode[] = [];
  let i = 0;
  while (i < paras.length) {
    const p = paras[i];
    if (!p) {
      i++;
      continue;
    }
    if (p.bullet) {
      const items: ReactNode[] = [];
      const start = i;
      while (i < paras.length && paras[i]?.bullet) {
        const cur = paras[i]!;
        items.push(
          <li key={i} style={cur.level ? { marginLeft: cur.level * 18 } : undefined}>
            {renderPptxRuns(cur.runs)}
          </li>
        );
        i++;
      }
      out.push(
        <ul key={start} className="fp-slide-list">
          {items}
        </ul>
      );
      continue;
    }
    out.push(
      <p key={i} className="fp-slide-p">
        {renderPptxRuns(p.runs)}
      </p>
    );
    i++;
  }
  return out;
}

function renderPptxBlock(block: PptxBlock, idx: number): ReactNode {
  if (block.kind === "table") {
    return (
      <div key={idx} className="fp-doc-table-wrap">
        <table className="fp-doc-table">
          <tbody>
            {block.rows.map((row, ri) => (
              <tr key={ri}>
                {row.map((cell, ci) => {
                  const content = cell.map((p, pi) => (
                    <span key={pi}>
                      {pi > 0 ? <br /> : null}
                      {renderPptxRuns(p.runs)}
                    </span>
                  ));
                  return ri === 0 ? <th key={ci}>{content}</th> : <td key={ci}>{content}</td>;
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  }
  return <div key={idx}>{renderPptxParagraphs(block.paragraphs, block.kind)}</div>;
}

function PptxPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [deck, setDeck] = useState<PptxDeck | null>(null);
  const [slideIdx, setSlideIdx] = useState(0);
  const [showNotes, setShowNotes] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    setDeck(null);
    setSlideIdx(0);
    setError("");
    fetch(data.raw_url)
      .then((res) => {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res.arrayBuffer();
      })
      .then((buf) => parsePptx(buf))
      .then((parsed) => {
        if (active) setDeck(parsed);
      })
      .catch((err: unknown) => {
        if (active) setError(err instanceof Error ? err.message : "Could not read presentation.");
      });
    return () => {
      active = false;
    };
  }, [data.raw_url]);

  if (error) {
    return <FallbackCard data={data} note={"Could not preview this PowerPoint deck (" + error + ")."} />;
  }
  if (!deck) {
    return (
      <div className="fp-state">
        <span>Reading slides…</span>
      </div>
    );
  }
  const safeIdx = Math.min(slideIdx, deck.slides.length - 1);
  const slide = deck.slides[safeIdx]!;
  const hasNotes = slide.notes.length > 0;

  return (
    <div className="fp-doc-wrap">
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>
            Slide {slide.number} / {deck.slides.length} · {humanSize(data.size)}
          </span>
        </span>
        <div className="fp-pdf-actions">
          <button
            type="button"
            className="fp-action"
            aria-label="Previous slide"
            disabled={safeIdx === 0}
            onClick={() => setSlideIdx((i) => Math.max(0, i - 1))}
          >
            <Ic name="chevron-left" size={13} />
          </button>
          <button
            type="button"
            className="fp-action"
            aria-label="Next slide"
            disabled={safeIdx >= deck.slides.length - 1}
            onClick={() => setSlideIdx((i) => Math.min(deck.slides.length - 1, i + 1))}
          >
            <Ic name="chevron-right" size={13} />
          </button>
          {hasNotes ? (
            <button
              type="button"
              className={"fp-action" + (showNotes ? " is-on" : "")}
              onClick={() => setShowNotes((v) => !v)}
            >
              Notes
            </button>
          ) : null}
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
      <div className="fp-doc-scroll fp-slide-scroll">
        <div
          className="fp-slide-card"
          style={{ aspectRatio: String(Math.max(1.2, Math.min(2.2, deck.aspectRatio))) }}
        >
          <span className="fp-slide-num">{slide.number}</span>
          {slide.blocks.length ? (
            <div className="fp-slide-content">{slide.blocks.map(renderPptxBlock)}</div>
          ) : (
            <p className="fp-doc-empty">No text content on this slide.</p>
          )}
        </div>
        {hasNotes && showNotes ? (
          <aside className="fp-slide-notes">
            <b>Speaker notes</b>
            {slide.notes.map((line, i) => (
              <p key={i}>{line}</p>
            ))}
          </aside>
        ) : null}
        {deck.slides.length > 1 ? (
          <div className="fp-slide-strip" role="tablist" aria-label="Slides">
            {deck.slides.map((s, idx) => (
              <button
                key={s.number}
                type="button"
                role="tab"
                aria-selected={idx === safeIdx}
                className={"fp-slide-pill" + (idx === safeIdx ? " is-on" : "")}
                onClick={() => setSlideIdx(idx)}
              >
                {s.number}
              </button>
            ))}
          </div>
        ) : null}
      </div>
    </div>
  );
}

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return "";
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const ss = String(s).padStart(2, "0");
  return h > 0 ? h + ":" + String(m).padStart(2, "0") + ":" + ss : m + ":" + ss;
}

function AudioPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [duration, setDuration] = useState("");
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setDuration("");
    setFailed(false);
  }, [data.raw_url]);

  if (failed) {
    return (
      <FallbackCard
        data={data}
        note="This audio format or codec cannot be played inline. Download or open it locally."
      />
    );
  }
  const meta = ["Audio", duration, humanSize(data.size)].filter(Boolean).join(" · ");
  return (
    <div className="fp-media-stage">
      <div className="fp-audio-card">
        <div className="fp-audio-head">
          <span className="fp-media-glyph">
            <FileIcon name={data.name} size={24} />
          </span>
          <div className="fp-audio-meta">
            <b>{data.name}</b>
            <span>{meta}</span>
          </div>
        </div>
        <audio
          className="fp-audio"
          controls
          preload="metadata"
          src={data.raw_url}
          onLoadedMetadata={(e) => setDuration(formatDuration(e.currentTarget.duration))}
          onError={() => setFailed(true)}
        />
        <div className="fp-card-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
          <a className="fp-action" href={data.raw_url} target="_blank" rel="noopener noreferrer">
            <Ic name="external-link" size={13} /> Open
          </a>
        </div>
      </div>
    </div>
  );
}

function VideoPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const [dims, setDims] = useState("");
  const [duration, setDuration] = useState("");
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setDims("");
    setDuration("");
    setFailed(false);
  }, [data.raw_url]);

  if (failed) {
    return (
      <FallbackCard
        data={data}
        note="This video format or codec cannot be played inline. Download or open it to play locally."
      />
    );
  }
  const meta = ["Video", dims, duration, humanSize(data.size)].filter(Boolean).join(" · ");
  return (
    <div className="fp-video-wrap">
      <div className="fp-video-stage">
        <video
          className="fp-video"
          controls
          playsInline
          preload="metadata"
          src={data.raw_url}
          onLoadedMetadata={(e) => {
            const v = e.currentTarget;
            if (v.videoWidth > 0 && v.videoHeight > 0) {
              setDims(v.videoWidth + " × " + v.videoHeight);
            }
            setDuration(formatDuration(v.duration));
          }}
          onError={() => setFailed(true)}
        />
      </div>
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>{meta}</span>
        </span>
        <div className="fp-pdf-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} target="_blank" rel="noopener noreferrer">
            <Ic name="external-link" size={13} /> Open
          </a>
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
    </div>
  );
}

function FontPreview({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const rawId = useId().replace(/[^a-zA-Z0-9]/g, "");
  const family = "LanaPreviewFont" + rawId;
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    setLoaded(false);
    setError("");
    if (typeof FontFace !== "function") {
      setError("Font preview is not supported in this browser.");
      return;
    }
    const face = new FontFace(family, `url("${data.raw_url}")`);
    face
      .load()
      .then((f) => {
        if (!active) return;
        document.fonts.add(f);
        setLoaded(true);
      })
      .catch(() => {
        if (active) setError("Could not load this font file.");
      });
    return () => {
      active = false;
      document.fonts.delete(face);
    };
  }, [family, data.raw_url]);

  if (error) return <FallbackCard data={data} note={error} />;
  if (!loaded) {
    return (
      <div className="fp-state">
        <span>Loading font…</span>
      </div>
    );
  }
  const sampleStyle = { fontFamily: `"${family}", sans-serif` };
  return (
    <div className="fp-doc-wrap">
      <div className="fp-pdf-bar">
        <span className="fp-pdf-meta">
          <FileIcon name={data.name} size={14} />
          <span>Font · {humanSize(data.size)}</span>
        </span>
        <div className="fp-pdf-actions">
          <DesktopOpenButtons path={data.path} phone={phone} />
          <a className="fp-action" href={data.raw_url} download={data.name}>
            <Ic name="download" size={13} /> Download
          </a>
        </div>
      </div>
      <div className="fp-doc-scroll">
        <div className="fp-font-sheet" style={sampleStyle}>
          <div className="fp-font-hero">Aa Bb Cc</div>
          <p className="fp-font-pangram">The quick brown fox jumps over the lazy dog.</p>
          <p className="fp-font-chars">ABCDEFGHIJKLMNOPQRSTUVWXYZ</p>
          <p className="fp-font-chars">abcdefghijklmnopqrstuvwxyz</p>
          <p className="fp-font-chars">0123456789 !@#$%^&amp;*()</p>
          <div className="fp-font-sizes">
            {[14, 18, 24, 32].map((sz) => (
              <div key={sz} className="fp-font-row">
                <span className="fp-font-px">{sz}</span>
                <span style={{ fontSize: sz }}>Sphinx of black quartz, judge my vow.</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

function FallbackCard({ data, note, phone }: { data: WorkbenchPreview; note?: string; phone?: boolean }) {
  return (
    <div className="fp-media-stage">
      <div className="fp-fallback-card wb-preview-binary">
        <span className="fp-media-glyph">
          <FileIcon name={data.name} size={28} />
        </span>
        <b>{data.name}</b>
        <span className="fp-fallback-meta">
          {humanSize(data.size)} · {data.kind}
        </span>
        {note ? <span className="fp-fallback-note">{note}</span> : null}
        {data.raw_url ? (
          <div className="fp-card-actions">
            <DesktopOpenButtons path={data.path} phone={phone} />
            <a className="fp-action is-primary" href={data.raw_url} download={data.name}>
              <Ic name="download" size={13} /> Download
            </a>
            <a className="fp-action" href={data.raw_url} target="_blank" rel="noopener noreferrer">
              <Ic name="external-link" size={13} /> Open
            </a>
          </div>
        ) : null}
      </div>
    </div>
  );
}

export function FilePreviewBody({ data, phone }: { data: WorkbenchPreview; phone?: boolean }) {
  const theme = usePageTheme();
  const mode = previewModeOf(data);
  switch (mode) {
    case "figcraft":
      return (
        <FigcraftView
          key={data.dir + "\0" + data.name}
          worktree={data.dir}
          path={data.name}
          phone={phone}
        />
      );
    case "image":
      return <ImagePreview data={data} phone={phone} />;
    case "pdf":
      return <PdfPreview data={data} phone={phone} />;
    case "docx":
      return <DocxPreview data={data} phone={phone} />;
    case "legacy-doc":
      return (
        <FallbackCard
          data={data}
          phone={phone}
          note="Legacy binary Word format (.doc/.rtf) cannot be rendered inline. Download to open in Word or Pages."
        />
      );
    case "xlsx":
      return <XlsxPreview data={data} phone={phone} />;
    case "legacy-xls":
      return (
        <FallbackCard
          data={data}
          phone={phone}
          note="Legacy binary Excel format (.xls) cannot be rendered inline. Download to open in Excel or Numbers."
        />
      );
    case "pptx":
      return <PptxPreview data={data} phone={phone} />;
    case "legacy-ppt":
      return (
        <FallbackCard
          data={data}
          phone={phone}
          note="Legacy binary PowerPoint format (.ppt) cannot be rendered inline. Download to open in PowerPoint or Keynote."
        />
      );
    case "audio":
      return <AudioPreview data={data} phone={phone} />;
    case "video":
      return <VideoPreview data={data} phone={phone} />;
    case "font":
      return <FontPreview data={data} phone={phone} />;
    case "iframe":
      /* Never allow-same-origin (spec 61 REQ-WP-013). */
      return (
        <iframe
          className="wbg-frame"
          sandbox="allow-scripts allow-forms allow-popups"
          src={themedUrl(data.url, theme)}
          title={data.name}
        />
      );
    default:
      return <FallbackCard data={data} phone={phone} note="Preview is not available for this file type." />;
  }
}
