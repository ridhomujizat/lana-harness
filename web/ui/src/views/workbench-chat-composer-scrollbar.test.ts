import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const SRC = join(dirname(fileURLToPath(import.meta.url)), "..");
const css = readFileSync(join(SRC, "styles/pages-gr8r/workbench-chat.css"), "utf8");

/* The declarations of the first rule whose selector list is exactly `selector`. */
function rule(source: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/,\s*/g, ",\\s*");
  const match = new RegExp("(?:^|\\n)" + escaped + "\\s*\\{([^}]*)\\}").exec(source);
  if (!match) {
    throw new Error("no CSS rule for " + selector);
  }
  return match[1] ?? "";
}

describe("Workbench chat composer keeps the backdrop and textarea scrollbars matched", () => {
  it("reserves the same vertical scrollbar space on both layers", () => {
    const backdrop = rule(css, ".wbc-backdrop");
    const textarea = rule(css, ".wbc-field textarea");
    expect(backdrop).toMatch(/overflow-y:\s*scroll/);
    expect(backdrop).toMatch(/overflow-x:\s*hidden/);
    expect(textarea).toMatch(/overflow-y:\s*scroll/);
  });
});
