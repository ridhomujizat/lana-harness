import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const css = readFileSync(
  resolve(process.cwd(), "src/styles/pages-gr8r/coding-agents.css"),
  "utf8"
);

function rule(selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = css.match(new RegExp(escaped + "\\s*\\{([^}]*)\\}"));
  return match?.[1] ?? "";
}

describe("coding-agent list layout", () => {
  it("lets a tray row grow past the global 30px button height", () => {
    const body = rule(".cga-row-open");
    expect(body).toMatch(/height:\s*auto/);
    expect(body).toMatch(/justify-content:\s*flex-start/);
    expect(body).toMatch(/white-space:\s*normal/);
  });

  it("lets a heavy-card option wrap and grow with its description", () => {
    const body = rule(".cga-card-opt");
    expect(body).toMatch(/height:\s*auto/);
    expect(body).toMatch(/justify-content:\s*flex-start/);
    expect(body).toMatch(/white-space:\s*normal/);
  });

  it("lets the tray header grow past the global button height", () => {
    const body = rule(".cga-tray-head");
    expect(body).toMatch(/height:\s*auto/);
    expect(body).toMatch(/justify-content:\s*flex-start/);
  });
});
