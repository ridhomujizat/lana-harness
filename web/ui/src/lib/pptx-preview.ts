/* Pure-TS PPTX (OOXML PresentationML) reader. Zero external dependencies, safe
   structured output (never injects raw HTML). Extracts slides in deck order
   along with aspect ratio, titles, body paragraphs, bullets, tables, and
   speaker notes. */

import { listZipEntries, readZipText } from "./zip-read";

export interface PptxRun {
  text: string;
  bold?: boolean;
  italic?: boolean;
  underline?: boolean;
}

export interface PptxParagraph {
  runs: PptxRun[];
  bullet?: boolean;
  level?: number;
}

export type PptxBlock =
  | { kind: "title"; paragraphs: PptxParagraph[] }
  | { kind: "subtitle"; paragraphs: PptxParagraph[] }
  | { kind: "body"; paragraphs: PptxParagraph[] }
  | { kind: "table"; rows: PptxParagraph[][][] };

export interface PptxSlide {
  number: number;
  blocks: PptxBlock[];
  notes: string[];
}

export interface PptxDeck {
  aspectRatio: number;
  slides: PptxSlide[];
}

function childrenByLocal(el: Element, local: string): Element[] {
  const out: Element[] = [];
  for (let i = 0; i < el.children.length; i++) {
    const child = el.children[i];
    if (child && child.localName === local) out.push(child);
  }
  return out;
}

function firstByLocal(el: Element, local: string): Element | null {
  for (let i = 0; i < el.children.length; i++) {
    const child = el.children[i];
    if (child && child.localName === local) return child;
  }
  return null;
}

function parseRels(xml: string | null, baseDir: string): Map<string, string> {
  const map = new Map<string, string>();
  if (!xml) return map;
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const rels = doc.getElementsByTagName("Relationship");
  for (let i = 0; i < rels.length; i++) {
    const rel = rels[i];
    if (!rel) continue;
    const id = rel.getAttribute("Id") || "";
    const target = rel.getAttribute("Target") || "";
    if (!id || !target) continue;
    const clean = target.replace(/^\/+/, "");
    const resolved = target.startsWith("/") ? clean : normalizePath(baseDir + "/" + clean);
    map.set(id, resolved);
  }
  return map;
}

function normalizePath(raw: string): string {
  const parts = raw.split("/");
  const out: string[] = [];
  for (const part of parts) {
    if (!part || part === ".") continue;
    if (part === "..") out.pop();
    else out.push(part);
  }
  return out.join("/");
}

function parseParagraphsFromBody(txBody: Element, defaultBullet = false): PptxParagraph[] {
  const paras: PptxParagraph[] = [];
  for (const p of childrenByLocal(txBody, "p")) {
    const pPr = firstByLocal(p, "pPr");
    const hasBuNone = pPr ? Boolean(firstByLocal(pPr, "buNone")) : false;
    const hasBuChar = pPr ? Boolean(firstByLocal(pPr, "buChar") || firstByLocal(pPr, "buAutoNum")) : false;
    const lvl = Number(pPr?.getAttribute("lvl") || "0");
    const bullet = !hasBuNone && (hasBuChar || (defaultBullet && Number.isFinite(lvl) && lvl >= 0));

    const runs: PptxRun[] = [];
    for (let i = 0; i < p.children.length; i++) {
      const child = p.children[i];
      if (!child) continue;
      if (child.localName === "r") {
        const rPr = firstByLocal(child, "rPr");
        const bold = rPr?.getAttribute("b") === "1";
        const italic = rPr?.getAttribute("i") === "1";
        const uAttr = rPr?.getAttribute("u") || "";
        const underline = Boolean(uAttr && uAttr !== "none");
        const t = firstByLocal(child, "t");
        const text = t ? t.textContent ?? "" : "";
        if (text) {
          runs.push({
            text,
            ...(bold ? { bold: true } : {}),
            ...(italic ? { italic: true } : {}),
            ...(underline ? { underline: true } : {}),
          });
        }
      } else if (child.localName === "br") {
        runs.push({ text: "\n" });
      }
    }
    if (runs.some((r) => r.text.trim().length > 0)) {
      paras.push({
        runs,
        ...(bullet ? { bullet: true } : {}),
        ...(Number.isFinite(lvl) && lvl > 0 ? { level: Math.min(4, lvl) } : {}),
      });
    }
  }
  return paras;
}

function shapeRole(sp: Element): "title" | "subtitle" | "body" {
  const nvSpPr = firstByLocal(sp, "nvSpPr");
  const nvPr = nvSpPr ? firstByLocal(nvSpPr, "nvPr") : null;
  const ph = nvPr ? firstByLocal(nvPr, "ph") : null;
  const type = (ph?.getAttribute("type") || "").toLowerCase();
  if (type === "title" || type === "ctrtitle") return "title";
  if (type === "subtitle") return "subtitle";
  return "body";
}

function parseTable(tbl: Element): PptxBlock | null {
  const rows: PptxParagraph[][][] = [];
  for (const tr of childrenByLocal(tbl, "tr")) {
    const cells: PptxParagraph[][] = [];
    for (const tc of childrenByLocal(tr, "tc")) {
      const txBody = firstByLocal(tc, "txBody");
      cells.push(txBody ? parseParagraphsFromBody(txBody, false) : []);
    }
    if (cells.length > 0) rows.push(cells);
  }
  return rows.length > 0 ? { kind: "table", rows } : null;
}

