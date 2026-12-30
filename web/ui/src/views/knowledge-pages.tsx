import { useCallback, useEffect, useMemo, useState } from "react";
import { errorMessage } from "../api/client";
import { useOnlineDevices } from "../api/devices";
import { getKnowledgePageDetail, getKnowledgePages } from "../api/knowledge";
import type { KnowledgePageDetail } from "../api/knowledge";
import { resourceFailure } from "../api/knowledge-resource";
import { LaptopChip } from "../components/laptop-chip";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import { Button, EmptyState } from "../ui/gr8r";
import { useAgentLabel } from "./agent-label";
import {
  fullDate,
  libraryEntries,
  outlineOf,
  parseHref,
  pathTitle,
  placeOf,
  recentEntries,
  refHref,
  sourceKind,
  typeLabel,
} from "./knowledge-model";
import {
  askHref,
  displayTitle,
  isSourcePath,
  journalTitle,
  knowledgeHref,
  openHref,
  pageBody,
  pageHref,
  plainLinks,
  ScopeDot,
  scopeLabel,
  shortDate,
} from "./knowledge-shared";
import {
  LinkRows,
  NoteBar,
  NoteFailed,
  NoteGone,
  NoteLoading,
  NoteSide,
  PhoneBar,
  Properties,
  replaceRoute,
  useOutline,
  useScrollMemory,
  useShell,
} from "./knowledge-shell";
import { SWITCH_KEY } from "./knowledge-switcher";

/* Spec 96 REQ-KRD-020: one wiki, agent or journal note, read like in Obsidian:
   the text in a column, and what is around it in the details panel. */

/* The target of a [[link]]: through the resolved links of the page first
   (API-KGR-002), then as a vault path. */
function resolveTarget(doc: KnowledgePageDetail, target: string): string {
  const needle = target.trim().toLowerCase();
  for (const link of doc.links_out || []) {
    const path = link.path.toLowerCase();
    if (link.title.toLowerCase() === needle || path === needle || path === needle + ".md") {
      return link.path;
    }
  }
  return "";
}

const NEARBY = 6;
/* Where the nearby notes sit around the open one, in percent of the box. */
const SPOTS = [[20, 20], [80, 20], [20, 80], [80, 80], [50, 14], [50, 86]] as const;

function NearbyNotes({ title, items }: { title: string; items: { href: string; title: string }[] }) {
  const shown = items.slice(0, NEARBY);
  return (
    <div className="kn-near">
      <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
        {shown.map((item, index) => {
          const [x, y] = SPOTS[index] || SPOTS[0];
          return <line key={item.href} x1="50" y1="50" x2={x} y2={y} />;
        })}
      </svg>
      <span className="kn-near-me" aria-hidden="true">
        <span className="trunc">{title}</span>
      </span>
      {shown.map((item, index) => {
        const [x, y] = SPOTS[index] || SPOTS[0];
        return (
          <a
            key={item.href}
            href={item.href}
            data-preview=""
            className={"kn-near-n" + (y > 50 ? " is-low" : "")}
            style={{ left: x + "%", top: y + "%" }}
          >
            <span className="trunc">{item.title}</span>
          </a>
        );
      })}
    </div>
  );
}

