import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { hasDeviceFeature, useOnlineDevices } from "../api/devices";
import { LaptopChip } from "../components/laptop-chip";
import { errorMessage } from "../api/client";
import { getKnowledgeGraph, getKnowledgePageDetail } from "../api/knowledge";
import type {
  KnowledgeGraph,
  KnowledgePageDetail,
  KnowledgeScopeStat,
} from "../api/knowledge";
import { Ic } from "../ui/icons";
import { useSheetDrag } from "../ui/sheet-drag";
import { Button, EmptyState, IconButton, SearchInput, Select, Skeleton } from "../ui/gr8r";
import { useAgentLabel } from "./agent-label";
import {
  askHref,
  chatsTitle,
  firstParagraph,
  isSourcePath,
  openHref,
  latestChange,
  makeScopeColors,
  pageHref,
  ScopeDot,
  scopeLabel,
  shortDate,
} from "./knowledge-shared";
import type { ScopeColors } from "./knowledge-shared";
import { refHref, typeLabel } from "./knowledge-model";
import { NoteBar, useShell } from "./knowledge-shell";

/* Spec 48 REQ-KGR-051, -052: the knowledge map. Agents are hub nodes, pages
   are dots in the agent's colour, [[links]] are lines. Hover or select a node
   to light up its neighbours; selecting a page opens its summary. */

export interface GraphNodeDatum {
  id: string;
  title: string;
  scope: string;
  kind: "hub" | "page" | "journal" | "source";
  degree: number;
  x?: number;
  y?: number;
}

export interface GraphLinkDatum {
  source: string | GraphNodeDatum;
  target: string | GraphNodeDatum;
  hub: boolean;
  faint: boolean; // to a hub or a journal
}

export interface GraphData {
  nodes: GraphNodeDatum[];
  links: GraphLinkDatum[];
  neighbors: Map<string, Set<string>>;
}

export const HUB_PREFIX = "hub:";

/* The pull of a link to a journal, next to a link between pages: a day of
   chats must not drag the unrelated topics it taught together. */
const JOURNAL_PULL = 0.15;

function originTitle(node: { id: string; title: string }, label: (scope: string) => string): string {
  const { deviceId, rawPath } = splitRemoteNodeID(node.id);
  const title = chatsTitle(rawPath, label);
  if (!title) return node.title;
  /* A linked laptop's title ends in " · <laptop>". */
  return title + (deviceId ? node.title.slice(node.title.lastIndexOf(" · ")) : "");
}

/* Hub nodes and hub edges are added on the client (API-KGR-001). Journals
   hang on the pages made from them, not on a hub; one that no page cites is
   left out (REQ-KGR-054). */
export function buildGraphData(
  graph: KnowledgeGraph,
  label: (scope: string) => string
): GraphData {
  const shown = graph.nodes.filter((node) => node.kind !== "journal" || node.degree > 0);
  /* An agent whose only notes are journals has no page to hold: no hub. */
  const used = new Set(shown.filter((node) => node.kind !== "journal").map((node) => node.scope));
  const nodes: GraphNodeDatum[] = graph.hubs.filter((hub) => used.has(hub.scope)).map((hub) => ({
    id: HUB_PREFIX + hub.scope,
    title: label(hub.scope),
    scope: hub.scope,
    kind: "hub",
    degree: hub.pages,
  }));
  const hubIds = new Set(nodes.map((node) => node.id));
  const ids = new Set<string>();
  const chats = new Set<string>();
  for (const node of shown) {
    ids.add(node.id);
    if (node.kind === "journal") chats.add(node.id);
    nodes.push({
      id: node.id,
      title: node.kind === "journal" ? originTitle(node, label) : node.title,
      scope: node.scope,
      kind: node.kind,
      degree: node.degree,
    });
  }
  const links: GraphLinkDatum[] = [];
  const neighbors = new Map<string, Set<string>>();
  const join = (a: string, b: string) => {
    if (!neighbors.has(a)) neighbors.set(a, new Set());
    if (!neighbors.has(b)) neighbors.set(b, new Set());
    neighbors.get(a)?.add(b);
    neighbors.get(b)?.add(a);
  };
  for (const node of shown) {
    const hub = HUB_PREFIX + node.scope;
    if (node.kind !== "journal" && hubIds.has(hub)) {
      links.push({ source: hub, target: node.id, hub: true, faint: true });
      join(hub, node.id);
    }
  }
  for (const edge of graph.edges) {
    if (ids.has(edge.source) && ids.has(edge.target) && edge.source !== edge.target) {
      links.push({ source: edge.source, target: edge.target, hub: false, faint: chats.has(edge.source) || chats.has(edge.target) });
      join(edge.source, edge.target);
    }
  }
  return { nodes, links, neighbors };
}

