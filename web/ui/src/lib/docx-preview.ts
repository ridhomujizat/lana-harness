/* Pure-TS DOCX content extractor (no external dependencies, safe structured
   AST — never injects raw HTML). Handles headings, paragraphs, bold/italic/
   underline/strike/code runs, links, lists, line breaks, and tables. */

import { listZipEntries, readZipText } from "./zip-read";

export interface DocxRun {
  text: string;
  bold?: boolean;
  italic?: boolean;
  underline?: boolean;
  strike?: boolean;
  code?: boolean;
  href?: string;
  br?: boolean;
}

export type DocxBlock =
  | { kind: "heading"; level: number; runs: DocxRun[] }
  | { kind: "paragraph"; runs: DocxRun[]; list?: "bullet" | "number"; indent?: number }
  | { kind: "table"; rows: DocxRun[][][] };

export interface DocxDocument {
  blocks: DocxBlock[];
}

const W_NS = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
const R_NS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";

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

function attrVal(el: Element | null, name = "val"): string {
  if (!el) return "";
  return el.getAttributeNS(W_NS, name) || el.getAttribute("w:" + name) || el.getAttribute(name) || "";
}

function parseBoolProp(rPr: Element, tag: string): boolean {
  const el = firstByLocal(rPr, tag);
  if (!el) return false;
  const v = attrVal(el).toLowerCase();
  return v !== "0" && v !== "false" && v !== "none";
}

function safeHref(url: string): string | undefined {
  const trimmed = url.trim();
  if (/^(https?:|mailto:)/i.test(trimmed)) return trimmed;
  return undefined;
}

function parseRelationships(xml: string | null): Map<string, string> {
  const map = new Map<string, string>();
  if (!xml) return map;
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const rels = doc.getElementsByTagName("Relationship");
  for (let i = 0; i < rels.length; i++) {
    const rel = rels[i];
    if (!rel) continue;
    const id = rel.getAttribute("Id") || "";
    const target = rel.getAttribute("Target") || "";
    const mode = rel.getAttribute("TargetMode") || "";
    if (id && target && mode.toLowerCase() === "external") {
      const safe = safeHref(target);
      if (safe) map.set(id, safe);
    }
  }
  return map;
}

function parseNumbering(xml: string | null): Map<string, "bullet" | "number"> {
  const numFmtByAbstract = new Map<string, "bullet" | "number">();
  const numKindById = new Map<string, "bullet" | "number">();
  if (!xml) return numKindById;
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const abstracts = doc.getElementsByTagNameNS(W_NS, "abstractNum");
  for (let i = 0; i < abstracts.length; i++) {
    const a = abstracts[i];
    if (!a) continue;
    const aid = attrVal(a, "abstractNumId");
    const lvl = firstByLocal(a, "lvl");
    const fmt = attrVal(lvl ? firstByLocal(lvl, "numFmt") : null).toLowerCase();
    numFmtByAbstract.set(aid, fmt === "bullet" ? "bullet" : "number");
  }
  const nums = doc.getElementsByTagNameNS(W_NS, "num");
  for (let i = 0; i < nums.length; i++) {
    const n = nums[i];
    if (!n) continue;
    const id = attrVal(n, "numId");
    const aid = attrVal(firstByLocal(n, "abstractNumId"));
    if (id && aid) numKindById.set(id, numFmtByAbstract.get(aid) ?? "bullet");
  }
  return numKindById;
}

function parseRunElement(r: Element, href?: string): DocxRun[] {
  const rPr = firstByLocal(r, "rPr");
  const bold = rPr ? parseBoolProp(rPr, "b") : false;
  const italic = rPr ? parseBoolProp(rPr, "i") : false;
  const underline = rPr ? parseBoolProp(rPr, "u") : false;
  const strike = rPr ? parseBoolProp(rPr, "strike") : false;
  const fonts = rPr ? firstByLocal(rPr, "rFonts") : null;
  const fontName = (attrVal(fonts, "ascii") || attrVal(fonts, "hAnsi")).toLowerCase();
  const code = fontName.includes("mono") || fontName.includes("courier") || fontName.includes("consolas") || fontName.includes("menlo");

  const runs: DocxRun[] = [];
  for (let i = 0; i < r.children.length; i++) {
    const child = r.children[i];
    if (!child) continue;
    if (child.localName === "t") {
      const text = child.textContent ?? "";
      if (text) {
        runs.push({
          text,
          ...(bold ? { bold: true } : {}),
          ...(italic ? { italic: true } : {}),
          ...(underline ? { underline: true } : {}),
          ...(strike ? { strike: true } : {}),
          ...(code ? { code: true } : {}),
          ...(href ? { href } : {}),
        });
      }
    } else if (child.localName === "tab") {
      runs.push({ text: "\t", ...(href ? { href } : {}) });
    } else if (child.localName === "br" || child.localName === "cr") {
      runs.push({ text: "", br: true });
    }
  }
  return runs;
}

