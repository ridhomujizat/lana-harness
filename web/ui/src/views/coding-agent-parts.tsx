import { useEffect, useState, type ReactNode } from "react";
import { Badge } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { agentLogoSvg } from "./agent-logo";
import { ProviderLogo } from "./router/provider-logo";
import { PROGRAM_TILES, monogram, type TileSpec } from "./workbench-tiles";
import type { CodingAgentItem, CodingAgentState } from "../api/workbench-agents";
import {
  branchOrFolder,
  codingAgentName,
  stateMeta,
  type CodingAgentStateMeta,
} from "./coding-agent-model";

const PHONE_QUERY = "(max-width: 760px)";

/* A phone or a narrow window: the list folds and the panel fills the screen. */
export function useIsPhoneView(override?: boolean): boolean {
  const read = () =>
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia(PHONE_QUERY).matches;
  const [phone, setPhone] = useState(read);
  useEffect(() => {
    if (typeof override === "boolean" || typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return undefined;
    }
    const query = window.matchMedia(PHONE_QUERY);
    const update = () => setPhone(query.matches);
    update();
    query.addEventListener?.("change", update);
    return () => query.removeEventListener?.("change", update);
  }, [override]);
  return override ?? phone;
}

/* Spec 101: the small pieces the list, panel and card share. Squares of the
   Workbench tile table for Claude Code, Codex, Antigravity and OMP; the
   provider marks for Command Code and dsh. */

const TOOL_TILE: Record<string, TileSpec> = {
  "claude-code": PROGRAM_TILES.claude!,
  claude: PROGRAM_TILES.claude!,
  codex: PROGRAM_TILES.codex!,
  antigravity: PROGRAM_TILES.agy!,
  agy: PROGRAM_TILES.agy!,
  omp: PROGRAM_TILES.omp!,
  "command-code": { bg: "#FFFFFF", fg: "#1A1A1A", glyph: "prompt" },
  commandcode: { bg: "#FFFFFF", fg: "#1A1A1A", glyph: "prompt" },
  cmd: { bg: "#FFFFFF", fg: "#1A1A1A", glyph: "prompt" },
  dsh: {
    bg: "color-mix(in srgb, #4D6BFE 14%, var(--surface))",
    fg: "#4D6BFE",
    border: "1px solid color-mix(in srgb, #4D6BFE 22%, transparent)",
    glyph: "text",
    text: "d",
  },
};

const PROVIDER_TOOL: Record<string, string> = {
  "command-code": "commandcode",
  commandcode: "commandcode",
  cmd: "commandcode",
  dsh: "deepseek",
};

const PROMPT_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="m6 8 4 4-4 4"/><path d="M12.5 16h5.5"/></svg>';

function TileGlyph({ spec, size, agent }: { spec: TileSpec; size: number; agent: string }) {
  if (spec.glyph === "prompt") {
    const side = Math.round(size * 0.56);
    return (
      <span
        className="cga-logo-glyph"
        style={{ width: side, height: side }}
        dangerouslySetInnerHTML={{ __html: PROMPT_SVG }}
      />
    );
  }
  if (spec.glyph === "text") {
    return (
      <span className="cga-logo-text" style={{ fontSize: Math.round(size * 0.48) }}>
        {spec.text ?? monogram(agent)}
      </span>
    );
  }
  const svg = spec.logo ? agentLogoSvg(spec.logo) : undefined;
  if (!svg) {
    return (
      <span className="cga-logo-text" style={{ fontSize: Math.round(size * 0.46) }}>
        {monogram(agent)}
      </span>
    );
  }
  const side = Math.round(size * 0.58);
  return (
    <span
      className="cga-logo-glyph"
      style={{ width: side, height: side }}
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  );
}

export function CodingAgentLogo({ agent, size = 28 }: { agent: string; size?: number }) {
  const name = codingAgentName(agent);
  const provider = PROVIDER_TOOL[agent];
  if (provider) {
    const tile = TOOL_TILE[agent] ?? { bg: "var(--surface-2)", fg: "var(--text)", glyph: "text" as const };
    const fullBleed = provider === "commandcode";
    return (
      <span
        className={"cga-logo" + (fullBleed ? " is-full-bleed" : "")}
        style={{
          width: size,
          height: size,
          borderRadius: Math.round(size * 0.28),
          background: tile.bg,
          color: tile.fg,
          border: tile.border,
        }}
        aria-hidden="true"
      >
        <ProviderLogo
          logo={provider}
          name={name}
          size={fullBleed ? size : Math.round(size * 0.68)}
          className="cga-logo-provider"
        />
      </span>
    );
  }
  const spec = TOOL_TILE[agent] ?? {
    bg: "var(--surface-3)",
    fg: "var(--text)",
    glyph: "text" as const,
    text: monogram(name),
  };
  return (
    <span
      className="cga-logo"
      style={{
        width: size,
        height: size,
        borderRadius: Math.round(size * 0.28),
        background: spec.bg,
        color: spec.fg,
        border: spec.border,
      }}
      aria-hidden="true"
    >
      <TileGlyph spec={spec} size={size} agent={agent} />
      {spec.accent ? <i className="cga-logo-dot" style={{ background: spec.accent }} /> : null}
    </span>
  );
}

export function CodingAgentBadge({ state }: { state: CodingAgentState | string }) {
  const meta: CodingAgentStateMeta = stateMeta(state);
  return (
    <Badge tone={meta.tone} dot={meta.showDot !== false} className="cga-badge">
      {meta.label}
    </Badge>
  );
}

/* The branch chip shortens first; its full text is a data-tip for the one
   global tooltip layer (CLAUDE.md). */
export function CodingAgentBranch({ item }: { item: CodingAgentItem }) {
  const where = branchOrFolder(item);
  return (
    <span className="cga-branch" data-tip={where.title} aria-label={where.title}>
      <Ic name={where.branch ? "git-branch" : "folder"} size={12} />
      <span className="cga-branch-text">{where.text}</span>
    </span>
  );
}

/* A message the owner can meet (design screen 6). */
export function CodingAgentBanner({
  icon,
  title,
  text,
  action,
  tone,
}: {
  icon: string;
  title: string;
  text: string;
  action?: ReactNode;
  tone?: "amber" | "red";
}) {
  return (
    <div className={"cga-banner" + (tone ? " is-" + tone : "")} role="status">
      <span className="cga-banner-ico" aria-hidden="true">
        <Ic name={icon} size={16} />
      </span>
      <span className="cga-banner-body">
        <span className="cga-banner-title">{title}</span>
        <span className="cga-banner-text">{text}</span>
      </span>
      {action ? <span className="cga-banner-action">{action}</span> : null}
    </div>
  );
}
