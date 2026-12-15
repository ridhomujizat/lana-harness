import { describe, expect, it } from "vitest";
import { createIIPSizer } from "./workbench-iip";

const enc = new TextEncoder();
const dec = new TextDecoder();

/* Feeds input in the given pieces and returns everything written. */
function run(pieces: string[]): string {
  const sizer = createIIPSizer();
  return pieces.map((p) => dec.decode(sizer.feed(enc.encode(p)))).join("");
}

/* Every split of input into two pieces gives want. */
function everySplit(input: string, want: string) {
  for (let at = 0; at <= input.length; at++) {
    expect(run([input.slice(0, at), input.slice(at)]), `split at ${at}`).toBe(want);
  }
}

const payload = btoa("hello image bytes!"); // 18 bytes
const omp = `\x1b]1337;File=inline=1;width=40;height=12:${payload}\x07`;
const sized = `\x1b]1337;File=size=18;inline=1;width=40;height=12:${payload}\x07`;

describe("createIIPSizer", () => {
  it("passes text and other escape sequences unchanged", () => {
    const text = "a\x1b[31mred\x1b[0m \x1b]0;title\x07 \x1b]7701;80;24\x07 \x1b]1336;x\x07 \x1b]1337;SetUserVar=a=b\x07 z\x1b";
    everySplit(text.slice(0, -1), text.slice(0, -1));
    expect(run([text, "x"])).toBe(text + "x");
  });

  it("adds size= to an IIP header without one", () => {
    everySplit(`before ${omp} after`, `before ${sized} after`);
  });

  it("counts base64 padding", () => {
    const p = btoa("abcd"); // 4 bytes, "YWJjZA=="
    expect(run([`\x1b]1337;File=inline=1:${p}\x07`])).toBe(`\x1b]1337;File=size=4;inline=1:${p}\x07`);
  });

  it("keeps a header that has size=", () => {
    everySplit(`x${sized}y`, `x${sized}y`);
  });

  it("handles the ST terminator", () => {
    const st = omp.replace(/\x07$/, "\x1b\\");
    const want = sized.replace(/\x07$/, "\x1b\\");
    everySplit(`${st}z`, `${want}z`);
  });

  it("handles a sequence split over many pieces", () => {
    const pieces = `ab${omp}cd`.split("");
    expect(run(pieces)).toBe(`ab${sized}cd`);
  });

  it("handles two images back to back", () => {
    expect(run([omp + omp])).toBe(sized + sized);
  });

  it("starts clean after reset", () => {
    const sizer = createIIPSizer();
    sizer.feed(enc.encode("\x1b]1337;File=inline=1:AAAA"));
    sizer.reset();
    expect(dec.decode(sizer.feed(enc.encode("plain")))).toBe("plain");
  });
});
