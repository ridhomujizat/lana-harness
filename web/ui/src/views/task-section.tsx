import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Ic } from "../ui/icons";

/* One open/closed memory for every task section, one choice per section kind.
   Only a click on a head stores a choice. */
export const SECTION_STORE_KEY = "lana.task.sections";

type Choices = Record<string, boolean>;

function loadChoices(): Choices {
  try {
    const saved: unknown = JSON.parse(window.localStorage.getItem(SECTION_STORE_KEY) || "null");
    return saved && typeof saved === "object" && !Array.isArray(saved) ? (saved as Choices) : {};
  } catch {
    return {};
  }
}

function loadChoice(id: string): boolean | undefined {
  const value = loadChoices()[id];
  return typeof value === "boolean" ? value : undefined;
}

function storeChoice(id: string, open: boolean): void {
  try {
    window.localStorage.setItem(SECTION_STORE_KEY, JSON.stringify({ ...loadChoices(), [id]: open }));
  } catch {
    /* Private browsing: the choice lasts until the page reloads. */
  }
}

interface GroupApi {
  override: Choices;
  allOpen: boolean;
  setAll: (open: boolean) => void;
  clearOverride: (id: string) => void;
  register: (id: string) => void;
  unregister: (id: string) => void;
  report: (id: string, open: boolean) => void;
}

const GroupContext = createContext<GroupApi | null>(null);

/* The expand all button of one view. Its choices are not stored. */
export function SectionGroup({ children }: { children: ReactNode }) {
  const [override, setOverride] = useState<Choices>({});
  const [allOpen, setAllOpen] = useState(false);
  const live = useRef(new Set<string>());
  const states = useRef<Choices>({});
  const sync = useCallback(() => {
    const ids = Array.from(live.current);
    setAllOpen(ids.length > 0 && ids.every((id) => states.current[id] === true));
  }, []);
  const register = useCallback((id: string) => {
    live.current.add(id);
    sync();
  }, [sync]);
  const unregister = useCallback((id: string) => {
    live.current.delete(id);
    delete states.current[id];
    sync();
  }, [sync]);
  const report = useCallback((id: string, open: boolean) => {
    if (states.current[id] === open) return;
    states.current[id] = open;
    sync();
  }, [sync]);
  const clearOverride = useCallback((id: string) => {
    setOverride((prev) => {
      if (!(id in prev)) return prev;
      const next = { ...prev };
      delete next[id];
      return next;
    });
  }, []);
  const setAll = useCallback((open: boolean) => {
    setOverride((prev) => {
      const next = { ...prev };
      for (const id of live.current) next[id] = open;
      return next;
    });
  }, []);
  const value = useMemo(
    () => ({ override, allOpen, setAll, clearOverride, register, unregister, report }),
    [override, allOpen, setAll, clearOverride, register, unregister, report]
  );
  return <GroupContext.Provider value={value}>{children}</GroupContext.Provider>;
}

export function ExpandAllSections() {
  const group = useContext(GroupContext);
  if (!group) return null;
  return (
    <div className="tk-sec-bar">
      <button type="button" className="tk-sec-all" onClick={() => group.setAll(!group.allOpen)}>
        {group.allOpen ? "Collapse all" : "Expand all"}
      </button>
    </div>
  );
}

export interface SectionProps {
  /* The memory key of this kind of section, such as "overview.results". */
  id: string;
  title: string;
  summary?: string | ReactNode;
  defaultOpen?: boolean;
  /* A section that needs the owner's attention stays open over a stored close. */
  attention?: boolean;
  /* Kept outside the toggle button, for example a "View all" link. */
  actions?: ReactNode;
  /* A section with nothing to open: its title, summary and actions only. */
  static?: boolean;
  className?: string;
  children: ReactNode;
}

function StaticSection({ title, summary, actions, className }: SectionProps) {
  return (
    <section className={"tk-section" + (className ? " " + className : "")} aria-label={title}>
      <div className="tk-sec-head">
        <h3 className="tk-sec-static-head">
          <span className="tk-sec-title">{title}</span>
          {summary ? <span className="tk-sec-sum">{summary}</span> : null}
        </h3>
        {actions ? <span className="tk-sec-actions">{actions}</span> : null}
      </div>
    </section>
  );
}

function ToggleSection({ id, title, summary, defaultOpen = false, attention = false, actions, className, children }: SectionProps) {
  const group = useContext(GroupContext);
  const bodyId = useId();
  const [stored, setStored] = useState<boolean | undefined>(() => loadChoice(id));
  const [chosen, setChosen] = useState(false);
  const override = group?.override[id];
  const open = override !== undefined ? override : attention && !chosen ? true : stored ?? defaultOpen;

  const register = group?.register;
  const unregister = group?.unregister;
  useEffect(() => {
    if (!register) return undefined;
    register(id);
    return () => unregister?.(id);
  }, [register, unregister, id]);

  const report = group?.report;
  useEffect(() => {
    report?.(id, open);
  }, [report, id, open]);

  const toggle = () => {
    const next = !open;
    setStored(next);
    setChosen(true);
    storeChoice(id, next);
    group?.clearOverride(id);
  };

  return (
    <section className={"tk-section tk-collapsible" + (className ? " " + className : "")} aria-label={title}>
      <div className="tk-sec-head">
        <h3>
          <button type="button" className="tk-sec-toggle" aria-expanded={open} aria-controls={bodyId} onClick={toggle}>
            <Ic name="chevron-right" size={14} className="tk-sec-chev" />
            <span className="tk-sec-title">{title}</span>
            {summary ? <span className="tk-sec-sum">{summary}</span> : null}
          </button>
        </h3>
        {actions ? <span className="tk-sec-actions">{actions}</span> : null}
      </div>
      {open ? (
        <div id={bodyId} className="tk-sec-body">
          {children}
        </div>
      ) : null}
    </section>
  );
}

export function Section(props: SectionProps) {
  return props.static ? <StaticSection {...props} /> : <ToggleSection {...props} />;
}

/* A line that only names the part below it, such as "GOAL", "# Request" or "Scope:". */
function isHeadingLine(line: string): boolean {
  if (line.startsWith("#")) return true;
  if (/^[A-Z]+(?:\s+[A-Z]+)*$/.test(line)) return true;
  return line.endsWith(":") && line.split(/\s+/).filter(Boolean).length <= 4;
}

/* The first line with real text, skipping blank lines and headings. */
export function firstTextLine(text: string): string {
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line || isHeadingLine(line)) continue;
    return line;
  }
  return "";
}
