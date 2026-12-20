import { createElement as h, useMemo, useState } from "react";
import type { ReactElement } from "react";
import { parseChartSpec } from "./chart-spec";
import { CopyButton } from "./markdown";
import { Chart } from "../views/chart";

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

export function ChartBlock({
  code,
  language,
}: {
  code: string;
  language: string;
}): ReactElement {
  const [showSource, setShowSource] = useState(false);
  const parsed = useMemo(() => parseChartSpec(code), [code]);

  if (!parsed.ok) {
    return h(
      "div",
      { className: "md-chart-fallback" },
      sourceBlock(code, language || "chart"),
      h("div", { className: "md-chart-error" }, `Chart error: ${parsed.error}`)
    );
  }

  const { spec } = parsed;
  const label = spec.title ? `${spec.title}` : spec.type;

  return h(
    "div",
    { className: "md-chart" },
    h(
      "div",
      { className: "md-chart-head" },
      h("span", { className: "md-code-lang" }, "chart"),
      h("span", { className: "md-chart-title" }, label),
      h(
        "div",
        { className: "md-chart-actions" },
        h(
          "button",
          {
            type: "button",
            className: "md-chart-toggle",
            "aria-label": showSource ? "Show chart" : "Show source",
            "data-tip": showSource ? "Show chart" : "Show source",
            onClick: () => setShowSource((value) => !value),
          },
          showSource ? "Show chart" : "Show source"
        ),
        h(CopyButton, { code })
      )
    ),
    h(
      "div",
      { className: "md-chart-body" },
      showSource
        ? h(
            "pre",
            { className: "md-pre md-chart-source" },
            h("code", { className: "md-code-text" }, code)
          )
        : h(Chart, { spec })
    )
  );
}
