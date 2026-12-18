import { createElement as h, useEffect, useRef, useState } from "react";
import type { ReactElement } from "react";
import type { Mounted, MountOptions } from "pele/lazy";
import { CopyButton } from "./markdown";

const DEBOUNCE_MS = 300;

let peleLoad: Promise<typeof import("pele/lazy")> | null = null;

function loadPele(): Promise<typeof import("pele/lazy")> {
  if (!peleLoad) {
    peleLoad = import("pele/lazy");
  }
  return peleLoad;
}

/* Pele's zoom takes wheel input only with Ctrl/Cmd (a trackpad pinch), and it
   sets touch-action: none on the SVG once zoomed so a one-finger drag pans the
   diagram instead of scrolling the page. On a phone that is worse than a
   sideways scroll, so the diagram body scrolls instead. */
function mountOptions(
  onError: (error: unknown) => void,
  host: HTMLElement
): MountOptions {
  return {
    images: false,
    responsive: true,
    zoom: false,
    onError,
    onRender: () => applyMinWidth(host),
  };
}

function parseSvgLength(value: string | null): number {
  if (!value) return 0;
  const match = value.trim().match(/^([0-9]*\.?[0-9]+)(?:px)?$/i);
  if (!match) return 0;
  const width = Number(match[1]);
  return Number.isFinite(width) && width > 0 ? width : 0;
}

function naturalWidth(svg: SVGElement): number {
  const width = parseSvgLength(svg.getAttribute("width"));
  if (width) return width;
  const viewBox = svg.getAttribute("viewBox");
  if (!viewBox) return 0;
  const values = viewBox.trim().split(/[\s,]+/);
  return parseSvgLength(values[2] ?? null);
}

/* A diagram may shrink to at most 75% of its natural width; narrower columns
   scroll the diagram sideways instead of making its text unreadable. */
function applyMinWidth(host: HTMLElement): void {
  const svg = host.querySelector<SVGElement>("svg");
  if (!svg) return;
  const width = naturalWidth(svg);
  if (!width) return;
  svg.style.minWidth = Math.round(width * 0.75) + "px";
}

interface DiagramState {
  source: string;
  status: "ready" | "error";
  error?: string;
}

function diagramError(error: unknown): string {
  let message = "Unable to render diagram";
  let line = 0;
  if (error instanceof Error) {
    message = error.message || message;
    const value = (error as Error & { line?: unknown }).line;
    if (typeof value === "number" && Number.isFinite(value) && value > 0) {
      line = value;
    }
  } else if (typeof error === "string" && error) {
    message = error;
  }
  message = message.replace(/\s+/g, " ").trim() || "Unable to render diagram";
  if (line) {
    message = `${message} (line ${line})`;
  }
  const text = `Diagram error: ${message}`;
  return text.length > 160 ? text.slice(0, 157) + "..." : text;
}

function sourceBlock(code: string, language: string): ReactElement {
  return h(
    "div",
    { className: "md-code" },
    language
      ? h(
          "div",
          { className: "md-code-head" },
          h("span", { className: "md-code-lang" }, language)
        )
      : null,
    h(CopyButton, { code }),
    h("pre", { className: "md-pre" }, h("code", { className: "md-code-text" }, code))
  );
}

export function MermaidBlock({
  code,
  language,
}: {
  code: string;
  language: string;
}): ReactElement {
  const [state, setState] = useState<DiagramState | null>(null);
  const [showSource, setShowSource] = useState(false);
  const hostRef = useRef<HTMLDivElement | null>(null);
  const mountedRef = useRef<Mounted | null>(null);
  const generationRef = useRef(0);

  useEffect(() => {
    const generation = generationRef.current + 1;
    generationRef.current = generation;

    const timer = window.setTimeout(() => {
      const host = hostRef.current;
      if (!host) return;

      let failure: unknown;
      const options = mountOptions((error) => {
        failure = error;
      }, host);

      const existing = mountedRef.current;
      if (existing) {
        try {
          existing.update(code, options);
          if (generation !== generationRef.current) return;
          const error = failure ?? existing.error;
          if (error !== undefined) {
            mountedRef.current = null;
            existing.destroy();
            setState({ source: code, status: "error", error: diagramError(error) });
          } else {
            applyMinWidth(host);
            setState({ source: code, status: "ready" });
          }
        } catch (error) {
          if (generation !== generationRef.current) return;
          mountedRef.current = null;
          existing.destroy();
          setState({ source: code, status: "error", error: diagramError(error) });
        }
        return;
      }

      void loadPele()
        .then((pele) => {
          if (generation !== generationRef.current || !host.isConnected) return null;
          return pele.mountAsync(host, code, options);
        })
        .then((mounted) => {
          if (!mounted) return;
          if (generation !== generationRef.current || !host.isConnected) {
            mounted.destroy();
            return;
          }
          const error = failure ?? mounted.error;
          if (error !== undefined) {
            mounted.destroy();
            setState({ source: code, status: "error", error: diagramError(error) });
            return;
          }
          mountedRef.current = mounted;
          applyMinWidth(host);
          setState({ source: code, status: "ready" });
        })
        .catch((error: unknown) => {
          if (generation !== generationRef.current) return;
          setState({ source: code, status: "error", error: diagramError(error) });
        });
    }, DEBOUNCE_MS);

    return () => {
      window.clearTimeout(timer);
      generationRef.current += 1;
    };
  }, [code]);

  useEffect(
    () => () => {
      const mounted = mountedRef.current;
      mountedRef.current = null;
      mounted?.destroy();
    },
    []
  );

  const ready = state?.status === "ready";
  const error =
    state && state.status === "error" && state.source === code
      ? state.error
      : null;

  const head = ready
    ? h(
        "div",
        { className: "md-mermaid-head", key: "head" },
        h("span", { className: "md-code-lang" }, "mermaid"),
        h(
          "div",
          { className: "md-mermaid-actions" },
          h(
            "button",
            {
              type: "button",
              className: "md-mermaid-toggle",
              "aria-label": showSource ? "Show diagram" : "Show source",
              "data-tip": showSource ? "Show diagram" : "Show source",
              onClick: () => setShowSource((value) => !value),
            },
            showSource ? "Show diagram" : "Show source"
          ),
          h(CopyButton, { code })
        )
      )
    : null;

  const card = h(
    "div",
    {
      key: "card",
      className: "md-mermaid" + (ready ? "" : " md-mermaid-staging"),
      "aria-hidden": ready ? undefined : "true",
    },
    head,
    h(
      "div",
      { className: "md-mermaid-body", key: "body" },
      ready && showSource
        ? h(
            "pre",
            { className: "md-pre md-mermaid-source", key: "source" },
            h("code", { className: "md-code-text" }, code)
          )
        : null,
      // eslint-disable-next-line react-hooks/refs -- createElement hands the ref to React, it is not read during render
      h("div", {
        key: "diagram",
        ref: (node: HTMLDivElement | null) => {
          hostRef.current = node;
        },
        className: "md-mermaid-diagram",
        hidden: ready && showSource,
      })
    )
  );

  const fallback = ready
    ? null
    : h(
        "div",
        { className: "md-mermaid-fallback", key: "fallback" },
        sourceBlock(code, language),
        error ? h("div", { className: "md-mermaid-error" }, error) : null
      );

  return h("div", { className: "md-mermaid-wrap" }, fallback, card);
}