function linkEnd(end: string | GraphNodeDatum): string {
  return typeof end === "string" ? end : end.id;
}

function nodeRadius(node: GraphNodeDatum): number {
  if (node.kind === "hub") return 9;
  if (node.kind === "page") return 2.6 + Math.sqrt(Math.max(0, node.degree)) * 1.3;
  return node.kind === "source" ? 2.8 : 1.7;
}

interface Theme {
  text: string;
  text3: string;
  line: string;
  lineStrong: string;
  surface: string;
}

function readTheme(): Theme {
  const style = getComputedStyle(document.documentElement);
  const get = (name: string, fallback: string) =>
    style.getPropertyValue(name).trim() || fallback;
  return {
    text: get("--text", "#1D1C1A"),
    text3: get("--text-3", "#6B6760"),
    line: get("--border", "#E9E7E2"),
    lineStrong: get("--border-strong", "#D6D3CC"),
    surface: get("--surface", "#FFFFFF"),
  };
}

/* The force-graph instance, typed loosely: the module is loaded lazily and
   mocked in tests. */
interface GraphInstance {
  graphData(data: { nodes: GraphNodeDatum[]; links: GraphLinkDatum[] }): GraphInstance;
  width(value: number): GraphInstance;
  height(value: number): GraphInstance;
  zoom(): number;
  zoom(value: number, ms?: number): GraphInstance;
  zoomToFit(ms?: number, padding?: number): GraphInstance;
  centerAt(x?: number, y?: number, ms?: number): GraphInstance;
  nodeCanvasObject(fn: unknown): GraphInstance;
  linkColor(fn: unknown): GraphInstance;
  linkWidth(fn: unknown): GraphInstance;
  _destructor?: () => void;
  [key: string]: unknown;
}

function splitRemoteNodeID(id: string): { deviceId?: string; rawPath: string } {
  const m = /^(d_[0-9a-f]+):(.+)$/i.exec(id);
  if (m && m[1] && m[2]) {
    return { deviceId: m[1], rawPath: m[2] };
  }
  return { rawPath: id };
}

/* The summary of one page: the graph side panel on desktop and the bottom
   sheet on phones (REQ-KGR-051). */
