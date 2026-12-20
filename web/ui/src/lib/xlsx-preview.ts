/* Pure-TS XLSX (OOXML SpreadsheetML) reader. Zero external dependencies, safe
   structured output (never injects raw HTML). Caps rendered rows/columns per
   sheet so very large workbooks stay responsive. */

import { listZipEntries, readZipText } from "./zip-read";

export const MAX_XLSX_ROWS = 250;
export const MAX_XLSX_COLS = 40;

export interface XlsxSheet {
  name: string;
  rows: string[][];
  totalRows: number;
  totalCols: number;
  truncatedRows: boolean;
  truncatedCols: boolean;
}

export interface XlsxWorkbook {
  sheets: XlsxSheet[];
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

function colLettersToIndex(letters: string): number {
  let idx = 0;
  for (let i = 0; i < letters.length; i++) {
    idx = idx * 26 + (letters.charCodeAt(i) - 64);
  }
  return idx - 1;
}

export function indexToColLetters(index: number): string {
  let n = index + 1;
  let out = "";
  while (n > 0) {
    const rem = (n - 1) % 26;
    out = String.fromCharCode(65 + rem) + out;
    n = Math.floor((n - 1) / 26);
  }
  return out;
}

function cellRefCoords(ref: string): { col: number; row: number } | null {
  const m = /^([A-Za-z]+)(\d+)$/.exec(ref.trim());
  if (!m) return null;
  const col = colLettersToIndex((m[1] ?? "").toUpperCase());
  const row = Number(m[2]) - 1;
  if (!Number.isFinite(col) || !Number.isFinite(row) || col < 0 || row < 0) return null;
  return { col, row };
}

function parseSharedStrings(xml: string | null): string[] {
  if (!xml) return [];
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const sis = doc.getElementsByTagName("si");
  const out: string[] = [];
  for (let i = 0; i < sis.length; i++) {
    const si = sis[i];
    if (!si) continue;
    const direct = firstByLocal(si, "t");
    if (direct) {
      out.push(direct.textContent ?? "");
      continue;
    }
    let text = "";
    for (const r of childrenByLocal(si, "r")) {
      const t = firstByLocal(r, "t");
      if (t) text += t.textContent ?? "";
    }
    out.push(text);
  }
  return out;
}

function parseWorkbookRels(xml: string | null): Map<string, string> {
  const map = new Map<string, string>();
  if (!xml) return map;
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const rels = doc.getElementsByTagName("Relationship");
  for (let i = 0; i < rels.length; i++) {
    const rel = rels[i];
    if (!rel) continue;
    const id = rel.getAttribute("Id") || "";
    const target = (rel.getAttribute("Target") || "").replace(/^\/+/, "");
    if (!id || !target) continue;
    const full = target.startsWith("xl/") ? target : "xl/" + target.replace(/^\.\//, "");
    map.set(id, full);
  }
  return map;
}

function parseInlineString(c: Element): string {
  const isEl = firstByLocal(c, "is");
  if (!isEl) return "";
  const direct = firstByLocal(isEl, "t");
  if (direct) return direct.textContent ?? "";
  let text = "";
  for (const r of childrenByLocal(isEl, "r")) {
    const t = firstByLocal(r, "t");
    if (t) text += t.textContent ?? "";
  }
  return text;
}

function parseSheetXml(xml: string, shared: string[], name: string): XlsxSheet {
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  const sheetData = doc.getElementsByTagName("sheetData")[0];
  if (!sheetData) {
    return {
      name,
      rows: [],
      totalRows: 0,
      totalCols: 0,
      truncatedRows: false,
      truncatedCols: false,
    };
  }

  const rowEls = childrenByLocal(sheetData, "row");
  let maxRow = 0;
  let maxCol = 0;
  const parsed: { r: number; c: number; v: string }[] = [];

  for (let ri = 0; ri < rowEls.length; ri++) {
    const rowEl = rowEls[ri];
    if (!rowEl) continue;
    const rowAttr = Number(rowEl.getAttribute("r") || "");
    const fallbackRow = Number.isFinite(rowAttr) && rowAttr > 0 ? rowAttr - 1 : ri;
    if (fallbackRow + 1 > maxRow) maxRow = fallbackRow + 1;

    const cells = childrenByLocal(rowEl, "c");
    for (let ci = 0; ci < cells.length; ci++) {
      const c = cells[ci];
      if (!c) continue;
      const coords = cellRefCoords(c.getAttribute("r") || "") ?? { col: ci, row: fallbackRow };
      if (coords.row + 1 > maxRow) maxRow = coords.row + 1;
      if (coords.col + 1 > maxCol) maxCol = coords.col + 1;

      if (coords.row >= MAX_XLSX_ROWS || coords.col >= MAX_XLSX_COLS) continue;

      const t = c.getAttribute("t") || "";
      const vEl = firstByLocal(c, "v");
      const raw = vEl ? vEl.textContent ?? "" : "";
      let value = "";
      if (t === "s") {
        const idx = Number(raw);
        value = Number.isFinite(idx) ? (shared[idx] ?? "") : "";
      } else if (t === "inlineStr") {
        value = parseInlineString(c);
      } else if (t === "b") {
        value = raw === "1" ? "TRUE" : "FALSE";
      } else {
        value = raw;
      }
      if (value !== "") {
        parsed.push({ r: coords.row, c: coords.col, v: value });
      }
    }
  }

  const displayRows = Math.min(maxRow, MAX_XLSX_ROWS);
  const displayCols = Math.min(maxCol, MAX_XLSX_COLS);
  const grid: string[][] = Array.from({ length: displayRows }, () =>
    Array.from({ length: displayCols }, () => "")
  );
  for (const item of parsed) {
    const row = grid[item.r];
    if (row && item.c < displayCols) {
      row[item.c] = item.v;
    }
  }

  return {
    name,
    rows: grid,
    totalRows: maxRow,
    totalCols: maxCol,
    truncatedRows: maxRow > MAX_XLSX_ROWS,
    truncatedCols: maxCol > MAX_XLSX_COLS,
  };
}

export async function parseXlsx(buffer: ArrayBuffer): Promise<XlsxWorkbook> {
  const entries = listZipEntries(buffer);
  const wbXml = await readZipText(buffer, entries, "xl/workbook.xml");
  if (!wbXml) {
    throw new Error("Could not find workbook metadata inside this .xlsx file.");
  }
  const relsXml = await readZipText(buffer, entries, "xl/_rels/workbook.xml.rels");
  const sharedXml = await readZipText(buffer, entries, "xl/sharedStrings.xml");
  const rels = parseWorkbookRels(relsXml);
  const shared = parseSharedStrings(sharedXml);

  const wbDoc = new DOMParser().parseFromString(wbXml, "application/xml");
  const sheetEls = wbDoc.getElementsByTagName("sheet");
  const sheets: XlsxSheet[] = [];

  for (let i = 0; i < sheetEls.length; i++) {
    const el = sheetEls[i];
    if (!el) continue;
    const name = el.getAttribute("name") || "Sheet " + (i + 1);
    const rid = el.getAttribute("r:id") || el.getAttributeNS("http://schemas.openxmlformats.org/officeDocument/2006/relationships", "id") || "";
    const target = rels.get(rid) || "xl/worksheets/sheet" + (i + 1) + ".xml";
    const xml = await readZipText(buffer, entries, target);
    if (!xml) continue;
    sheets.push(parseSheetXml(xml, shared, name));
  }

  if (!sheets.length) {
    throw new Error("No worksheets were found inside this .xlsx file.");
  }
  return { sheets };
}
