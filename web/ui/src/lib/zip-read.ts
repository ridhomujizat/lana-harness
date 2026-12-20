/* Minimal pure-TS ZIP reader for browser-side office document previews
   (.docx). Reads the Central Directory and inflates stored (0) or deflate-raw
   (8) entries via the browser's built-in DecompressionStream. Zero deps. */

const EOCD_SIG = 0x06054b50;
const CD_SIG = 0x02014b50;
const LOCAL_SIG = 0x04034b50;

export interface ZipEntry {
  name: string;
  method: number;
  compressedSize: number;
  uncompressedSize: number;
  localOffset: number;
}

const decoder = new TextDecoder("utf-8");

function findEocd(view: DataView): number {
  const min = Math.max(0, view.byteLength - 65557);
  for (let i = view.byteLength - 22; i >= min; i--) {
    if (view.getUint32(i, true) === EOCD_SIG) return i;
  }
  return -1;
}

export function listZipEntries(buffer: ArrayBuffer): Map<string, ZipEntry> {
  const view = new DataView(buffer);
  const bytes = new Uint8Array(buffer);
  const eocd = findEocd(view);
  if (eocd < 0) {
    throw new Error("Invalid archive: missing end-of-central-directory record.");
  }
  const cdSize = view.getUint32(eocd + 12, true);
  const cdOffset = view.getUint32(eocd + 16, true);
  const entries = new Map<string, ZipEntry>();
  let pos = cdOffset;
  const end = Math.min(view.byteLength, cdOffset + cdSize);

  while (pos + 46 <= end) {
    if (view.getUint32(pos, true) !== CD_SIG) break;
    const method = view.getUint16(pos + 10, true);
    const compressedSize = view.getUint32(pos + 20, true);
    const uncompressedSize = view.getUint32(pos + 24, true);
    const nameLen = view.getUint16(pos + 28, true);
    const extraLen = view.getUint16(pos + 30, true);
    const commentLen = view.getUint16(pos + 32, true);
    const localOffset = view.getUint32(pos + 42, true);
    const name = decoder.decode(bytes.subarray(pos + 46, pos + 46 + nameLen));
    entries.set(name, { name, method, compressedSize, uncompressedSize, localOffset });
    pos += 46 + nameLen + extraLen + commentLen;
  }
  return entries;
}

async function inflateRaw(compressed: Uint8Array): Promise<Uint8Array> {
  if (typeof DecompressionStream !== "function") {
    throw new Error("This browser does not support in-page document decompression.");
  }
  const copy = new Uint8Array(compressed.byteLength);
  copy.set(compressed);
  const stream = new Blob([copy]).stream().pipeThrough(new DecompressionStream("deflate-raw"));
  const out = await new Response(stream).arrayBuffer();
  return new Uint8Array(out);
}

export async function readZipBytes(
  buffer: ArrayBuffer,
  entries: Map<string, ZipEntry>,
  name: string
): Promise<Uint8Array | null> {
  const entry = entries.get(name);
  if (!entry) return null;
  const view = new DataView(buffer);
  const bytes = new Uint8Array(buffer);
  const off = entry.localOffset;
  if (off + 30 > view.byteLength || view.getUint32(off, true) !== LOCAL_SIG) {
    throw new Error("Invalid archive entry header.");
  }
  const nameLen = view.getUint16(off + 26, true);
  const extraLen = view.getUint16(off + 28, true);
  const start = off + 30 + nameLen + extraLen;
  const compressed = bytes.subarray(start, start + entry.compressedSize);
  if (entry.method === 0) return compressed.slice();
  if (entry.method === 8) return inflateRaw(compressed);
  throw new Error("Unsupported compression method (" + entry.method + ").");
}

export async function readZipText(
  buffer: ArrayBuffer,
  entries: Map<string, ZipEntry>,
  name: string
): Promise<string | null> {
  const data = await readZipBytes(buffer, entries, name);
  return data ? decoder.decode(data) : null;
}
