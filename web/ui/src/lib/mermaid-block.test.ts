import { createElement as h } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Markdown } from "./markdown";

const mock = vi.hoisted(() => ({ mountAsync: vi.fn() }));

vi.mock("pele/lazy", () => ({ mountAsync: mock.mountAsync }));

function mountedStub(source: string, error?: unknown) {
  return {
    result: undefined,
    source,
    error,
    zoom: undefined,
    update: vi.fn(),
    refresh: vi.fn(),
    destroy: vi.fn(),
  };
}

function fence(source: string): string {
  return "```mermaid\n" + source + "\n```";
}

async function settle(): Promise<void> {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(300);
  });
}

beforeEach(() => {
  vi.useFakeTimers();
  mock.mountAsync.mockReset();
});

afterEach(() => {
  vi.useRealTimers();
});

describe("mermaid block", () => {
  it("shows the source while a mermaid fence is waiting to render", () => {
    const text = "graph TD\n  A --> B";
    const { container } = render(h(Markdown, { text: fence(text) }));

    expect(container.querySelector(".md-code-lang")?.textContent).toBe("mermaid");
    expect(container.querySelector(".md-code-text")?.textContent).toBe(text);
    expect(container.querySelector(".md-mermaid svg")).toBeNull();
    expect(mock.mountAsync).not.toHaveBeenCalled();
  });

  it("renders the diagram after the debounce and toggles the source", async () => {
    mock.mountAsync.mockImplementation(async (element: HTMLElement, text: string) => {
      element.innerHTML = '<svg data-test="x"></svg>';
      return mountedStub(text);
    });

    const text = "graph TD\n  A --> B";
    const { container } = render(h(Markdown, { text: fence(text) }));
    expect(mock.mountAsync).not.toHaveBeenCalled();

    await settle();

    expect(mock.mountAsync).toHaveBeenCalledTimes(1);
    expect(container.querySelector('.md-mermaid svg[data-test="x"]')).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Show source" }));
    expect(container.querySelector(".md-mermaid-source")?.textContent).toBe(text);
    const host = container.querySelector<HTMLElement>(".md-mermaid-diagram");
    expect(host?.hidden).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Show diagram" }));
    expect(host?.hidden).toBe(false);
    expect(container.querySelector('.md-mermaid svg[data-test="x"]')).not.toBeNull();
  });

  it("updates an existing mount instead of mounting again", async () => {
    const stub = mountedStub("graph TD\n  A --> B");
    mock.mountAsync.mockResolvedValue(stub);

    const { rerender } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    await settle();
    expect(mock.mountAsync).toHaveBeenCalledTimes(1);

    rerender(h(Markdown, { text: fence("graph TD\n  A --> C") }));
    await settle();

    expect(mock.mountAsync).toHaveBeenCalledTimes(1);
    expect(stub.update).toHaveBeenCalledTimes(1);
    expect(stub.update.mock.calls[0]?.[0]).toBe("graph TD\n  A --> C");
  });

  it("keeps a wide diagram at 75% of its natural width", async () => {
    mock.mountAsync.mockImplementation(async (element: HTMLElement, text: string) => {
      element.innerHTML = '<svg width="676" viewBox="0 0 676 796"></svg>';
      return mountedStub(text);
    });

    const { container } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    await settle();

    const svg = container.querySelector<SVGSVGElement>(".md-mermaid-diagram svg");
    expect(svg).not.toBeNull();
    expect(svg?.style.minWidth).toBe("507px");
  });

  it("uses the viewBox width when the svg has no width attribute", async () => {
    mock.mountAsync.mockImplementation(async (element: HTMLElement, text: string) => {
      element.innerHTML = '<svg viewBox="0 0 400 300"></svg>';
      return mountedStub(text);
    });

    const { container } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    await settle();

    const svg = container.querySelector<SVGSVGElement>(".md-mermaid-diagram svg");
    expect(svg).not.toBeNull();
    expect(svg?.style.minWidth).toBe("300px");
  });

  it("keeps the last diagram while a changed source is debounced", async () => {
    const stub = mountedStub("graph TD\n  A --> B");
    mock.mountAsync.mockImplementation(async (element: HTMLElement, _text: string) => {
      element.innerHTML = '<svg data-test="x"></svg>';
      return stub;
    });

    const { container, rerender } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    await settle();

    rerender(h(Markdown, { text: fence("graph TD\n  A --> C") }));

    const card = container.querySelector(".md-mermaid");
    expect(card).not.toBeNull();
    expect(card?.classList.contains("md-mermaid-staging")).toBe(false);
    expect(container.querySelector('.md-mermaid svg[data-test="x"]')).not.toBeNull();
    expect(container.querySelector(".md-mermaid-fallback")).toBeNull();

    await settle();

    expect(mock.mountAsync).toHaveBeenCalledTimes(1);
    expect(stub.update).toHaveBeenCalledTimes(1);
    expect(stub.update.mock.calls[0]?.[0]).toBe("graph TD\n  A --> C");
  });

  it("shows the error and new source when an update fails", async () => {
    const stub = mountedStub("graph TD\n  A --> B");
    stub.update.mockImplementation(
      (_text: string, options?: { onError?: (error: unknown) => void }) => {
        options?.onError?.(new Error("Parse error"));
      }
    );
    mock.mountAsync.mockImplementation(async (element: HTMLElement, _text: string) => {
      element.innerHTML = '<svg data-test="x"></svg>';
      return stub;
    });

    const next = "graph TD\n  A -->";
    const { container, rerender } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    await settle();

    rerender(h(Markdown, { text: fence(next) }));
    await settle();

    expect(container.querySelector(".md-mermaid-fallback .md-code-text")?.textContent).toBe(next);
    expect(container.querySelector(".md-mermaid-error")?.textContent).toBe(
      "Diagram error: Parse error"
    );
  });

  it("keeps the source and shows the line on an onError failure", async () => {
    const error = Object.assign(new Error("Parse error"), { line: 3 });
    mock.mountAsync.mockImplementation(
      async (
        element: HTMLElement,
        text: string,
        options?: { onError?: (value: unknown) => void }
      ) => {
        element.innerHTML = "";
        options?.onError?.(error);
        return mountedStub(text, error);
      }
    );

    const text = "graph TD\n  A -->";
    const { container } = render(h(Markdown, { text: fence(text) }));
    await settle();

    expect(container.querySelector(".md-code-text")?.textContent).toBe(text);
    expect(container.querySelector(".md-mermaid-error")?.textContent).toBe(
      "Diagram error: Parse error (line 3)"
    );
  });

  it("keeps the source when the mount rejects", async () => {
    mock.mountAsync.mockRejectedValue(new Error("Parse error"));

    const text = "graph TD\n  A -->";
    const { container } = render(h(Markdown, { text: fence(text) }));
    await settle();

    expect(container.querySelector(".md-code-text")?.textContent).toBe(text);
    expect(container.querySelector(".md-mermaid-error")?.textContent).toBe(
      "Diagram error: Parse error"
    );
  });

  it("never mounts when unmounted before the debounce", async () => {
    const { unmount } = render(h(Markdown, { text: fence("graph TD\n  A --> B") }));
    unmount();
    await settle();

    expect(mock.mountAsync).not.toHaveBeenCalled();
  });

  it("renders a non-mermaid fence as a plain code block", async () => {
    const { container } = render(h(Markdown, { text: "```bash\nlana daemon\n```" }));
    await settle();

    expect(container.querySelector(".md-code-lang")?.textContent).toBe("bash");
    expect(container.querySelector(".md-code-text")?.textContent).toBe("lana daemon");
    expect(container.querySelector(".md-mermaid")).toBeNull();
    expect(mock.mountAsync).not.toHaveBeenCalled();
  });
});
