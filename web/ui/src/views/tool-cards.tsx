import type { ReactElement } from "react";
import { pageHref } from "./knowledge-shared";

/* Structured React cards for priority tool results (Phase 2).
   ToolOutput.Output remains the persisted source of truth; Meta only drives
   this optional presentation layer. Any tool without a card or missing valid
   Meta returns null so StepRow falls back to its raw code block. */

type MetaMap = Record<string, unknown>;

function asObject(value: unknown): MetaMap | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return null;
  }
  return value as MetaMap;
}

function asArray(value: unknown): unknown[] {
  return Array.isArray(value) ? value : [];
}

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function num(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function formatDuration(ms: number): string {
  if (!(ms > 0)) {
    return "";
  }
  if (ms < 1000) {
    return `${Math.round(ms)}ms`;
  }
  const sec = ms / 1000;
  if (sec < 60) {
    return `${sec.toFixed(sec < 10 ? 1 : 0)}s`;
  }
  const min = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return `${min}m ${rem}s`;
}

function formatTime(ms: number): string {
  if (!(ms > 0)) {
    return "";
  }
  try {
    return new Date(ms).toLocaleString(undefined, {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    });
  } catch {
    return "";
  }
}

function statusTone(status: string): string {
  switch (status.toLowerCase()) {
    case "succeeded":
    case "success":
    case "active":
    case "ok":
      return "ok";
    case "failed":
    case "error":
      return "err";
    case "running":
    case "waiting":
      return "run";
    default:
      return "muted";
  }
}

function openHash(href: string): void {
  if (typeof window !== "undefined") {
    window.location.hash = href;
  }
}

function KnowledgeSearchCard({ meta }: { meta: MetaMap }): ReactElement | null {
  if (str(meta.kind) !== "knowledge_search") {
    return null;
  }
  const results = asArray(meta.results)
    .map(asObject)
    .filter((entry): entry is MetaMap => entry !== null && Boolean(str(entry.path)));
  const query = str(meta.query);

  if (results.length === 0) {
    return (
      <div className="tc-card tc-empty" data-tool-card="knowledge_search">
        No knowledge pages matched{query ? ` "${query}"` : ""}.
      </div>
    );
  }

  return (
    <div className="tc-list" data-tool-card="knowledge_search">
      {results.map((item, idx) => {
        const path = str(item.path);
        const title = str(item.title) || path.replace(/^.*\//, "").replace(/\.md$/i, "");
        const scope = str(item.scope);
        const type = str(item.type);
        const heading = str(item.heading);
        const snippet = str(item.snippet) || str(item.description);
        const href = pageHref(path);
        return (
          <div className="tc-card" key={`${path}-${idx}`}>
            <div className="tc-head">
              <strong className="tc-title">{title}</strong>
              {scope ? <span className="tc-badge">{scope}</span> : null}
              {type ? <span className="tc-badge">{type}</span> : null}
              <button
                type="button"
                className="tc-open"
                onClick={() => openHash(href)}
              >
                Open page
              </button>
            </div>
            <div className="tc-path">
              <code>{path}</code>
              {heading ? <span> · {heading}</span> : null}
            </div>
            {snippet ? <p className="tc-snippet">{snippet}</p> : null}
          </div>
        );
      })}
    </div>
  );
}

function SessionSearchCard({ meta }: { meta: MetaMap }): ReactElement | null {
  if (str(meta.kind) !== "session_search") {
    return null;
  }
  const mode = str(meta.mode);
  if (mode === "window") {
    const sessionId = str(meta.session_id);
    const title = str(meta.title) || sessionId || "Session";
    const agent = str(meta.agent);
    const rows = asArray(meta.rows)
      .map(asObject)
      .filter((entry): entry is MetaMap => entry !== null);
    const aroundSeq = num(meta.around_seq);
    return (
      <div className="tc-card" data-tool-card="session_search">
        <div className="tc-head">
          <strong className="tc-title">{title}</strong>
          {agent ? <span className="tc-badge">{agent}</span> : null}
          {sessionId ? (
            <button
              type="button"
              className="tc-open"
              onClick={() => openHash(`#/sessions/${encodeURIComponent(sessionId)}`)}
            >
              Open session
            </button>
          ) : null}
        </div>
        <div className="tc-rows">
          {rows.slice(0, 6).map((row, idx) => {
            const seq = num(row.seq);
            const active = seq > 0 && seq === aroundSeq;
            return (
              <div className={"tc-msg" + (active ? " is-hit" : "")} key={`${seq}-${idx}`}>
                <span className="tc-role">{str(row.role)}</span>
                <span className="tc-snippet">{str(row.text)}</span>
              </div>
            );
          })}
        </div>
      </div>
    );
  }

  const results = asArray(meta.results)
    .map(asObject)
    .filter((entry): entry is MetaMap => entry !== null && Boolean(str(entry.session_id)));
  const query = str(meta.query);

  if (results.length === 0) {
    return (
      <div className="tc-card tc-empty" data-tool-card="session_search">
        No past sessions matched{query ? ` "${query}"` : ""}.
      </div>
    );
  }

  return (
    <div className="tc-list" data-tool-card="session_search">
      {results.map((item, idx) => {
        const sessionId = str(item.session_id);
        const title = str(item.title) || sessionId;
        const agent = str(item.agent);
        const channel = str(item.channel);
        const snippet = str(item.snippet);
        const when = formatTime(num(item.created_at));
        return (
          <div className="tc-card" key={`${sessionId}-${idx}`}>
            <div className="tc-head">
              <strong className="tc-title">{title}</strong>
              {agent ? <span className="tc-badge">{agent}</span> : null}
              {channel ? <span className="tc-badge">{channel}</span> : null}
              <button
                type="button"
                className="tc-open"
                onClick={() => openHash(`#/sessions/${encodeURIComponent(sessionId)}`)}
              >
                Open session
              </button>
            </div>
            {when ? <div className="tc-path">{when}</div> : null}
            {snippet ? <p className="tc-snippet">{snippet}</p> : null}
          </div>
        );
      })}
    </div>
  );
}

function WorkflowCard({ meta }: { meta: MetaMap }): ReactElement | null {
  const kind = str(meta.kind);
  if (kind === "workflow_list") {
    const workflows = asArray(meta.workflows)
      .map(asObject)
      .filter((entry): entry is MetaMap => entry !== null && Boolean(str(entry.id)));
    if (workflows.length === 0) {
      return (
        <div className="tc-card tc-empty" data-tool-card="workflow">
          No workflows found.
        </div>
      );
    }
    return (
      <div className="tc-list" data-tool-card="workflow">
        {workflows.map((wf) => {
          const id = str(wf.id);
          const name = str(wf.name) || id;
          const status = str(wf.status);
          const lastRun = asObject(wf.last_run);
          return (
            <div className="tc-card" key={id}>
              <div className="tc-head">
                <strong className="tc-title">{name}</strong>
                {status ? (
                  <span className={`tc-badge tc-tone-${statusTone(status)}`}>{status}</span>
                ) : null}
                <button
                  type="button"
                  className="tc-open"
                  onClick={() => openHash(`#/workflows/${encodeURIComponent(id)}`)}
                >
                  Open workflow
                </button>
              </div>
              {lastRun ? (
                <div className="tc-path">
                  Last run #{num(lastRun.number)} · {str(lastRun.status)}
                  {num(lastRun.duration_ms) > 0
                    ? ` · ${formatDuration(num(lastRun.duration_ms))}`
                    : ""}
                </div>
              ) : null}
            </div>
          );
        })}
      </div>
    );
  }

  if (kind !== "workflow_run") {
    return null;
  }

  const workflowId = str(meta.workflow_id);
  const runId = str(meta.run_id);
  const number = num(meta.number);
  const status = str(meta.status) || "unknown";
  const trigger = str(meta.trigger);
  const duration = formatDuration(num(meta.duration_ms));
  const error = str(meta.error);
  const nodes = asArray(meta.nodes)
    .map(asObject)
    .filter((entry): entry is MetaMap => entry !== null);
  const runRef = number > 0 ? String(number) : runId;

  return (
    <div className="tc-card" data-tool-card="workflow">
      <div className="tc-head">
        <strong className="tc-title">
          Workflow run{number > 0 ? ` #${number}` : ""}
        </strong>
        <span className={`tc-badge tc-tone-${statusTone(status)}`}>{status}</span>
        {trigger ? <span className="tc-badge">{trigger}</span> : null}
        {duration ? <span className="tc-meta">{duration}</span> : null}
        {workflowId && runRef ? (
          <button
            type="button"
            className="tc-open"
            onClick={() =>
              openHash(
                `#/workflows/${encodeURIComponent(workflowId)}/runs/${encodeURIComponent(runRef)}`
              )
            }
          >
            Open run
          </button>
        ) : null}
      </div>
      {error ? <p className="tc-error">{error}</p> : null}
      {nodes.length > 0 ? (
        <ul className="tc-nodes">
          {nodes.map((node, idx) => {
            const nodeStatus = str(node.status);
            const nodeDuration = formatDuration(num(node.duration_ms));
            return (
              <li key={`${str(node.id)}-${idx}`}>
                <span className={`tc-dot tc-tone-${statusTone(nodeStatus)}`} />
                <span className="tc-node-name">{str(node.node) || str(node.id)}</span>
                <span className="tc-node-status">{nodeStatus}</span>
                {nodeDuration ? <span className="tc-meta">{nodeDuration}</span> : null}
              </li>
            );
          })}
        </ul>
      ) : null}
    </div>
  );
}

type ToolCardRenderer = (props: { meta: MetaMap }) => ReactElement | null;

export const TOOL_CARD_REGISTRY: Record<string, ToolCardRenderer> = {
  knowledge_search: KnowledgeSearchCard,
  session_search: SessionSearchCard,
  workflow: WorkflowCard,
};

/* Strips an optional mcp__<server>__ prefix so MCP-bridged calls in Claude
   Code, Codex, and AGY panes match the same card registry. */
export function normalizeToolName(name: string): string {
  const raw = String(name || "").trim();
  const match = raw.match(/^mcp__[^_]+__(.+)$/);
  return match ? match[1] || raw : raw;
}

/* Resolves structured card metadata for a Workbench chat tool result (Claude
   Code, Codex, or AGY): prefers explicit result.meta, else accepts a JSON
   result.text that already matches a registered card shape. */
export function workbenchToolMeta(
  name: string,
  result?: { text?: string; meta?: Record<string, unknown>; is_error?: boolean } | null
): { name: string; meta: Record<string, unknown> } | null {
  if (!result || result.is_error) {
    return null;
  }
  const baseName = normalizeToolName(name);
  if (!TOOL_CARD_REGISTRY[baseName]) {
    return null;
  }
  if (result.meta && typeof result.meta === "object" && !Array.isArray(result.meta)) {
    return { name: baseName, meta: result.meta };
  }
  const text = (result.text || "").trim();
  if (!text.startsWith("{")) {
    return null;
  }
  try {
    const parsed: unknown = JSON.parse(text);
    const obj = asObject(parsed);
    if (!obj) {
      return null;
    }
    if (obj.meta && typeof obj.meta === "object" && !Array.isArray(obj.meta)) {
      return { name: baseName, meta: obj.meta as Record<string, unknown> };
    }
    if (str(obj.kind)) {
      return { name: baseName, meta: obj };
    }
    if (baseName === "workflow" && Array.isArray(obj.workflows)) {
      return { name: baseName, meta: { ...obj, kind: "workflow_list" } };
    }
    if (baseName === "workflow" && str(obj.id) && str(obj.status)) {
      return {
        name: baseName,
        meta: {
          kind: "workflow_run",
          run_id: obj.id,
          number: obj.number,
          status: obj.status,
          trigger: obj.trigger,
          duration_ms: obj.duration_ms,
          error: obj.error,
          nodes: obj.nodes,
        },
      };
    }
  } catch {
    return null;
  }
  return null;
}

export function ToolResultCard({
  name,
  meta,
}: {
  name: string;
  meta: unknown;
}): ReactElement | null {
  const renderer = TOOL_CARD_REGISTRY[normalizeToolName(name)];
  const parsed = asObject(meta);
  if (!renderer || !parsed) {
    return null;
  }
  return renderer({ meta: parsed });
}
