import { useMemo, useState } from "react";
import { errorMessage, request } from "../api/client";
import { useKnowledgeResource } from "../api/knowledge-resource";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import { Badge, Button, Drawer, EmptyState, IconButton, SearchInput, Select, Skeleton } from "../ui/gr8r";
import { ConflictNotice, useNoteVersions, useProjectConflicts } from "./knowledge-conflict";
import { fullDate, noteTitle, outlineOf, refHref } from "./knowledge-model";
import type { MemoryNote, MemoryProject } from "./knowledge-model";
import { knowledgeHref, noteHref, openHref, projectHref } from "./knowledge-shared";
import {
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
  useSessionState,
  useShell,
} from "./knowledge-shell";

/* Spec 96 REQ-KRD-040: the notes Claude Code, Codex, Antigravity and Lana
   share in a project. The project is a folder with filters; a note reads like
   any other, with what agents get from it in the details panel. */

type Publication = { path: string; queued: boolean; duplicate: boolean };

const WRITERS: Record<string, string> = {
  claude: "Claude Code",
  codex: "Codex",
  agy: "Antigravity",
  import: "Imported",
  "local-owner": "You",
};

function writer(name: string): string {
  return WRITERS[name] || name.replace(/^lana:/, "Lana · ") || "Unknown";
}

const FILES = { label: "Notes", href: refHref({ kind: "files" }) };
const MEMORY = { label: "Shared memory", href: refHref({ kind: "memory" }) };