function parseParagraphRuns(p: Element, rels: Map<string, string>): DocxRun[] {
  const runs: DocxRun[] = [];
  for (let i = 0; i < p.children.length; i++) {
    const child = p.children[i];
    if (!child) continue;
    if (child.localName === "r") {
      runs.push(...parseRunElement(child));
    } else if (child.localName === "hyperlink") {
      const rid = child.getAttributeNS(R_NS, "id") || child.getAttribute("r:id") || "";
      const href = rels.get(rid);
      for (const r of childrenByLocal(child, "r")) {
        runs.push(...parseRunElement(r, href));
      }
    }
  }
  return runs;
}

function parseParagraph(
  p: Element,
  rels: Map<string, string>,
  numbering: Map<string, "bullet" | "number">
): DocxBlock | null {
  const pPr = firstByLocal(p, "pPr");
  const styleVal = attrVal(pPr ? firstByLocal(pPr, "pStyle") : null);
  const runs = parseParagraphRuns(p, rels);
  const hasContent = runs.some((r) => r.text.length > 0 || r.br);
  if (!hasContent) return null;

  const headingMatch = /^(?:heading\s*|h)([1-6])$/i.exec(styleVal);
  if (headingMatch) {
    return { kind: "heading", level: Number(headingMatch[1]) || 1, runs };
  }
  if (/^title$/i.test(styleVal)) {
    return { kind: "heading", level: 1, runs };
  }
  if (/^subtitle$/i.test(styleVal)) {
    return { kind: "heading", level: 2, runs };
  }
  const numPr = pPr ? firstByLocal(pPr, "numPr") : null;
  if (numPr) {
    const numId = attrVal(firstByLocal(numPr, "numId"));
    const ilvl = Number(attrVal(firstByLocal(numPr, "ilvl")) || "0");
    return {
      kind: "paragraph",
      runs,
      list: numbering.get(numId) ?? "bullet",
      indent: Math.min(4, Math.max(0, Number.isFinite(ilvl) ? ilvl : 0)),
    };
  }
  return { kind: "paragraph", runs };
}

function parseTable(
  tbl: Element,
  rels: Map<string, string>,
  numbering: Map<string, "bullet" | "number">
): DocxBlock | null {
  const rows: DocxRun[][][] = [];
  for (const tr of childrenByLocal(tbl, "tr")) {
    const cells: DocxRun[][] = [];
    for (const tc of childrenByLocal(tr, "tc")) {
      const cellRuns: DocxRun[] = [];
      const paras = childrenByLocal(tc, "p");
      paras.forEach((p, idx) => {
        if (idx > 0 && cellRuns.length > 0) cellRuns.push({ text: "", br: true });
        cellRuns.push(...parseParagraphRuns(p, rels));
      });
      cells.push(cellRuns);
    }
    if (cells.length > 0) rows.push(cells);
  }
  void numbering;
  return rows.length > 0 ? { kind: "table", rows } : null;
}

export async function parseDocx(buffer: ArrayBuffer): Promise<DocxDocument> {
  const entries = listZipEntries(buffer);
  const docXml = await readZipText(buffer, entries, "word/document.xml");
  if (!docXml) {
    throw new Error("Could not find document content inside this .docx file.");
  }
  const relsXml = await readZipText(buffer, entries, "word/_rels/document.xml.rels");
  const numXml = await readZipText(buffer, entries, "word/numbering.xml");
  const rels = parseRelationships(relsXml);
  const numbering = parseNumbering(numXml);

  const xmlDoc = new DOMParser().parseFromString(docXml, "application/xml");
  const parserErr = xmlDoc.querySelector("parsererror");
  if (parserErr) {
    throw new Error("This .docx file contains malformed XML.");
  }
  const body = xmlDoc.getElementsByTagNameNS(W_NS, "body")[0] ?? xmlDoc.getElementsByTagName("body")[0];
  if (!body) {
    throw new Error("This .docx file has no body.");
  }

  const blocks: DocxBlock[] = [];
  for (let i = 0; i < body.children.length; i++) {
    const child = body.children[i];
    if (!child) continue;
    if (child.localName === "p") {
      const block = parseParagraph(child, rels, numbering);
      if (block) blocks.push(block);
    } else if (child.localName === "tbl") {
      const block = parseTable(child, rels, numbering);
      if (block) blocks.push(block);
    }
  }
  return { blocks };
}