export function PageView({ path, device, version }: { path: string; device?: string; version: number }) {
  const shell = useShell();
  const { library, colors, defaultAgent, phone, setSheet } = shell;
  const label = useAgentLabel();
  const laptop = useOnlineDevices().find((item) => item.id === device);
  const offline = Boolean(device && !laptop);
  const [result, setResult] = useState<{ doc?: KnowledgePageDetail; error?: string; status?: number }>({});
  const [again, setAgain] = useState(0);
  const doc = offline ? undefined : result.doc;
  const href = pageHref(path, device);
  const { ref, onScroll } = useScrollMemory(href, Boolean(doc));

  useEffect(() => {
    if (offline) return undefined;
    let alive = true;
    (device ? getKnowledgePageDetail(path, device) : getKnowledgePageDetail(path))
      .then((next) => {
        if (alive) setResult({ doc: next });
      })
      .catch((failure) => {
        if (alive) setResult(resourceFailure(failure));
      });
    return () => {
      alive = false;
    };
  }, [path, device, offline, version, again]);

  /* A stable renderer, so Markdown parses again only when the page changes. */
  const renderLink = useCallback(
    (target: string, written: string) => {
      const text = written === target ? journalTitle(target, label) || written : written;
      if (!device && target.startsWith("sources/")) {
        return <a className="kg-wikilink" href={openHref(target)}>{text}</a>;
      }
      const resolved = doc ? resolveTarget(doc, target) : "";
      if (!resolved) {
        return <span className="kg-wikilink is-broken" data-tip="No note with this title yet">{text}</span>;
      }
      return <a className="kg-wikilink" data-preview="" href={pageHref(resolved, device)}>{text}</a>;
    },
    [doc, label, device]
  );

  const body = useMemo(() => pageBody(doc?.markdown || ""), [doc]);
  const outline = useMemo(() => outlineOf(body), [body]);
  const { track, section } = useOutline(ref, outline);

  const place = doc ? placeOf(doc.path, doc.type, doc.scope, label) : placeOf(path, undefined, "", label).slice(0, 1);
  const title = doc ? displayTitle(doc.path, doc.title, label) : pathTitle(path, label);
  const files = { label: phone ? place.at(-1) || "Notes" : "your notes", href: refHref({ kind: "files" }) };
  const scope = doc?.scope || "";
  const agent = scope && scope !== "shared" ? scope : defaultAgent;
  const ask = agent && doc ? { href: askHref(agent, doc.title), label: "Ask " + (label(agent) || agent) } : null;

  const incoming = doc?.links_in || [];
  const nearby = Array.from(
    new Map(
      [...(doc?.links_out || []), ...incoming]
        .filter((link) => link.path !== path && !isSourcePath(link.path))
        .map((link) => [link.path, { href: pageHref(link.path, device), title: link.title }])
    ).values()
  );
  const origins = (doc?.sources || []).map((item) => {
    const file = library.sources.data?.find((entry) => entry.path === item || entry.path === item + ".md");
    return {
      key: item,
      /* The original files of another laptop stay on it. */
      href: device ? undefined : openHref(item),
      title: pathTitle(item, label),
      note: item.startsWith("sources/")
        ? [sourceKind(item), file ? fullDate(file.updated) : ""].filter(Boolean).join(" · ")
        : "",
    };
  });
  const first = origins[0];
  const graphHref = refHref({ kind: "graph", page: path });

  return (
    <>
      <section className="kn-view">
        <NoteBar
          crumbs={[...(laptop ? [{ label: laptop.name }] : []), ...place.map((name) => ({ label: name })), { label: title }]}
          back={files}
          actions={
            ask ? (
              <Button variant="secondary" size="sm" icon="messages-square" as="a" href={ask.href}>{ask.label}</Button>
            ) : null
          }
          phoneActions={
            doc ? (
              <button type="button" className="ibtn" aria-label="On this page" onClick={() => setSheet("outline")}>
                <Ic name="list" size={20} />
              </button>
            ) : null
          }
        />
        <div
          ref={ref}
          className="kn-scroll"
          tabIndex={-1}
          onScroll={() => {
            onScroll();
            track();
          }}
        >
          {offline ? (
            <div className="kn-state" role="status">
              <EmptyState
                icon="laptop"
                title="This laptop is offline"
                text="The note is saved on another laptop. It opens again when that laptop is online."
                action={<Button variant="secondary" as="a" href={files.href}>Back to your notes</Button>}
              />
            </div>
          ) : result.status === 404 ? (
            <NoteGone
              text="It was renamed or removed after this list was loaded."
              back={{ label: "your notes", href: files.href }}
            />
          ) : result.error ? (
            <NoteFailed title="Could not open this note" text={result.error} onRetry={() => {
              setResult({});
              setAgain(again + 1);
            }} />
          ) : !doc ? (
            <NoteLoading />
          ) : (
            <article className="kn-column" aria-label={title}>
              <h1 className="kn-title">{title}</h1>
              <Properties
                rows={[
                  ...(laptop ? [{
                    icon: "laptop",
                    label: "Saved on",
                    value: <LaptopChip name={laptop.name} />,
                  }] : []),
                  ...(scope && scope !== "shared" ? [{
                    icon: "users",
                    label: "Agent",
                    value: <><ScopeDot color={colors(scope)} /> {scopeLabel(scope, label)}</>,
                  }] : []),
                  ...(doc.type ? [{
                    icon: "list",
                    label: "Type",
                    value: <span className="kn-tag">{typeLabel(doc.type)}</span>,
                  }] : []),
                  ...(doc.updated ? [{ icon: "calendar", label: "Updated", value: fullDate(doc.updated) }] : []),
                  ...(first ? [{
                    icon: "bookmark",
                    label: "Learned from",
                    value: (
                      <>
                        {first.href ? <a className="kn-link trunc" href={first.href}>{first.title}</a> : <span className="trunc">{first.title}</span>}
                        {origins.length > 1 ? <span className="kn-quiet">+{origins.length - 1}</span> : null}
                      </>
                    ),
                  }] : []),
                ]}
              />
              <div className="kn-prose">
                {body ? <Markdown text={body} wikiLink={renderLink} /> : <p className="kn-quiet">This note has no text yet.</p>}
              </div>
            </article>
          )}
        </div>
        {doc ? (
          <PhoneBar
            actions={[
              { icon: "folder", label: "Files", href: files.href },
              { icon: "link", label: "Links · " + incoming.length, onClick: () => setSheet("links") },
              ...(device ? [] : [{ icon: "share-2", label: "Graph", href: graphHref }]),
              ...(ask ? [{ icon: "messages-square", ...ask }] : []),
            ]}
          />
        ) : null}
      </section>
      {doc ? (
        <NoteSide
          sections={[
            section(() => setSheet("")),
            {
              id: "nearby",
              title: "Nearby notes",
              action: device ? null : <a className="kn-link" href={graphHref}>Open graph</a>,
              body: nearby.length ? (
                <NearbyNotes title={title} items={nearby} />
              ) : (
                <p className="kn-quiet">No other note is linked with this one yet.</p>
              ),
            },
            {
              id: "links",
              title: "Linked from · " + incoming.length,
              body: (
                <LinkRows
                  empty="No other note links here yet."
                  items={incoming.map((link) => ({
                    key: link.path,
                    href: pageHref(link.path, device),
                    title: displayTitle(link.path, link.title, label),
                    note: plainLinks(link.context).replace(/[`*]/g, ""),
                    preview: true,
                  }))}
                />
              ),
            },
            {
              id: "sources",
              title: "Original sources · " + origins.length,
              sheet: "links",
              body: <LinkRows empty="This note names no source." items={origins} />,
            },
          ]}
        />
      ) : null}
    </>
  );
}

/* A [[title]] from the log or another page: find its note, then show it. */
export function OpenView({ target }: { target: string }) {
  const { search } = useShell();
  const [state, setState] = useState<{ target: string; error?: string }>();
  const [again, setAgain] = useState(0);
  useEffect(() => {
    let alive = true;
    getKnowledgePages("all", target, 20)
      .then((result) => {
        if (!alive) return;
        const list = Array.isArray(result.pages) ? result.pages : [];
        const match = list.find((item) => item.title.toLowerCase() === target.toLowerCase()) || list[0];
        if (match) replaceRoute(pageHref(match.path));
        else setState({ target });
      })
      .catch((failure) => {
        if (alive) setState({ target, error: errorMessage(failure) });
      });
    return () => {
      alive = false;
    };
  }, [target, again]);
  const done = state?.target === target ? state : undefined;
  return (
    <section className="kn-view">
      <NoteBar crumbs={[{ label: target }]} back={{ label: "Notes", href: refHref({ kind: "files" }) }} />
      <div className="kn-scroll">
        {!done ? (
          <NoteLoading />
        ) : done.error ? (
          <NoteFailed title="Could not find this note" text={done.error} onRetry={() => {
            setState(undefined);
            setAgain(again + 1);
          }} />
        ) : (
          <div className="kn-state" role="status">
            <EmptyState
              icon="file-x"
              title={"No note called “" + target + "”"}
              text="It may have another title, or no agent has written it yet."
              action={<Button variant="secondary" icon="search" onClick={() => search(target)}>Search notes</Button>}
            />
          </div>
        )}
      </div>
    </section>
  );
}

/* A tab without a note: recent notes and the ways to find another one. */
export function EmptyTab() {
  const { library, search, addSource, defaultAgent } = useShell();
  const label = useAgentLabel();
  const recent = useMemo(() => recentEntries(libraryEntries(library, label), 8), [library, label]);
  const waiting = !library.graph.data && !library.graph.error;
  return (
    <section className="kn-view">
      <NoteBar crumbs={[{ label: "New tab" }]} back={{ label: "Notes", href: refHref({ kind: "files" }) }} />
      <div className="kn-scroll">
        {waiting ? <NoteLoading label="Loading notes…" /> : recent.length === 0 ? (
          <div className="kn-state">
            <EmptyState
              icon="book-open"
              title="No notes yet"
              text="Notes appear as your agents learn, and when you save a source for Lana to read."
              action={
                defaultAgent ? <Button variant="primary" icon="plus" onClick={addSource}>Add source</Button> : null
              }
            />
          </div>
        ) : (
          <div className="kn-column">
            <h1 className="kn-title">Open a note</h1>
            <div className="kn-acts">
              <Button variant="secondary" icon="search" onClick={() => search()}>
                Find a note <span className="kn-quiet">{SWITCH_KEY}</span>
              </Button>
              <Button variant="secondary" icon="share-2" as="a" href={knowledgeHref({ tab: "graph" })}>Open graph</Button>
            </div>
            <h2 className="kn-h">Recently updated</h2>
            <ul className="kn-list">
              {recent.map((entry) => (
                <li key={entry.href}>
                  <a href={entry.href} data-preview={parseHref(entry.href).kind === "page" ? "" : undefined}>
                    <Ic name={entry.icon} size={16} />
                    <span className="kn-list-t">
                      <strong className="trunc">{entry.title}</strong>
                      <span className="kn-quiet trunc">{entry.where}</span>
                    </span>
                    <span className="kn-quiet">{shortDate(entry.updated)}</span>
                  </a>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </section>
  );
}
