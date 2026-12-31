import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { render, screen } from "@testing-library/react";
import { Markdown } from "./markdown";

describe("markdown", () => {
  it("renders headings and paragraphs", () => {
    render(<Markdown text={"# Title\n\nA paragraph."} />);
    const heading = screen.getByRole("heading", { level: 1 });
    expect(heading.textContent).toBe("Title");
    expect(screen.getByText("A paragraph.")).toBeTruthy();
  });

  it("renders emphasis and inline code", () => {
    render(<Markdown text={"Some **bold** and `code`."} />);
    const bold = document.querySelector("strong.md-strong");
    expect(bold?.textContent).toBe("bold");
    const code = document.querySelector("code.md-inline-code");
    expect(code?.textContent).toBe("code");
  });

  it("renders safe links and leaves unsafe schemes as text", () => {
    render(
      <Markdown
        text={"[lana](https://example.com) and [bad](javascript:alert(1))"}
      />
    );
    const link = screen.getByRole("link", { name: "lana" });
    expect(link.getAttribute("href")).toBe("https://example.com");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(screen.queryByRole("link", { name: "bad" })).toBeNull();
    expect(screen.getByText(/bad/)).toBeTruthy();
  });

  it("routes a file:// link through the path linker url hook", () => {
    const url = vi.fn((href: string) =>
      href.toLowerCase().startsWith("file://") ? href : null
    );
    const renderPath = vi.fn(
      (path: string, node: ReactNode, key: string) => (
        <span key={key} data-path={path}>
          {node}
        </span>
      )
    );
    render(
      <Markdown
        text={"[open](file:///tmp/a.go#L5)"}
        pathLink={{ match: () => [], code: () => null, render: renderPath, url }}
      />
    );
    expect(url).toHaveBeenCalledWith("file:///tmp/a.go#L5");
    expect(renderPath).toHaveBeenCalledTimes(1);
    expect(renderPath.mock.calls[0]?.[0]).toBe("file:///tmp/a.go#L5");
    const linked = document.querySelector("[data-path='file:///tmp/a.go#L5']");
    expect(linked?.textContent).toBe("open");
    expect(document.querySelector("a[href^='file:']")).toBeNull();
  });

  it("keeps a file:// link as plain text without a url hook", () => {
    const plain = render(<Markdown text={"[open](file:///tmp/a.go)"} />);
    expect(plain.container.textContent).toBe("open");
    expect(plain.container.querySelector("a")).toBeNull();
    plain.unmount();

    const renderPath = vi.fn(
      (_path: string, node: ReactNode, key: string) => (
        <span key={key}>{node}</span>
      )
    );
    const hooked = render(
      <Markdown
        text={"[open](file:///tmp/a.go)"}
        pathLink={{ match: () => [], code: () => null, render: renderPath }}
      />
    );
    expect(renderPath).not.toHaveBeenCalled();
    expect(hooked.container.textContent).toBe("open");
    hooked.unmount();
  });

  it("keeps unsafe links as plain text even with a file url hook", () => {
    const url = (href: string) =>
      href.toLowerCase().startsWith("file://") ? href : null;
    const renderPath = vi.fn(
      (path: string, node: ReactNode, key: string) => (
        <span key={key} data-path={path}>
          {node}
        </span>
      )
    );
    render(
      <Markdown
        text={"[bad](javascript:foo) and [ok](file:///tmp/a.go)"}
        pathLink={{ match: () => [], code: () => null, render: renderPath, url }}
      />
    );
    expect(renderPath).toHaveBeenCalledTimes(1);
    expect(document.querySelector("a[href^='javascript:']")).toBeNull();
    expect(document.querySelector("a[href^='file:']")).toBeNull();
    expect(screen.getByText(/bad/)).toBeTruthy();
  });

  it("renders fenced code with a copy button and language", () => {
    render(<Markdown text={"```bash\nlana daemon\n```"} />);
    expect(document.querySelector(".md-code-lang")?.textContent).toBe("bash");
    expect(document.querySelector(".md-code-text")?.textContent).toBe(
      "lana daemon"
    );
    expect(screen.getByRole("button", { name: "Copy code" })).toBeTruthy();
  });

  it("omits the header row for a block without a language", () => {
    render(<Markdown text={"```\nplain text\n```"} />);
    expect(document.querySelector(".md-code-head")).toBeNull();
    expect(document.querySelector(".md-code-text")?.textContent).toBe(
      "plain text"
    );
    expect(screen.getByRole("button", { name: "Copy code" })).toBeTruthy();
  });

  it("renders a table", () => {
    render(<Markdown text={"| a | b |\n| --- | --- |\n| 1 | 2 |"} />);
    expect(document.querySelectorAll("table.md-table th")).toHaveLength(2);
    expect(document.querySelectorAll("table.md-table td")).toHaveLength(2);
  });

  /* Perf: a memoized Markdown skips the parse when a re-render passes the same
     text and wikiLink. The wiki renderer runs once per wiki link during a
     parse, so its call count is a parser spy. */
  it("does not re-parse on a re-render with the same text and wikiLink", () => {
    const wiki = vi.fn((_target: string, label: string) => <span>{label}</span>);
    const { rerender } = render(
      <Markdown text={"[[Home]] and [[Home|start]]"} wikiLink={wiki} />
    );
    expect(wiki).toHaveBeenCalledTimes(2);

    rerender(<Markdown text={"[[Home]] and [[Home|start]]"} wikiLink={wiki} />);
    expect(wiki).toHaveBeenCalledTimes(2);
  });

  it("unescapes backslash-escaped punctuation without leaving stray slashes", () => {
    const first = render(<Markdown text={"\\*Desember hanya 20 hari…"} />);
    expect(first.container.textContent).toBe("*Desember hanya 20 hari…");
    expect(first.container.querySelector("em")).toBeNull();
    first.unmount();

    const second = render(<Markdown text={"*a \\* b* and \\\\keep"} />);
    expect(second.container.textContent).toBe("a * b and \\keep");
    expect(second.container.querySelector("em.md-em")?.textContent).toBe("a * b");
    second.unmount();

    const third = render(<Markdown text={"**\\***"} />);
    expect(third.container.textContent).toBe("*");
    expect(third.container.querySelector("strong.md-strong")?.textContent).toBe("*");
  });
});