function collectBlocks(container: Element, out: PptxBlock[]): void {
  for (let i = 0; i < container.children.length; i++) {
    const child = container.children[i];
    if (!child) continue;
    if (child.localName === "sp") {
      const txBody = firstByLocal(child, "txBody");
      if (!txBody) continue;
      const role = shapeRole(child);
      const paragraphs = parseParagraphsFromBody(txBody, role === "body");
      if (paragraphs.length > 0) {
        out.push({ kind: role, paragraphs });
      }
    } else if (child.localName === "graphicFrame") {
      const tbls = child.getElementsByTagName("a:tbl");
      const fallbackTbls = tbls.length ? tbls : child.getElementsByTagName("tbl");
      for (let ti = 0; ti < fallbackTbls.length; ti++) {
        const tbl = fallbackTbls[ti];
        if (!tbl) continue;
        const block = parseTable(tbl);
        if (block) out.push(block);
      }
    } else if (child.localName === "grpSp") {
      collectBlocks(child, out);
    }
  }
}

function parseNotesText(xml: string | null): string[] {
  if (!xml) return [];
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const shapes = doc.getElementsByTagName("p:sp");
  const list = shapes.length ? shapes : doc.getElementsByTagName("sp");
  const notes: string[] = [];
  for (let i = 0; i < list.length; i++) {
    const sp = list[i];
    if (!sp) continue;
    const nvSpPr = firstByLocal(sp, "nvSpPr");
    const nvPr = nvSpPr ? firstByLocal(nvSpPr, "nvPr") : null;
    const ph = nvPr ? firstByLocal(nvPr, "ph") : null;
    const type = (ph?.getAttribute("type") || "").toLowerCase();
    if (type !== "body") continue;
    const txBody = firstByLocal(sp, "txBody");
    if (!txBody) continue;
    for (const p of parseParagraphsFromBody(txBody, false)) {
      const text = p.runs.map((r) => r.text).join("").trim();
      if (text) notes.push(text);
    }
  }
  return notes;
}

export async function parsePptx(buffer: ArrayBuffer): Promise<PptxDeck> {
  const entries = listZipEntries(buffer);
  const presXml = await readZipText(buffer, entries, "ppt/presentation.xml");
  if (!presXml) {
    throw new Error("Could not find presentation metadata inside this .pptx file.");
  }
  const presRelsXml = await readZipText(buffer, entries, "ppt/_rels/presentation.xml.rels");
  const presRels = parseRels(presRelsXml, "ppt");
  const presDoc = new DOMParser().parseFromString(presXml, "application/xml");

  const sldSz = presDoc.getElementsByTagName("p:sldSz")[0] ?? presDoc.getElementsByTagName("sldSz")[0];
  const cx = Number(sldSz?.getAttribute("cx") || "0");
  const cy = Number(sldSz?.getAttribute("cy") || "0");
  const aspectRatio = cx > 0 && cy > 0 ? cx / cy : 16 / 9;

  const sldIds = presDoc.getElementsByTagName("p:sldId");
  const fallbackIds = sldIds.length ? sldIds : presDoc.getElementsByTagName("sldId");
  const slidePaths: string[] = [];

  for (let i = 0; i < fallbackIds.length; i++) {
    const el = fallbackIds[i];
    if (!el) continue;
    const rid =
      el.getAttribute("r:id") ||
      el.getAttributeNS("http://schemas.openxmlformats.org/officeDocument/2006/relationships", "id") ||
      "";
    const path = presRels.get(rid);
    if (path) slidePaths.push(path);
  }

  if (!slidePaths.length) {
    // Fallback: sort ppt/slides/slideN.xml numerically.
    for (const name of entries.keys()) {
      if (/^ppt\/slides\/slide\d+\.xml$/i.test(name)) slidePaths.push(name);
    }
    slidePaths.sort((a, b) => {
      const na = Number(/slide(\d+)/i.exec(a)?.[1] || "0");
      const nb = Number(/slide(\d+)/i.exec(b)?.[1] || "0");
      return na - nb;
    });
  }

  const slides: PptxSlide[] = [];
  for (let i = 0; i < slidePaths.length; i++) {
    const slidePath = slidePaths[i];
    if (!slidePath) continue;
    const slideXml = await readZipText(buffer, entries, slidePath);
    if (!slideXml) continue;

    const slideDoc = new DOMParser().parseFromString(slideXml, "application/xml");
    const cSld = slideDoc.getElementsByTagName("p:cSld")[0] ?? slideDoc.getElementsByTagName("cSld")[0];
    const spTree = cSld ? firstByLocal(cSld, "spTree") : null;
    const blocks: PptxBlock[] = [];
    if (spTree) collectBlocks(spTree, blocks);

    const fileName = slidePath.split("/").pop() || "";
    const slideDir = slidePath.slice(0, slidePath.lastIndexOf("/"));
    const relsPath = slideDir + "/_rels/" + fileName + ".rels";
    const slideRels = parseRels(await readZipText(buffer, entries, relsPath), slideDir);
    let notes: string[] = [];
    for (const target of slideRels.values()) {
      if (/notesSlides\/notesSlide\d+\.xml$/i.test(target)) {
        notes = parseNotesText(await readZipText(buffer, entries, target));
        break;
      }
    }

    slides.push({ number: i + 1, blocks, notes });
  }

  if (!slides.length) {
    throw new Error("No slides were found inside this .pptx file.");
  }
  return { aspectRatio, slides };
}