function PublishDialog({ note, project, agent, onClose }: {
  note: MemoryNote;
  project: string;
  agent: string;
  onClose: () => void;
}) {
  const { library } = useShell();
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<Publication>();
  const [error, setError] = useState("");
  async function publish() {
    setBusy(true);
    setError("");
    try {
      setResult(await request<Publication>("POST", "/v1/knowledge/memory/publish", {
        project, id: note.id, revision: note.revision,
      }));
      library.refresh();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Drawer full title="Add to wiki" header={<strong>Add to wiki</strong>} dismissible={!busy} onClose={onClose} className="kg-editor">
      {result ? (
        <form onSubmit={(event) => event.preventDefault()}>
          <p role="status">
            {result.queued ? "Source saved. Lana compiles it into the wiki in the background." : "This version is already in Lana."}
          </p>
          <div className="kg-toolbar">
            <Button variant="primary" as="a" href={openHref(result.path)}>Read source</Button>
            <Button variant="secondary" as="a" href={knowledgeHref({ tab: "activity" })}>Open activity</Button>
          </div>
        </form>
      ) : (
        <form onSubmit={(event) => {
          event.preventDefault();
          void publish();
        }}>
          <h3 className="kn-dialog-h">Share this version beyond {project}?</h3>
          <p>
            The full note will be saved in the shared wiki and sent to the model used by {agent}.
            Other agents can find the resulting pages. Editing, archiving or expiring the original
            will not remove this copy.
          </p>
          <pre className="kn-code" aria-label="The text that will be shared">{note.description}{"\n\n"}{note.body}</pre>
          {error ? <p role="alert">{error}</p> : null}
          <div className="kg-toolbar">
            <Button variant="primary" type="submit" loading={busy} disabled={busy}>Save and compile</Button>
            <Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
          </div>
        </form>
      )}
    </Drawer>
  );
}

function names(list: string[] | undefined): string {
  return (list || []).map(writer).join(", ") || "No agents";
}

export function MemoryNoteView({ project, id, version }: { project: string; id: string; version: number }) {
  const { library, defaultAgent, phone, setSheet } = useShell();
  const [again, setAgain] = useState(0);
  const [publishing, setPublishing] = useState(false);
  const [outcome, setOutcome] = useState("");
  const { data: note, error, status } = useKnowledgeResource<MemoryNote>(
    "memory/note?" + new URLSearchParams({ project, id }), 0, version + again
  );
  const versions = useNoteVersions(project, id, version + again);
  const { ref, onScroll } = useScrollMemory(noteHref(project, id), Boolean(note));
  const outline = useMemo(() => outlineOf(note?.body || ""), [note]);
  const { track, section } = useOutline(ref, outline);
  const access = library.projects.data?.find((item) => item.id === project);
  const folder = { label: project, href: projectHref(project) };
  const imported = note?.source === "import";
  const canShare = Boolean(note?.active && defaultAgent);
  const reload = (text: string) => {
    setOutcome(text);
    setAgain(again + 1);
    library.refresh();
  };

  return (
    <>
      <section className="kn-view">
        <NoteBar
          crumbs={[MEMORY, folder, { label: noteTitle(id) }]}
          back={folder}
          phoneActions={
            note ? (
              <button type="button" className="ibtn" aria-label="On this page" onClick={() => setSheet("outline")}>
                <Ic name="list" size={18} />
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
          {status === 404 ? (
            <NoteGone text="An agent archived or renamed it, or the project is no longer shared." back={folder} />
          ) : error ? (
            <NoteFailed title="Could not read shared memory" text={error} onRetry={() => setAgain(again + 1)} />
          ) : !note ? (
            <NoteLoading />
          ) : (
            <article className="kn-column" aria-label={noteTitle(note.id)}>
              <h1 className="kn-title">{noteTitle(note.id)}</h1>
              <Properties
                rows={[
                  ...(phone ? [] : [{ icon: "folder", label: "Project", value: <a className="kn-tag" href={folder.href}>{project}</a> }]),
                  {
                    icon: "users",
                    label: "Last saved by",
                    value: (
                      <>
                        {writer(note.source)}
                        <span className="kn-quiet">{imported ? "original writer unknown" : "from client setup, not verified"}</span>
                      </>
                    ),
                  },
                  ...(note.updated ? [{ icon: "calendar", label: "Updated", value: fullDate(note.updated.slice(0, 10)) }] : []),
                  {
                    icon: "activity",
                    label: "Status",
                    value: note.active ? (
                      <>
                        <span className="kn-ok">Active</span>
                        {note.expires ? <span className="kn-quiet">until {fullDate(note.expires.slice(0, 10))} UTC</span> : null}
                      </>
                    ) : (
                      <span className="kn-warn">
                        {note.expires ? "Expired " + fullDate(note.expires.slice(0, 10)) : "Expired or invalid expiry"}
                      </span>
                    ),
                  },
                ]}
              />
              {note.active ? null : (
                <p className="kn-notice">
                  Agents no longer get this note automatically. They can still open it by its ID.
                </p>
              )}
              {outcome ? <p className="kn-sub kn-outcome" role="status">{outcome}</p> : null}
              {versions.length > 1 ? (
                <ConflictNotice
                  project={project}
                  id={id}
                  versions={versions}
                  onKept={(kept) => {
                    reload("Kept the version from " + (kept.device_name || "the other laptop") + ".");
                    if (kept.deleted) replaceRoute(folder.href);
                  }}
                  onChanged={() => reload("The note changed while you were choosing, so nothing was saved. This is what it looks like now.")}
                />
              ) : null}
              <div className="kn-prose">
                <p className="kn-lead">{note.description}</p>
                <Markdown
                  text={note.body}
                  wikiLink={(target, written) => <a className="kg-wikilink" href={openHref(target)}>{written || target}</a>}
                />
              </div>
            </article>
          )}
        </div>
        {note ? (
          <PhoneBar
            actions={[
              { icon: "message-circle", label: "Preview", onClick: () => setSheet("prompt") },
              { icon: "users", label: "Access", onClick: () => setSheet("access") },
              ...(canShare ? [{ icon: "plus", label: "Add to wiki", onClick: () => setPublishing(true) }] : []),
            ]}
          />
        ) : null}
      </section>
      {note ? (
        <NoteSide
          sections={[
            section(() => setSheet("")),
            {
              id: "prompt",
              title: "Prompt preview",
              body: note.active ? (
                <>
                  <p>Example only. An agent gets this line when its prompt matches the note, with up to 3 notes per prompt.</p>
                  <pre className="kn-code">{note.preview}</pre>
                </>
              ) : (
                <p>Agents do not get this note in a prompt, because it expired.</p>
              ),
            },
            {
              id: "access",
              title: "Agent access",
              body: (
                <dl className="kn-access">
                  <div><dt>Can read</dt><dd>{names(access?.readers)}</dd></div>
                  <div><dt>Can write</dt><dd>{names(access?.writers)}</dd></div>
                </dl>
              ),
            },
            {
              id: "yours",
              title: "Your access",
              sheet: "access",
              body: <p>You own this device, so you can read every project here. This does not change what agents can read.</p>,
            },
            ...(note.active ? [{
              id: "share",
              title: "Share with the wiki",
              body: defaultAgent ? (
                <>
                  <p>Adding this version to the wiki lets every agent find it.</p>
                  <Button variant="primary" icon="plus" onClick={() => setPublishing(true)}>Review and add to wiki</Button>
                </>
              ) : (
                <p>Configure a knowledge agent to add this note to the wiki.</p>
              ),
            }] : []),
          ]}
        />
      ) : null}
      {note && publishing ? (
        <PublishDialog note={note} project={project} agent={defaultAgent} onClose={() => setPublishing(false)} />
      ) : null}
    </>
  );
}

type Filter = "Active" | "Expired" | "All";
interface FolderFilters {
  query: string;
  source: string;
  filter: Filter;
}
const NO_FILTERS: FolderFilters = { query: "", source: "", filter: "Active" };

function notes(count: number): string {
  return count + (count === 1 ? " note" : " notes");
}

export function MemoryProjectView({ project }: { project: string }) {
  const { library } = useShell();
  const part = library.notes[project];
  const known = library.projects.data?.some((item) => item.id === project);
  const all = part?.data;
  const conflicts = useProjectConflicts(project, all);
  /* The filters and the scroll position survive reading a note. */
  const [filters, setFilters] = useSessionState<FolderFilters>("memory/" + project, NO_FILTERS);
  const { query, source, filter } = filters;
  const text = query.trim();
  const [again, setAgain] = useState(0);
  const search = useKnowledgeResource<MemoryNote[]>(
    text ? "memory/notes?" + new URLSearchParams({ project, q: text }) : "", 200, again
  );
  /* While the next search runs, the last answer stays on screen. */
  const [last, setLast] = useState<MemoryNote[]>();
  if (text && search.data && search.data !== last) setLast(search.data);
  const found = text ? search.data || last : all;
  const { ref, onScroll } = useScrollMemory(projectHref(project), Boolean(found));

  const error = part?.error && !all ? part.error : library.projects.error && !library.projects.data
    ? library.projects.error : text ? search.error : "";
  const matches = (found || []).filter((note) => !source || note.source === source);
  const groups: Record<Filter, MemoryNote[]> = {
    Active: matches.filter((note) => note.active),
    Expired: matches.filter((note) => !note.active),
    All: matches,
  };
  const visible = groups[filter];
  const writers = Array.from(new Set((all || []).map((note) => note.source).filter(Boolean)));
  if (source && !writers.includes(source)) writers.push(source);
  const narrowed = Boolean(text || source);
  const about = (text ? " match “" + text + "”" : "") + (source ? (text ? " and" : "") + " were last saved by " + writer(source) : "");
  const elsewhere = filter === "Active" ? groups.Expired.length : filter === "Expired" ? groups.Active.length : 0;
  const other: Filter = filter === "Active" ? "Expired" : "Active";
  const clear = () => setFilters({ ...filters, query: "", source: "" });
  const missing = library.projects.data && !known;

  return (
    <section className="kn-view">
      <NoteBar
        crumbs={[MEMORY, { label: project }]}
        back={FILES}
        actions={<IconButton icon="refresh-cw" size="sm" tip="Refresh notes" onClick={library.refresh} />}
        phoneActions={<IconButton icon="refresh-cw" label="Refresh notes" onClick={library.refresh} />}
      />
      <div ref={ref} onScroll={onScroll} className="kn-scroll" tabIndex={-1}>
        {missing ? (
          <div className="kn-state" role="status">
            <EmptyState
              icon="folder"
              title="This project is not shared here"
              text="Its shared memory was removed, or it lives on another device."
              action={<Button variant="secondary" as="a" href={MEMORY.href}>Back to shared memory</Button>}
            />
          </div>
        ) : (
          <div className="kn-column kn-folder">
            <h1 className="kn-title">{project}</h1>
            <p className="kn-sub">Notes your agents share in this project.</p>
            <div className="kn-filters">
              <SearchInput
                kbd={null}
                placeholder="Search notes"
                aria-label="Search notes"
                wrapClassName="kn-search"
                value={query}
                onChange={(event) => setFilters({ ...filters, query: event.target.value })}
              />
              <Select
                aria-label="Last saved by"
                className="kn-writer"
                value={source}
                onChange={(value) => setFilters({ ...filters, source: value })}
                options={[
                  { value: "", label: "Last saved by: Anyone" },
                  ...writers.map((name) => ({ value: name, label: writer(name) })),
                ]}
              />
              <div className="kg-chips" role="group" aria-label="Status">
                {(Object.keys(groups) as Filter[]).map((name) => (
                  <button
                    key={name}
                    type="button"
                    className={"kg-chip" + (name === filter ? " on" : "")}
                    aria-pressed={name === filter}
                    onClick={() => setFilters({ ...filters, filter: name })}
                  >
                    {name} <span className="kg-chip-n">{found ? groups[name].length : "–"}</span>
                  </button>
                ))}
              </div>
            </div>
            {narrowed && found && all && !error ? (
              <p className="kn-found" role="status">
                <span>{matches.length} of {notes(all.length)}{about}. The filter counts include only these.</span>
                <button type="button" className="kn-link" onClick={clear}>Clear search</button>
              </p>
            ) : null}
            {error ? (
              <NoteFailed title="Could not read shared memory" text={error} onRetry={() => {
                library.refresh();
                setAgain(again + 1);
              }} />
            ) : !found ? (
              <div className="kn-wait" aria-busy="true">
                <span className="sr" role="status">Loading notes…</span>
                {[0, 1, 2].map((index) => (
                  <div key={index}>
                    <Skeleton width="38%" height={15} />
                    <Skeleton width="86%" height={12} />
                    <Skeleton width="24%" height={11} />
                  </div>
                ))}
              </div>
            ) : visible.length === 0 ? (
              <div className="kn-state is-inline" role="status">
                <EmptyState
                  icon={narrowed ? "search" : "sticky-note"}
                  title={
                    "No " + (filter === "All" ? "" : filter.toLowerCase() + " ") + "notes" + (narrowed ? about : " yet")
                  }
                  text={
                    elsewhere
                      ? elsewhere + " " + other.toLowerCase() + (elsewhere === 1 ? " note matches." : " notes match.")
                      : narrowed ? "Try another word or writer." : "Agents save notes here as they work in this project."
                  }
                  action={
                    elsewhere || narrowed ? (
                      <span className="kn-acts">
                        {elsewhere ? (
                          <Button variant="secondary" onClick={() => setFilters({ ...filters, filter: other })}>
                            Show {other.toLowerCase()}
                          </Button>
                        ) : null}
                        {narrowed ? <Button variant="secondary" onClick={clear}>Clear search</Button> : null}
                      </span>
                    ) : null
                  }
                />
              </div>
            ) : (
              <ul className="kn-notes" aria-label="Project notes" aria-busy={Boolean(text && !search.data)}>
                {visible.map((note) => (
                  <li key={note.id}>
                    <a href={noteHref(project, note.id)}>
                      <span className="kn-notes-h">
                        <strong>
                          {noteTitle(note.id)}
                          {conflicts.has(note.id) ? <>{" "}<Badge tone="red">Conflict</Badge></> : null}
                        </strong>
                        <span className="kn-quiet">{note.updated ? fullDate(note.updated.slice(0, 10)) : ""}</span>
                      </span>
                      <span className="kn-notes-d">{note.description}</span>
                      <span className="kn-quiet">
                        {note.source === "import" ? "Imported, original writer unknown" : "Last saved by " + writer(note.source)}
                        {note.active ? null : <span className="kn-warn"> · Expired</span>}
                      </span>
                    </a>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

const INIT_COMMAND = "lana memory init --readers claude,codex,agy my-project";

function NoProjects() {
  const { library } = useShell();
  const [copied, setCopied] = useState(false);
  return (
    <div className="kn-state">
      <EmptyState
        icon="sticky-note"
        title="No shared projects on this device"
        text="Run this in a project folder to let your coding agents share notes there."
        action={
          <span className="kn-acts">
            <Button
              variant="secondary"
              icon={copied ? "check" : "copy"}
              onClick={() => {
                void navigator.clipboard?.writeText(INIT_COMMAND).then(() => setCopied(true), () => {});
              }}
            >
              {copied ? "Copied" : "Copy command"}
            </Button>
            <Button variant="secondary" icon="refresh-cw" onClick={library.refresh}>Refresh</Button>
          </span>
        }
      >
        <code className="kn-code">{INIT_COMMAND}</code>
      </EmptyState>
    </div>
  );
}

export function MemoryView() {
  const { library } = useShell();
  const { data, error } = library.projects;
  const projects: MemoryProject[] = data || [];
  if (projects.length === 1 && projects[0]) {
    return <MemoryProjectView key={projects[0].id} project={projects[0].id} />;
  }
  return (
    <section className="kn-view">
      <NoteBar crumbs={[{ label: MEMORY.label }]} back={FILES} />
      <div className="kn-scroll">
        {!data && error ? (
          <NoteFailed title="Could not read shared memory" text={error} onRetry={library.refresh} />
        ) : !data ? (
          <NoteLoading label="Loading projects…" />
        ) : projects.length === 0 ? (
          <NoProjects />
        ) : (
          <div className="kn-column">
            <h1 className="kn-title">Shared memory</h1>
            <p className="kn-sub">Notes your coding agents and Lana share, one folder per project.</p>
            <ul className="kn-list">
              {projects.map((project) => {
                const list = library.notes[project.id]?.data;
                return (
                  <li key={project.id}>
                    <a href={projectHref(project.id)}>
                      <Ic name="folder" size={16} />
                      <span className="kn-list-t">
                        <strong className="trunc">{project.id}</strong>
                        <span className="kn-quiet">Can read: {names(project.readers)}</span>
                      </span>
                      <span className="kn-quiet">{list ? notes(list.filter((note) => note.active).length) : ""}</span>
                    </a>
                  </li>
                );
              })}
            </ul>
          </div>
        )}
      </div>
    </section>
  );
}