describe("streamed Markdown", () => {
  it("reuses finished paragraphs and resets on edits and renderer changes", () => {
    const wiki = vi.fn((target: string) => <span>{target}</span>);
    const { rerender } = render(<Markdown text={"[[Home]]\n\nopen"} wikiLink={wiki} />);
    rerender(<Markdown text={"[[Home]]\n\nopen **now**"} wikiLink={wiki} />);
    expect(wiki).toHaveBeenCalledTimes(1);
    expect(screen.getByText("now").tagName).toBe("STRONG");
    rerender(<Markdown text={"[[Next]]\n\nopen"} wikiLink={wiki} />);
    expect(screen.queryByText("Home")).toBeNull();
    rerender(<Markdown text={"[[Next]]\n\nopen"} wikiLink={() => <span>changed</span>} />);
    expect(screen.getByText("changed")).toBeTruthy();
  });

  it("matches a full parse through partial fences, tables, lists and rewinds", () => {
    const { container, rerender } = render(<Markdown />);
    let text = "";
    for (const delta of ["a\r", "\n\r\n", "```js\nlet x\n\n", "x = 2\n``", "`\n\n", "> note\n\n- a\n", "\t- b\n\n", "a|b\n---", "|---\n1|2", "\n\nend"]) {
      text += delta;
      rerender(<Markdown text={text} />);
      const full = render(<Markdown text={text} />);
      expect(container.innerHTML).toBe(full.container.innerHTML);
      full.unmount();
    }
    rerender(<Markdown text="short" />);
    expect(container.textContent).toBe("short");
  });
});
