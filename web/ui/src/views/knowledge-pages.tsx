import { useCallback, useEffect, useMemo, useState } from "react";
import { hasDeviceFeature, useOnlineDevices } from "../api/devices";
import { LaptopChip } from "../components/laptop-chip";
import { errorMessage } from "../api/client";
import {
  getKnowledgeGraph,
  getKnowledgePageDetail,
  getKnowledgePages,
} from "../api/knowledge";
import type {
  KnowledgePageDetail,
  KnowledgePageInfo,
  KnowledgeScopeStat,
} from "../api/knowledge";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import { Button, EmptyState, SearchInput, Select, Skeleton } from "../ui/gr8r";
import { useAgentLabel } from "./agent-label";
import { ScopeChips } from "./knowledge-graph";
import {
  askHref,
  displayTitle,
  journalTitle,
  knowledgeHref,
  makeScopeColors,
  openHref,
  pageBody,
  pageHref,
  plainLinks,
  ScopeDot,
  scopeLabel,
  shortDate,
} from "./knowledge-shared";
import type { ScopeColors } from "./knowledge-shared";

/* Spec 48 REQ-KGR-053: the page list and a reader. [[links]] in a page open
   the linked page in the reader. */

const SEARCH_DELAY_MS = 250;

type SortKey = "updated" | "title" | "links";

function sortPages(
  pages: KnowledgePageInfo[],
  sort: SortKey,
  degrees: Map<string, number> | null
): KnowledgePageInfo[] {
  const list = pages.slice();
  if (sort === "title") {
    list.sort((a, b) => a.title.localeCompare(b.title));
  } else if (sort === "links" && degrees) {
    list.sort((a, b) => (degrees.get(b.path) || 0) - (degrees.get(a.path) || 0));
  } else {
    list.sort((a, b) => (b.mtime || 0) - (a.mtime || 0) || b.updated.localeCompare(a.updated));
  }
  return list;
}

/* The target of a [[link]] as the reader resolves it: through the page's
   resolved links first (API-KGR-002), then as a vault path. */
function resolveTarget(doc: KnowledgePageDetail, target: string): string {
  const needle = target.trim().toLowerCase();
  for (const link of doc.links_out || []) {
    const path = link.path.toLowerCase();
    if (
      link.title.toLowerCase() === needle ||
      path === needle ||
      path === needle + ".md"
    ) {
      return link.path;
    }
  }
  return "";
}

type TaggedKnowledgePage = KnowledgePageInfo & {
  deviceId?: string;
  deviceName?: string;
};

