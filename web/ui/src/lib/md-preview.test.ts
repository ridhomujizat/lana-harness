import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const source = readFileSync(
  join(process.cwd(), "public", "vendor", "md-preview.js"),
  "utf8"
);

interface RenderResult {
  svg: string;
  width: number;
  height: number;
}

interface RenderOptions {
  images?: boolean;
  responsive?: boolean;
  fontFamily?: string;
}

interface PeleStub {
  render: (text: string, options?: RenderOptions) => RenderResult;
}

function stubPele(render: PeleStub["render"]): PeleStub {
  const pele = { render: vi.fn(render) };
  (window as unknown as { pele?: PeleStub }).pele = pele;
  return pele;
}

function mermaidBlock(text: string): void {
  document.body.innerHTML = '<pre><code class="language-mermaid"></code></pre>';
  const code = document.querySelector("code");
  if (code) code.textContent = text;
}

function load(): void {
  new Function(source)();
}

beforeEach(() => {
  document.body.innerHTML = "";
  document.head.innerHTML = "";
});

afterEach(() => {
  delete (window as unknown as { pele?: PeleStub }).pele;
  document.body.innerHTML = "";
  document.head.innerHTML = "";
});

describe("md-preview", () => {
  it("renders a mermaid block into a diagram box with Pele", () => {
    const pele = stubPele(() => ({
      svg: '<svg viewBox="0 0 200 100"><rect width="200" height="100"></rect></svg>',
      width: 200,
      height: 100,
    }));
    mermaidBlock("flowchart LR\n  A --> B");

    load();

    const fig = document.querySelector("figure.mmd");
    expect(fig).not.toBeNull();
    expect(fig?.querySelector(".mmd-bar")).not.toBeNull();
    expect(fig?.querySelector(".mmd-stage svg")).not.toBeNull();
    expect(fig?.querySelector(".mmd-wait")).toBeNull();
    expect(pele.render).toHaveBeenCalledWith(
      "flowchart LR\n  A --> B",
      expect.objectContaining({ images: false, responsive: false })
    );
  });

  it("shows the source and the error when Pele cannot render", () => {
    stubPele(() => {
      throw new Error("Parse error on line 1");
    });
    mermaidBlock("graph TD\n  A -->");

    load();

    const fig = document.querySelector("figure.mmd");
    expect(fig?.querySelector(".mmd-err")?.textContent).toBe("Mermaid: Parse error on line 1");
    expect(fig?.querySelector("pre code.language-mermaid")?.textContent).toBe("graph TD\n  A -->");
    expect(fig?.querySelector(".mmd-bar")).toBeNull();
  });

  it("loads the Pele bundle only when the page has a mermaid block", () => {
    document.body.innerHTML = "<p>no diagrams</p>";
    load();
    expect(document.querySelector('script[src="/assets/vendor/pele.global.js"]')).toBeNull();

    mermaidBlock("graph TD");
    load();
    expect(document.querySelector('script[src="/assets/vendor/pele.global.js"]')).not.toBeNull();
  });
});
