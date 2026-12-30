import { readFileSync, readdirSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

/* The design scale (docs/design-system.md). jsdom has no layout, so these
   checks read the sheets: a value off the scale, a token nobody defined, or a
   left accent bar fails here instead of drifting back in. */

const STYLES = dirname(fileURLToPath(import.meta.url));
const SRC = join(STYLES, "..");

const SPACE = new Set([0, 1, 2, 4, 6, 8, 12, 16, 20, 24]);
const WEIGHTS = new Set(["400", "500", "600", "inherit", "normal"]);

function files(dir: string, ends: string[]): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      return files(full, ends);
    }
    return ends.some((end) => entry.name.endsWith(end)) ? [full] : [];
  });
}

const blank = (text: string) => text.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, " "));

interface Declaration {
  at: string;
  prop: string;
  value: string;
}

const sheets = files(STYLES, [".css"])
  .filter((file) => !file.endsWith("tokens.css") && !file.endsWith("fonts.css"))
  .map((file) => ({ name: relative(STYLES, file), css: blank(readFileSync(file, "utf8")) }));

const declarations: Declaration[] = sheets.flatMap(({ name, css }) =>
  [...css.matchAll(/(?<=[{;\s])([a-z-]+)\s*:\s*([^;{}]+?)\s*(?=[;}])/g)].map((m) => ({
    at: name + ":" + css.slice(0, m.index).split("\n").length,
    prop: m[1] ?? "",
    value: m[2] ?? "",
  }))
);

const show = (list: Declaration[]) => list.map((d) => `${d.at} ${d.prop}: ${d.value}`);

/* Pixel values written directly in a declaration, not inside calc() or var(). */
function pixels(value: string): number[] {
  let flat = value;
  for (let before = ""; before !== flat; ) {
    before = flat;
    flat = flat.replace(/[a-z-]*\([^()]*\)/g, " ");
  }
  return [...flat.matchAll(/(?<![\w.])-?([\d.]+)px/g)].map((m) => Number(m[1]));
}

describe("design scale", () => {
  it("keeps padding, margin and gap on the spacing scale", () => {
    /* Above 24px a value is room for something else on the page (a phone bar,
       the floating agent), not rhythm, so it is free. */
    const off = declarations.filter(
      (d) =>
        /^(padding|margin)(-|$)|^(row-|column-)?gap$/.test(d.prop) &&
        (/\d(rem)\b/.test(d.value) || pixels(d.value).some((px) => px <= 24 && !SPACE.has(px)))
    );
    expect(show(off)).toEqual([]);
  });

  it("takes corner radii from the tokens", () => {
    const off = declarations.filter(
      (d) => /^border(-[a-z]+)*-radius$/.test(d.prop) && pixels(d.value).some((px) => px > 1)
    );
    expect(show(off)).toEqual([]);
  });

  it("takes text sizes from the tokens", () => {
    /* The !important 16px of touch fields stops the iOS zoom (gr8r/base.css).
       Under 10px is a digit inside a badge; 28px and up is a hero number. */
    const off = declarations.filter(
      (d) => d.prop === "font-size" && !d.value.includes("!important") && pixels(d.value).some((px) => px >= 10 && px < 28)
    );
    expect(show(off)).toEqual([]);
  });

  it("uses three font weights", () => {
    const off = declarations.filter((d) => d.prop === "font-weight" && !WEIGHTS.has(d.value));
    expect(show(off)).toEqual([]);
  });

  it("draws no accent bar on the left edge", () => {
    const off = declarations.filter(
      (d) =>
        (d.prop === "border-left" && /^[2-9]px solid (?!currentColor)/.test(d.value)) ||
        (d.prop === "box-shadow" && /inset [2-9]px 0 0/.test(d.value))
    );
    expect(show(off)).toEqual([]);
  });

  it("defines every token it uses", () => {
    const sources = files(SRC, [".css", ".ts", ".tsx"])
      .filter((file) => !file.includes(".test.") && !file.includes("/preview/"))
      .map((file) => blank(readFileSync(file, "utf8")));
    const defined = new Set(
      sources.flatMap((text) => [...text.matchAll(/["'\s{;(](--[\w-]+)["']?\]?(?: as string\])?\s*[:,]/g)].map((m) => m[1]))
    );
    const missing = new Set(
      sources.flatMap((text) => [...text.matchAll(/var\(\s*(--[\w-]+)\s*\)/g)].map((m) => m[1]))
    );
    expect([...missing].filter((name) => !defined.has(name)).sort()).toEqual([]);
  });
});