export function PageReader({
  path,
  colors,
  defaultAgent,
  deviceId,
  deviceName,
}: {
  path: string;
  colors: ScopeColors;
  defaultAgent: string;
  deviceId?: string;
  deviceName?: string;
}) {
  const label = useAgentLabel();
  const [doc, setDoc] = useState<KnowledgePageDetail | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    (deviceId ? getKnowledgePageDetail(path, deviceId) : getKnowledgePageDetail(path))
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
  }, [path, deviceId]);

  /* A stable renderer so Markdown re-parses only when the page changes rather
     than on every parent update. */
  const renderLink = useCallback(
    (target: string, written: string) => {
      const resolved = doc ? resolveTarget(doc, target) : "";
      const text =
        written === target ? journalTitle(target, label) || written : written;
      if (!deviceId && target.startsWith("sources/")) return <a href={openHref(target)}>{text}</a>;
      if (!resolved) {
        return (
          <span className="kg-wikilink is-broken" title="No page with this title yet">
            {text}
          </span>
        );
      }
      return (
        <a className="kg-wikilink" href={pageHref(resolved)}>
          {text}
        </a>
      );
    },
    [doc, label, deviceId]
  );

  if (error) {
    return (
      <div className="kg-reader">
        <div className="alert danger" role="alert">
          <Ic name="circle-alert" size={15} />
          <span className="grow">{error}</span>
        </div>
      </div>
    );
  }
  if (!doc) {
    return (
      <div className="kg-reader knowledge-loading" aria-busy="true">
        <span className="sr">Loading page…</span>
        <Skeleton width="40%" height={12} />
        <Skeleton width="60%" height={26} />
        <Skeleton width="100%" height={80} radius={8} />
      </div>
    );
  }
  const scope = doc.scope;
  const agent = scope && scope !== "shared" ? scope : defaultAgent;
  const incoming = doc.links_in || [];
  const originals = deviceId ? [] : (doc.sources || []).filter((item) => item.startsWith("sources/"));
  return (
    <article className="kg-reader" aria-label={displayTitle(doc.path, doc.title, label)}>
      <div className="kg-reader-top">
        <code className="mono kg-reader-path trunc">{doc.path}</code>
        {deviceName ? (
          <span className="kg-row-meta" style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
            <LaptopChip name={deviceName} />
            <span>Saved on {deviceName}</span>
          </span>
        ) : null}
        <div className="kg-reader-acts">
          <Button
            variant="secondary"
            size="sm"
            icon="share-2"
            as="a"
            href={knowledgeHref({ tab: "graph", page: doc.path })}
          >
            Show in graph
          </Button>
          {agent ? (
            <Button variant="secondary" size="sm" as="a" href={askHref(agent, doc.title)}>
              Ask {label(agent) || agent}
            </Button>
          ) : null}
        </div>
      </div>
      <h2 className="kg-reader-title">{displayTitle(doc.path, doc.title, label)}</h2>
      <div className="kg-reader-meta">
        <span className="kg-scope-chip" style={{ color: colors(scope) }}>
          <ScopeDot color={colors(scope)} />
          <span>{scopeLabel(scope, label)}</span>
        </span>
        {doc.type ? <span className="kg-type-chip">{doc.type}</span> : null}
        <span>
          {doc.updated ? "Updated " + shortDate(doc.updated) : ""}
          {doc.sources && doc.sources.length
            ? (doc.updated ? " · " : "") +
              "learned from " +
              doc.sources.length +
              (doc.sources.length === 1 ? " source" : " sources")
            : ""}
        </span>
      </div>
      <div className="kg-reader-body knowledge-report">
        <Markdown text={pageBody(doc.markdown)} wikiLink={renderLink} />
      </div>
      {originals.length > 0 && (
        <section className="kg-backlinks">
          <h3 className="kg-lbl">Original sources</h3>
          <ul>{originals.map((path) => <li key={path}><a className="kg-backlink" href={openHref(path)}>{path.slice(8)}</a></li>)}</ul>
        </section>
      )}
      <section className="kg-backlinks">
        <h3 className="kg-lbl">Linked from · {incoming.length}</h3>
        {incoming.length === 0 ? (
          <p className="kg-none">No other page links here yet.</p>
        ) : (
          <ul>
            {incoming.map((link) => (
              <li key={link.path}>
                <a href={pageHref(link.path)} className="kg-backlink">
                  <span className="kg-backlink-t">
                    <ScopeDot color={colors(link.scope)} />
                    {displayTitle(link.path, link.title, label)}
                  </span>
                  {link.context ? <span className="kg-backlink-c">{plainLinks(link.context)}</span> : null}
                </a>
              </li>
            ))}
          </ul>
        )}
      </section>
    </article>
  );
}

