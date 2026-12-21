import { useEffect, useState } from "react";
import { Seg } from "../ui/gr8r";
import { SchedulesPage } from "./schedules";
import { WorkflowsPage } from "./workflows";

/* Tasks (theme UX step 4): one page for automations and schedules. The old
   #/workflows and #/schedules views still render below the shared header, and
   the tab lives in the hash query (#/tasks?tab=schedules). */

type TasksTab = "automations" | "schedules";

const TAB_OPTIONS = [
  { value: "automations", label: "Automations" },
  { value: "schedules", label: "Schedules" },
];

function tabFromHash(): TasksTab {
  const hash = window.location.hash || "";
  const at = hash.indexOf("?");
  if (at < 0) {
    return "automations";
  }
  const query = new URLSearchParams(hash.slice(at + 1));
  return query.get("tab") === "schedules" ? "schedules" : "automations";
}

function tabTarget(tab: TasksTab): string {
  return tab === "schedules" ? "#/tasks?tab=schedules" : "#/tasks";
}

export function TasksPage({ tab }: { tab?: string } = {}) {
  const [active, setActive] = useState<TasksTab>(() => {
    if (tab === "schedules" || tab === "automations") {
      return tab;
    }
    return tabFromHash();
  });

  useEffect(() => {
    const sync = () => setActive(tabFromHash());
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, []);

  function pick(next: string) {
    const value: TasksTab = next === "schedules" ? "schedules" : "automations";
    setActive(value);
    const target = tabTarget(value);
    if (window.location.hash !== target) {
      window.history.replaceState(null, "", target);
    }
  }

  return (
    <div className="tasks-page">
      <header className="ph tasks-head">
        <div>
          <h1>Tasks</h1>
          <p>Automations react to something. Schedules run at a time.</p>
        </div>
        <div className="acts">
          <Seg
            value={active}
            onChange={pick}
            options={TAB_OPTIONS}
            aria-label="Task views"
          />
        </div>
      </header>
      <div className="tasks-panel">
        {active === "schedules" ? <SchedulesPage /> : <WorkflowsPage />}
      </div>
    </div>
  );
}
