/* iTerm's inline image protocol (IIP) without a size= argument.

   The xterm.js image addon drops an IIP sequence whose header has no size=
   argument (the decoded file size in bytes); iTerm2 itself does not need it.
   omp sends exactly that: ESC ] 1337 ; File=inline=1;width=W;height=H:<base64> BEL.
   This filter sits between the socket and the terminal: it holds each
   "ESC ] 1337 ; File=" sequence until its terminator, and when the header
   lacks size= it adds the decoded size of the base64 payload. Every other
   byte passes through unchanged and in order. State carries across chunks,
   since a sequence can be split between socket messages at any byte. */

const PREFIX = new TextEncoder().encode("\x1b]1337;File=");
const ESC = 0x1b;
const BEL = 0x07;
const BACKSLASH = 0x5c;
const COLON = 0x3a;
const EQUALS = 0x3d;
/* A sequence longer than this goes to the terminal as it is (the addon's own
   limit, iipSizeLimit, is 20 MB of decoded data). */
const MAX_HELD = 32 * 1024 * 1024;

export interface IIPSizer {
  /** Returns the bytes to write now: chunk, minus what is held, plus what was
      held and is now complete. */
  feed(chunk: Uint8Array): Uint8Array;
  /** Forgets any held bytes (a new connection). */
  reset(): void;
}

/* The decoded size of a base64 payload (standard alphabet, optional padding). */
function decodedSize(data: Uint8Array, start: number, end: number): number {
  let len = end - start;
  let pad = 0;
  while (len > 0 && data[start + len - 1] === EQUALS && pad < 2) {
    len--;
    pad++;
  }
  return Math.floor((len * 3) / 4);
}

/* Whether the ;-separated header arguments (between "File=" and ":") include
   a size= key. */
function hasSizeArg(header: string): boolean {
  return header.split(";").some((arg) => arg.trim().toLowerCase().startsWith("size="));
}

class Output {
  private parts: Uint8Array[] = [];
  private length = 0;

  push(bytes: Uint8Array) {
    if (bytes.length === 0) return;
    this.parts.push(bytes);
    this.length += bytes.length;
  }

  take(): Uint8Array {
    const [only] = this.parts;
    if (only && this.parts.length === 1) return only;
    const out = new Uint8Array(this.length);
    let at = 0;
    for (const part of this.parts) {
      out.set(part, at);
      at += part.length;
    }
    return out;
  }
}

export function createIIPSizer(): IIPSizer {
  /* matched > 0: the last bytes seen are PREFIX[0..matched), not yet passed
     on. capturing: the whole prefix was seen; held collects the rest of the
     sequence (without the prefix) until BEL or ESC \. */
  let matched = 0;
  let capturing = false;
  let held: Uint8Array[] = [];
  let heldLength = 0;
  let escPending = false;
  /* passing: a sequence too long to hold, going through raw until its end. */
  let passing = false;

  const hold = (bytes: Uint8Array) => {
    held.push(bytes);
    heldLength += bytes.length;
  };

  const joinHeld = (): Uint8Array => {
    const all = new Uint8Array(heldLength);
    let at = 0;
    for (const part of held) {
      all.set(part, at);
      at += part.length;
    }
    held = [];
    heldLength = 0;
    return all;
  };

  /* The finished sequence: body is everything after the prefix, terminator
     included (termLen bytes). */
  const finish = (out: Output) => {
    const body = joinHeld();
    const termLen = body[body.length - 1] === BEL ? 1 : 2;
    const colon = body.indexOf(COLON);
    out.push(PREFIX);
    if (colon >= 0) {
      const header = new TextDecoder().decode(body.subarray(0, colon));
      if (!hasSizeArg(header)) {
        const size = decodedSize(body, colon + 1, body.length - termLen);
        out.push(new TextEncoder().encode(`size=${size}${header ? ";" : ""}`));
      }
    }
    out.push(body);
  };

  const feed = (chunk: Uint8Array): Uint8Array => {
    const out = new Output();
    /* [start, i) is the run of chunk bytes that pass through unchanged. The
       bytes of a partial prefix are never in it: they are PREFIX[0..matched),
       so a mismatch passes them on from PREFIX itself. */
    let i = 0;
    let start = 0;
    while (i < chunk.length) {
      if (capturing) {
        let end = -1;
        for (let j = i; j < chunk.length; j++) {
          const b = chunk[j];
          if (b === BEL || (escPending && b === BACKSLASH)) {
            end = j + 1;
            escPending = false;
            break;
          }
          escPending = b === ESC;
        }
        if (end < 0) {
          hold(chunk.subarray(i));
          i = start = chunk.length;
          if (heldLength > MAX_HELD) {
            /* Too long to hold: let it through as it is. */
            out.push(PREFIX);
            out.push(joinHeld());
            capturing = false;
            passing = true;
          }
          break;
        }
        hold(chunk.subarray(i, end));
        finish(out);
        capturing = false;
        i = start = end;
        continue;
      }
      if (passing) {
        const b = chunk[i++];
        if (b === BEL || (escPending && b === BACKSLASH)) {
          passing = false;
          escPending = false;
        } else {
          escPending = b === ESC;
        }
        continue;
      }
      if (matched === 0) {
        /* Fast path: skip to the next ESC. */
        const next = chunk.indexOf(ESC, i);
        if (next < 0) {
          i = chunk.length;
          break;
        }
        out.push(chunk.subarray(start, next));
        matched = 1;
        i = start = next + 1;
        continue;
      }
      if (chunk[i] === PREFIX[matched]) {
        matched++;
        i = start = i + 1;
        if (matched === PREFIX.length) {
          matched = 0;
          capturing = true;
          escPending = false;
        }
        continue;
      }
      /* Not the prefix: pass on what matched, then look at this byte again
         (it may be the ESC of a new sequence). */
      out.push(PREFIX.subarray(0, matched));
      matched = 0;
      start = i;
    }
    out.push(chunk.subarray(start, i));
    return out.take();
  };

  return {
    feed,
    reset() {
      matched = 0;
      capturing = false;
      passing = false;
      escPending = false;
      held = [];
      heldLength = 0;
    },
  };
}