export function PagesTab({
  scopes,
  initialScope,
  page,
  open,
  defaultAgent,
}: {
  scopes: KnowledgeScopeStat[];
  initialScope?: string;
  page?: string;
  open?: string;
  defaultAgent: string;
}) {
  const label = useAgentLabel();
  const onlineDevices = useOnlineDevices().filter((d) =>
    hasDeviceFeature(d, "knowledge")
  );
  const onlineKey = onlineDevices.map((d) => d.id).join(",");
  const [scope, setScope] = useState(initialScope || "all");
  const [query, setQuery] = useState("");
  const [debounced, setDebounced] = useState("");
  const [sort, setSort] = useState<SortKey>("updated");
  const [pages, setPages] = useState<TaggedKnowledgePage[] | null>(null);
  const [selectedDevice, setSelectedDevice] = useState<{ id: string; name: string } | null>(null);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState("");
  const [degrees, setDegrees] = useState<Map<string, number> | null>(null);
  const [resolvedOpen, setResolvedOpen] = useState("");
  const colors = useMemo(() => makeScopeColors(scopes.map((item) => item.scope)), [scopes]);
  const onlineNameById = useMemo(
    () => new Map(onlineDevices.map((d) => [d.id, d.name])),
    [onlineDevices]
  );
  const activeRemoteDevice = useMemo(() => {
    if (!selectedDevice) return null;
    const found = onlineDevices.find((d) => d.id === selectedDevice.id);
    return found ? { id: found.id, name: found.name } : null;
  }, [selectedDevice, onlineDevices]);
  const remoteWentOffline = selectedDevice !== null && activeRemoteDevice === null;
  const current = remoteWentOffline ? "" : page || resolvedOpen;

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(query), SEARCH_DELAY_MS);
    return () => clearTimeout(timer);
  }, [query]);

  useEffect(() => {
    let alive = true;
    const localPromise = getKnowledgePages(scope, debounced, 500);
    const remotePromises = onlineDevices.map((dev) =>
      getKnowledgePages(scope, debounced, 200, dev.id)
        .then((res) =>
          (Array.isArray(res.pages) ? res.pages : []).map((p): TaggedKnowledgePage => ({
            ...p,
            deviceId: dev.id,
            deviceName: dev.name,
          }))
        )
        .catch(() => [] as TaggedKnowledgePage[])
    );
    Promise.all([localPromise, ...remotePromises])
      .then(([localRes, ...remotes]) => {
        if (!alive) return;
        const localPages: TaggedKnowledgePage[] = Array.isArray(localRes.pages)
          ? localRes.pages
          : [];
        const merged = [...localPages, ...remotes.flat()];
        setPages(merged);
        setTotal((Number(localRes.total) || 0) + remotes.reduce((acc, r) => acc + r.length, 0));
        setError("");
      })
      .catch((failure) => {
        if (!alive) return;
        setPages([]);
        setTotal(0);
        setError(errorMessage(failure));
      });
    return () => {
      alive = false;
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, debounced, onlineKey]);

  /* "Most linked" needs the graph degrees (API-KGR-001). */
  useEffect(() => {
    if (sort !== "links") return undefined;
    let alive = true;
    getKnowledgeGraph(scope)
      .then((graph) => {
        if (alive) setDegrees(new Map(graph.nodes.map((node) => [node.id, node.degree])));
      })
      .catch(() => {
        if (alive) setDegrees(new Map());
      });
    return () => {
      alive = false;
    };
  }, [sort, scope]);

  /* ?open= carries a [[target]] from the log: a path when it has a slash,
     else a title found through the page search. */
  useEffect(() => {
    if (page || !open) return undefined;
    let alive = true;
    const target = open.trim();
    if (target.includes("/")) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- a path needs no lookup.
      setResolvedOpen(target.toLowerCase().endsWith(".md") ? target : target + ".md");
      return undefined;
    }
    getKnowledgePages("all", target, 20)
      .then((result) => {
        if (!alive) return;
        const list = Array.isArray(result.pages) ? result.pages : [];
        const exact = list.find((item) => item.title.toLowerCase() === target.toLowerCase());
        setResolvedOpen((exact || list[0])?.path || "");
      })
      .catch(() => {
        if (alive) setResolvedOpen("");
      });
    return () => {
      alive = false;
    };
  }, [open, page]);

  const sorted = useMemo(() => {
    if (!pages) return null;
    const hydrated = pages.map((p) => {
      const liveName = p.deviceId ? onlineNameById.get(p.deviceId) : undefined;
      return liveName && liveName !== p.deviceName ? { ...p, deviceName: liveName } : p;
    });
    return sortPages(hydrated, sort, degrees) as TaggedKnowledgePage[];
  }, [pages, sort, degrees, onlineNameById]);

  return (
    <div className={"kg-tab kg-pages-tab" + (current ? " has-page" : "")}>
      <div className="kg-toolbar">
        <SearchInput
          size="sm"
          kbd={null}
          placeholder="Search pages"
          aria-label="Filter pages"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          wrapClassName="kg-search"
        />
        <ScopeChips scopes={scopes} value={scope} onChange={setScope} colors={colors} />
        <div className="kg-sort">
          <Select
            size="sm"
            aria-label="Sort pages"
            value={sort}
            onChange={(value: string) => setSort(value as SortKey)}
            options={[
              { value: "updated", label: "Recently updated" },
              { value: "title", label: "Title" },
              { value: "links", label: "Most linked" },
            ]}
          />
        </div>
      </div>
      {error ? (
        <div className="alert danger" role="alert">
          <Ic name="circle-alert" size={15} />
          <span className="grow">{error}</span>
        </div>
      ) : null}
      <div className="kg-pages-grid">
        <div className="kg-list" aria-label="Pages">
          {sorted === null ? (
            <div className="knowledge-loading" aria-busy="true">
              <span className="sr">Loading pages…</span>
              <Skeleton width="100%" height={44} radius={8} />
              <Skeleton width="100%" height={44} radius={8} />
              <Skeleton width="100%" height={44} radius={8} />
            </div>
          ) : sorted.length === 0 ? (
            error ? null : (
              <EmptyState
                icon="book-open"
                title={debounced ? "No pages match" : "No pages yet"}
                text={
                  scope !== "all" && scope !== "shared"
                    ? "This agent's domain fills up as it learns from its conversations."
                    : "Pages appear as agents learn and sources are compiled."
                }
              />
            )
          ) : (
            <>
              <ul>
                {sorted.map((item) => {
                  const on = item.path === current && (item.deviceId || null) === (selectedDevice?.id || null);
                  const rowKey = item.deviceId ? `${item.deviceId}:${item.path}` : item.path;
                  return (
                    <li key={rowKey}>
                      <a
                        href={pageHref(item.path)}
                        className={"kg-row" + (on ? " on" : "")}
                        aria-current={on ? "page" : undefined}
                        onClick={() =>
                          setSelectedDevice(
                            item.deviceId && item.deviceName
                              ? { id: item.deviceId, name: item.deviceName }
                              : null
                          )
                        }
                      >
                        <ScopeDot color={colors(item.scope)} size={9} />
                        <span className="kg-row-main">
                          <span className="kg-row-title trunc">
                            {item.title}
                            {item.deviceName ? (
                              <>
                                {" "}
                                <LaptopChip name={item.deviceName} />
                              </>
                            ) : null}
                          </span>
                          <span className="kg-row-meta trunc">
                            {scopeLabel(item.scope, label)}
                            {item.type ? " · " + item.type : ""}
                            {degrees && degrees.has(item.path)
                              ? " · " + degrees.get(item.path) + " links"
                              : ""}
                          </span>
                        </span>
                        <span className="kg-row-date">{shortDate(item.updated)}</span>
                      </a>
                    </li>
                  );
                })}
              </ul>
              {total > sorted.length ? (
                <p className="knowledge-note">
                  Showing {sorted.length} of {total}. Search to narrow the list.
                </p>
              ) : null}
            </>
          )}
        </div>
        <div className="kg-reader-wrap">
          {current ? (
            <>
              <a className="kg-back" href={knowledgeHref({ tab: "pages" })}>
                <Ic name="arrow-left" size={14} /> All pages
              </a>
              <PageReader
                key={`${activeRemoteDevice?.id ?? "local"}:${current}`}
                path={current}
                colors={colors}
                defaultAgent={defaultAgent}
                deviceId={activeRemoteDevice?.id}
                deviceName={activeRemoteDevice?.name}
              />
            </>
          ) : (
            <div className="kg-reader kg-reader-empty">
              <EmptyState
                icon="file-text"
                title="Pick a page"
                text="Choose a page on the left to read it here, with the pages that link to it."
              />
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