export function PageSummary({
  path,
  colors,
  defaultAgent,
  onSelect,
  onClose,
}: {
  path: string;
  colors: ScopeColors;
  defaultAgent: string;
  onSelect: (path: string) => void;
  onClose: () => void;
}) {
  const { attach: sheetAttach, full: sheetFull, gripProps: sheetGrip } = useSheetDrag(onClose);
  const label = useAgentLabel();
  const onlineDevices = useOnlineDevices();
  const { deviceId, rawPath } = splitRemoteNodeID(path);
  const remoteDev = deviceId ? onlineDevices.find((d) => d.id === deviceId) : undefined;
  const remoteOffline = Boolean(deviceId && !remoteDev);
  const [doc, setDoc] = useState<KnowledgePageDetail | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    if (remoteOffline) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- clear stale remote node details immediately.
      setDoc(null);
      setError("");
      return undefined;
    }
    let alive = true;
    (deviceId ? getKnowledgePageDetail(rawPath, deviceId) : getKnowledgePageDetail(rawPath))
      .then((result) => {
        if (alive) {
          setDoc(result);
          setError("");
        }
      })
      .catch((failure) => {
        if (alive) {
          setDoc(null);
          setError(errorMessage(failure));
        }
      });
    return () => {
      alive = false;
    };
  }, [rawPath, deviceId, remoteOffline]);

  const scope = doc?.scope || "";
  const agent = scope && scope !== "shared" ? scope : defaultAgent;
  const summary = doc ? doc.description || firstParagraph(doc.markdown) : "";
  const change = doc ? latestChange(doc.markdown) : null;
  /* The words of the graph's legend, not the vault's folder names. */
  const nameOf = (file: string, title: string) => chatsTitle(file, label) || title;
  const allOut = doc?.links_out || [];
  const out = allOut.filter((link) => !isSourcePath(link.path));
  const incoming = doc?.links_in || [];
  /* Front matter sources are often written as [[path]]. */
  const sources = Array.from(
    new Set([
      ...(doc?.sources || []).map((item) =>
        item.replace(/^\s*\[\[/, "").replace(/\]\]\s*$/, "")
      ),
      ...allOut.filter((link) => isSourcePath(link.path)).map((link) => link.path.replace(/\.md$/, "")),
    ])
  );

  return (
    <aside ref={sheetAttach} className={"kg-panel" + (sheetFull ? " is-full" : "")} aria-label="Page summary" data-testid="graph-panel">
      {/* Phone only (CSS): drag up for the full height, down to close. */}
      <div className="kg-panel-grip sheet-grip" {...sheetGrip} />
      <div className="kg-panel-head">
        {remoteDev ? (
          <div style={{ display: "inline-flex", alignItems: "center", gap: 6, marginBottom: 4 }}>
            <LaptopChip name={remoteDev.name} />
            <span style={{ fontSize: 12, color: "var(--text-muted)" }}>Saved on {remoteDev.name}</span>
          </div>
        ) : null}
        {remoteOffline ? (
          <div style={{ fontSize: 12.5, color: "var(--text-muted)" }}>Remote device is offline.</div>
        ) : doc ? (
          <>
            <span className="kg-scope-chip" style={{ color: colors(scope) }}>
              <ScopeDot color={colors(scope)} />
              <span>{scopeLabel(scope, label)}</span>
            </span>
            {doc.type ? <span className="kg-type-chip">{typeLabel(doc.type)}</span> : null}
          </>
        ) : null}
        <IconButton icon="x" size="sm" label="Close" onClick={onClose} className="kg-panel-x" />
      </div>
      {error ? (
        <div className="alert danger" role="alert">
          <Ic name="circle-alert" size={15} />
          <span className="grow">{error}</span>
        </div>
      ) : !doc ? (
        <div className="knowledge-loading" aria-busy="true">
          <Skeleton width="70%" height={18} />
          <Skeleton width="45%" height={12} />
          <Skeleton width="100%" height={60} radius={8} />
        </div>
      ) : (
        <div className="kg-panel-body">
          <h2 className="kg-panel-title">{nameOf(doc.path, doc.title)}</h2>
          <p className="kg-panel-meta">
            {doc.updated ? "Updated " + shortDate(doc.updated) : doc.path}
          </p>
          {summary ? (
            <section className="kg-sec">
              <h3 className="kg-lbl">Summary</h3>
              <p className="kg-summary">{summary}</p>
            </section>
          ) : null}
          {change ? (
            <div className="kg-change">
              <span className="kg-change-h">Changed {change.since}</span>
              <span className="kg-change-l">
                <del>{change.old}</del>
                <Ic name="arrow-right" size={13} />
                <span>{change.current}</span>
              </span>
            </div>
          ) : null}
          <section className="kg-sec">
            <h3 className="kg-lbl">Links to · {out.length}</h3>
            {out.length === 0 ? (
              <p className="kg-none">No links yet.</p>
            ) : (
              <ul className="kg-links">
                {out.map((link) => (
                  <li key={link.path}>
                    <button type="button" onClick={() => onSelect(link.path)}>
                      <ScopeDot color={colors(link.scope)} />
                      <span className="trunc">{nameOf(link.path, link.title)}</span>
                      <span className="kg-links-scope">{link.scope}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>
          <section className="kg-sec">
            <h3 className="kg-lbl">Linked from · {incoming.length}</h3>
            {incoming.length === 0 ? (
              <p className="kg-none">No other note links here yet.</p>
            ) : (
              <ul className="kg-links">
                {incoming.map((link) => (
                  <li key={link.path}>
                    <button type="button" onClick={() => onSelect(link.path)} title={link.context}>
                      <ScopeDot color={colors(link.scope)} />
                      <span className="trunc">{nameOf(link.path, link.title)}</span>
                      <span className="kg-links-scope">{link.scope}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>
          {sources.length ? (
            <section className="kg-sec">
              <h3 className="kg-lbl">Learned from · {sources.length}</h3>
              <ul className="kg-learned">
                {sources.map((source) => (
                  <li key={source}>
                    <a href={openHref(source)}>{nameOf(source, source.replace(/^sources\//, ""))}</a>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}
        </div>
      )}
      {doc ? (
        <div className="kg-panel-acts">
          <Button variant="primary" icon="book-open" as="a" href={pageHref(doc.path, deviceId)}>
            Read note
          </Button>
          {agent ? (
            <Button variant="secondary" as="a" href={askHref(agent, doc.title)}>
              Ask {label(agent) || agent}
            </Button>
          ) : null}
        </div>
      ) : null}
    </aside>
  );
}

export function GraphTab({
  scopes,
  initialScope,
  initialPage,
  defaultAgent,
}: {
  scopes: KnowledgeScopeStat[];
  initialScope?: string;
  initialPage?: string;
  defaultAgent: string;
}) {
  const label = useAgentLabel();
  const onlineDevices = useOnlineDevices().filter((d) =>
    hasDeviceFeature(d, "knowledge")
  );
  const onlineKey = onlineDevices.map((d) => d.id).join(",");
  const [scope, setScope] = useState(initialScope || "all");
  /* REQ-KGR-054: one switch for the chats and files the pages came from. */
  const [origins, setOrigins] = useState(false);
  const [graph, setGraph] = useState<KnowledgeGraph | null>(null);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState(initialPage || "");
  const [hovered, setHovered] = useState("");
  const [query, setQuery] = useState("");
  const [notFound, setNotFound] = useState(false);
  const [ready, setReady] = useState(false);

  const colors = useMemo(
    () => makeScopeColors(scopes.map((item) => item.scope)),
    [scopes]
  );
  const labelOf = useCallback((s: string) => scopeLabel(s, label), [label]);

  useEffect(() => {
    let alive = true;
    const localPromise = getKnowledgeGraph(scope, origins, origins);
    if (onlineDevices.length === 0) {
      localPromise
        .then((result) => {
          if (alive) {
            setGraph(result);
            setError("");
          }
        })
        .catch((failure) => {
          if (alive) {
            setError(errorMessage(failure));
            setGraph((current) => current || null);
          }
        });
      return () => {
        alive = false;
      };
    }
    const remotePromises = onlineDevices.map((dev) =>
      getKnowledgeGraph(scope, origins, origins, dev.id)
        .then((g) => ({ dev, g }))
        .catch(() => null)
    );
    Promise.all([localPromise, ...remotePromises])
      .then(([localGraph, ...remotes]) => {
        if (!alive) return;
        const nodes = localGraph.nodes.slice();
        const hubs = localGraph.hubs.slice();
        const edges = localGraph.edges.slice();
        let pages = localGraph.counts.pages;
        let links = localGraph.counts.links;
        let broken = localGraph.counts.broken;
        let truncated = localGraph.truncated;
        for (const entry of remotes) {
          if (!entry) continue;
          const { dev, g } = entry;
          for (const n of g.nodes) {
            nodes.push({
              ...n,
              id: `${dev.id}:${n.id}`,
              title: `${n.title} · ${dev.name}`,
            });
          }
          for (const e of g.edges) {
            edges.push({
              source: `${dev.id}:${e.source}`,
              target: `${dev.id}:${e.target}`,
            });
          }
          pages += g.counts.pages;
          links += g.counts.links;
          broken += g.counts.broken;
          truncated = truncated || g.truncated;
        }
        setGraph({
          nodes,
          hubs,
          edges,
          counts: { pages, links, broken },
          truncated,
        });
        setError("");
      })
      .catch((failure) => {
        if (alive) {
          setError(errorMessage(failure));
          setGraph((current) => current || null);
        }
      });
    return () => {
      alive = false;
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, origins, onlineKey]);

  const data = useMemo(
    () => (graph ? buildGraphData(graph, labelOf) : null),
    [graph, labelOf]
  );

  /* Refs read by the canvas painters, so a hover does not rebuild the graph. */
  const containerRef = useRef<HTMLDivElement>(null);
  const instanceRef = useRef<GraphInstance | null>(null);
  const focusRef = useRef("");
  const selectedRef = useRef("");
  const dataRef = useRef<GraphData | null>(null);
  const themeRef = useRef<Theme | null>(null);
  const colorsRef = useRef<ScopeColors>(colors);
  const fittedRef = useRef(false);
  /* Layout effects run before the redraw effect below, so the painters see
     the current state. */
  useLayoutEffect(() => {
    focusRef.current = hovered || selected;
    selectedRef.current = selected;
    dataRef.current = data;
    colorsRef.current = colors;
  });

  const isLit = useCallback((id: string): boolean => {
    const focus = focusRef.current;
    if (!focus) return true;
    if (id === focus) return true;
    return Boolean(dataRef.current?.neighbors.get(focus)?.has(id));
  }, []);

  const paintNode = useCallback(
    (node: GraphNodeDatum, ctx: CanvasRenderingContext2D, scale: number) => {
      const theme = themeRef.current || readTheme();
      const color = colorsRef.current(node.scope);
      const r = nodeRadius(node);
      const lit = isLit(node.id);
      const x = node.x || 0;
      const y = node.y || 0;
      /* A journal stays faint until it, or a page made from it, is in focus. */
      ctx.globalAlpha = !lit ? 0.2 : node.kind === "journal" && !focusRef.current ? 0.45 : 1;
      if (node.kind === "hub") {
        ctx.beginPath();
        ctx.arc(x, y, r * 1.5, 0, 2 * Math.PI);
        ctx.fillStyle = color + "26";
        ctx.fill();
      }
      ctx.beginPath();
      if (node.kind === "source") {
        ctx.rect(x - r, y - r, r * 2, r * 2);
      } else {
        ctx.arc(x, y, r, 0, 2 * Math.PI);
      }
      if (node.kind === "journal") {
        ctx.lineWidth = 1 / scale + 0.6;
        ctx.strokeStyle = color;
        ctx.stroke();
      } else {
        ctx.fillStyle = color;
        ctx.fill();
      }
      if (node.id === selectedRef.current) {
        ctx.beginPath();
        ctx.arc(x, y, r + 3, 0, 2 * Math.PI);
        ctx.lineWidth = 1.6;
        ctx.strokeStyle = color;
        ctx.stroke();
      }
      if (node.kind === "hub") {
        ctx.fillStyle = "#FFFFFF";
        ctx.font = "600 " + r + "px Geist, Inter, sans-serif";
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        ctx.fillText((node.title || node.scope).slice(0, 1).toUpperCase(), x, y + 0.5);
      }
      const focus = focusRef.current;
      const near = Boolean(focus) && lit;
      const showLabel =
        node.kind === "hub" || node.id === focus || near || r * scale > 7;
      if (showLabel) {
        const size = (node.kind === "hub" ? 12.5 : node.id === focus ? 12 : 11) / scale;
        const weight = node.kind === "hub" || node.id === focus ? "600 " : "400 ";
        ctx.font = weight + size + "px Geist, Inter, sans-serif";
        ctx.textAlign = "center";
        ctx.textBaseline = "top";
        const ty = y + r * (node.kind === "hub" ? 1.5 : 1) + 2 / scale;
        const text = node.kind === "source" && node.id === focus ? "Your file: " + node.title : node.title;
        if (node.id === focus) {
          const width = ctx.measureText(text).width + 8 / scale;
          ctx.fillStyle = theme.surface;
          ctx.fillRect(x - width / 2, ty - 1 / scale, width, size + 4 / scale);
        }
        ctx.fillStyle = node.kind === "hub" || node.id === focus ? theme.text : theme.text3;
        ctx.fillText(text, x, ty);
      }
      ctx.globalAlpha = 1;
    },
    [isLit]
  );

  const paintArea = useCallback(
    (node: GraphNodeDatum, color: string, ctx: CanvasRenderingContext2D) => {
      ctx.fillStyle = color;
      ctx.beginPath();
      ctx.arc(node.x || 0, node.y || 0, nodeRadius(node) + 3, 0, 2 * Math.PI);
      ctx.fill();
    },
    []
  );

  const linkColor = useCallback((link: GraphLinkDatum) => {
    const theme = themeRef.current || readTheme();
    const focus = focusRef.current;
    const a = linkEnd(link.source);
    const b = linkEnd(link.target);
    if (focus && (a === focus || b === focus)) {
      const node = dataRef.current?.nodes.find((item) => item.id === focus);
      return colorsRef.current(node ? node.scope : "shared");
    }
    const base = link.faint ? theme.line : theme.lineStrong;
    return focus ? base + "55" : base;
  }, []);

  const linkWidth = useCallback((link: GraphLinkDatum) => {
    const focus = focusRef.current;
    const a = linkEnd(link.source);
    const b = linkEnd(link.target);
    return focus && (a === focus || b === focus) ? 1.8 : link.faint ? 0.6 : 1;
  }, []);

  const redraw = useCallback(() => {
    const instance = instanceRef.current;
    if (instance) {
      instance.nodeCanvasObject(paintNode);
      instance.linkColor(linkColor);
      instance.linkWidth(linkWidth);
    }
  }, [paintNode, linkColor, linkWidth]);

  /* Create the canvas once; force-graph is loaded on demand (design §4). */
  useEffect(() => {
    let alive = true;
    let observer: ResizeObserver | null = null;
    let themeWatch: MutationObserver | null = null;
    const element = containerRef.current;
    if (!element) return undefined;
    themeRef.current = readTheme();
    import("force-graph")
      .then((module) => {
        if (!alive || !element) return;
        const ForceGraph = module.default as unknown as new (el: HTMLElement) => GraphInstance;
        const instance = new ForceGraph(element);
        const methods = instance as unknown as Record<string, ((...args: unknown[]) => unknown) | undefined>;
        const call = (name: string, ...args: unknown[]): unknown => methods[name]?.(...args);
        call("nodeId", "id");
        call("nodeLabel", () => "");
        call("nodeCanvasObject", paintNode);
        call("nodePointerAreaPaint", paintArea);
        call("linkColor", linkColor);
        call("linkWidth", linkWidth);
        call("cooldownTicks", 160);
        call("onNodeHover", (node: GraphNodeDatum | null) => {
          setHovered(node ? node.id : "");
          element.style.cursor = node ? "pointer" : "";
        });
        call("onNodeClick", (node: GraphNodeDatum) => {
          if (node.kind === "hub") {
            setScope(node.scope);
            setSelected("");
          } else if (node.id.startsWith("sources/")) {
            window.location.hash = openHref(node.id);
          } else {
            setSelected(node.id);
          }
        });
        call("onBackgroundClick", () => setSelected(""));
        call("onEngineStop", () => {
          if (!fittedRef.current) {
            fittedRef.current = true;
            instance.zoomToFit(400, 48);
          }
        });
        const charge = (call("d3Force", "charge") as { strength?: (v: number) => void } | undefined);
        charge?.strength?.(-60);
        type LinkStrength = (link: GraphLinkDatum, index: number, links: GraphLinkDatum[]) => number;
        const linkForce = call("d3Force", "link") as
          | { strength?: { (): LinkStrength; (fn: LinkStrength): unknown } }
          | undefined;
        const pull = linkForce?.strength?.();
        if (pull) {
          linkForce?.strength?.((link, index, links) => {
            return pull(link, index, links) * (link.faint && !link.hub ? JOURNAL_PULL : 1);
          });
        }
        /* A gentle pull to the centre keeps separate clusters (an agent with
           no links to the others) on screen. */
        let pulled: GraphNodeDatum[] = [];
        const gravity = Object.assign(
          (alpha: number) => {
            for (const node of pulled) {
              const item = node as GraphNodeDatum & { vx?: number; vy?: number };
              item.vx = (item.vx || 0) - (item.x || 0) * 0.06 * alpha;
              item.vy = (item.vy || 0) - (item.y || 0) * 0.06 * alpha;
            }
          },
          { initialize: (nodes: GraphNodeDatum[]) => { pulled = nodes; } }
        );
        call("d3Force", "gravity", gravity);
        instanceRef.current = instance;
        const resize = () => {
          const rect = element.getBoundingClientRect();
          instance.width(Math.max(200, rect.width));
          instance.height(Math.max(240, rect.height));
        };
        resize();
        if (typeof ResizeObserver !== "undefined") {
          observer = new ResizeObserver(resize);
          observer.observe(element);
        }
        if (typeof MutationObserver !== "undefined") {
          themeWatch = new MutationObserver(() => {
            themeRef.current = readTheme();
          });
          themeWatch.observe(document.documentElement, {
            attributes: true,
            attributeFilter: ["data-theme", "class"],
          });
        }
        if (dataRef.current) {
          instance.graphData({
            nodes: dataRef.current.nodes,
            links: dataRef.current.links,
          });
        }
        setReady(true);
      })
      .catch((failure) => {
        if (alive) setError(errorMessage(failure));
      });
    return () => {
      alive = false;
      observer?.disconnect();
      themeWatch?.disconnect();
      const instance = instanceRef.current;
      instanceRef.current = null;
      instance?._destructor?.();
      element.innerHTML = "";
    };
    // The painters read refs; the instance is created once per mount.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  /* New data: hand it to the canvas and fit once the layout settles. */
  useEffect(() => {
    const instance = instanceRef.current;
    if (instance && data) {
      fittedRef.current = false;
      instance.graphData({ nodes: data.nodes, links: data.links });
    }
  }, [data, ready]);

  useEffect(() => {
    redraw();
  }, [hovered, selected, redraw]);

  function focusNode(id: string) {
    if (id.startsWith("sources/")) {
      window.location.hash = openHref(id);
      return;
    }
    const instance = instanceRef.current;
    const node = data?.nodes.find((item) => item.id === id);
    setSelected(id);
    if (instance && node && node.x !== undefined && node.y !== undefined) {
      instance.centerAt(node.x, node.y, 500);
      instance.zoom(Math.max(2.2, instance.zoom()), 500);
    }
  }

  function search(text: string) {
    const needle = text.trim().toLowerCase();
    if (!needle || !data) {
      setNotFound(false);
      return;
    }
    const match =
      data.nodes.find((node) => node.kind !== "hub" && node.title.toLowerCase() === needle) ||
      data.nodes.find((node) => node.kind !== "hub" && node.title.toLowerCase().includes(needle));
    setNotFound(!match);
    if (match) {
      focusNode(match.id);
    }
  }

  function onSearchKey(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === "Enter") {
      event.preventDefault();
      search(query);
    }
  }

  function zoomBy(factor: number) {
    const instance = instanceRef.current;
    if (instance) instance.zoom(instance.zoom() * factor, 250);
  }

  const counts = graph?.counts;
  const hubs = data?.nodes.filter((node) => node.kind === "hub") || [];
  const empty = graph !== null && graph.nodes.length === 0;
  const few = graph !== null && graph.nodes.length > 0 && (counts?.pages || 0) < 3;

  const { phone } = useShell();
  const countText = counts
    ? counts.pages + (counts.pages === 1 ? " page" : " pages") + " · " + counts.links +
      (counts.links === 1 ? " link" : " links") +
      (counts.broken ? " · " + counts.broken + " broken" : "") +
      (graph?.truncated ? " · showing the most linked" : "")
    : "";

  return (
    <>
      <section className="kn-view kn-graph">
        {phone ? (
          <NoteBar
            crumbs={[{ label: "Graph" }]}
            back={{ label: "Notes", href: refHref({ kind: "files" }) }}
          />
        ) : null}
        <div className="kn-bar kn-graph-bar">
          <Select
            size="sm"
            aria-label="Notes in the graph"
            value={scope}
            onChange={(value) => {
              setScope(value);
              setSelected("");
            }}
            options={[
              { value: "all", label: "All notes" },
              ...scopes.map((item) => ({
                value: item.scope,
                label: scopeLabel(item.scope, label) + " · " + item.pages,
              })),
            ]}
          />
          <button
            type="button"
            className="kn-toggle"
            aria-pressed={origins}
            data-tip="Show the chats and files each topic came from"
            onClick={() => setOrigins(!origins)}
          >
            Origins
          </button>
          <SearchInput
            size="sm"
            kbd={null}
            placeholder="Find in graph"
            aria-label="Find in graph"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setNotFound(false);
            }}
            onKeyDown={onSearchKey}
            wrapClassName="kn-graph-search"
          />
          {countText ? <span className="kn-quiet kn-graph-n">{countText}</span> : null}
        </div>
        {error ? (
          <div className="alert danger" role="alert">
            <Ic name="circle-alert" size={15} />
            <span className="grow">{error}</span>
          </div>
        ) : null}
        <div className="kg-canvas-wrap">
          <div ref={containerRef} className="kg-canvas" data-testid="graph-canvas" />
          {graph === null && !error ? (
            <div className="kg-overlay-center" aria-busy="true">
              <span className="sr">Loading graph…</span>
              <Skeleton width={160} height={12} />
            </div>
          ) : null}
          {empty ? (
            <div className="kg-overlay-center">
              <EmptyState
                icon="share-2"
                title="No pages yet"
                text="Pages appear as agents learn from their chats. The map fills in after the nightly run."
              />
            </div>
          ) : null}
          {few ? (
            <p className="kg-few">
              The map grows as agents learn. {counts?.pages} {counts?.pages === 1 ? "page" : "pages"} so far.
            </p>
          ) : null}
          {notFound ? <p className="kg-few">No page matches “{query}”.</p> : null}
          {hubs.length || origins ? (
            <div className="kg-legend" aria-label="Legend">
              {hubs.length ? (
                <div className="kg-legend-scopes">
                  {hubs.map((hub) => (
                    <span key={hub.scope}>
                      <ScopeDot color={colors(hub.scope)} />
                      {scopeLabel(hub.scope, label)}
                    </span>
                  ))}
                </div>
              ) : null}
              {origins ? (
                <ul className="kg-legend-kinds">
                  <li>
                    <span className="kg-dot kg-dot-full" aria-hidden="true" />
                    <span><strong>Topic</strong> what Lana knows</span>
                  </li>
                  <li>
                    <span className="kg-dot kg-dot-ring" aria-hidden="true" />
                    <span><strong>From your chats</strong> daily notes Lana wrote from your conversations</span>
                  </li>
                  <li>
                    <span className="kg-dot kg-dot-square" aria-hidden="true" />
                    <span><strong>Your files</strong> documents and links you saved</span>
                  </li>
                </ul>
              ) : null}
            </div>
          ) : null}
          <div className="kg-zoom" role="group" aria-label="Zoom">
            <IconButton icon="plus" size="sm" label="Zoom in" onClick={() => zoomBy(1.4)} />
            <IconButton icon="minus" size="sm" label="Zoom out" onClick={() => zoomBy(1 / 1.4)} />
            <IconButton
              icon="maximize-2"
              size="sm"
              label="Fit to screen"
              onClick={() => instanceRef.current?.zoomToFit(400, 48)}
            />
          </div>
        </div>
      </section>
        {selected && !selected.startsWith(HUB_PREFIX) ? (
          <PageSummary
            key={selected}
            path={selected}
            colors={colors}
            defaultAgent={defaultAgent}
            onSelect={focusNode}
            onClose={() => setSelected("")}
          />
        ) : null}
    </>
  );
}
