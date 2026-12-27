import { useEffect, useRef, useState } from "react";
import { isChanges, ProofViewer } from "./task-proof-media";
import { readAttemptOutput, type Task, type TaskAttempt, type TaskScope } from "../api/orchestration";
import { Badge, Button } from "../ui/gr8r";
import type { TaskFeed } from "./task-feed";
import { useTaskAgentLabel } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import "../styles/pages/task-terminal.css";

const POLL_MS = 1500;
const KEEP_LINES = 3000;

/* What a background worker shows. The step mounts it only while the owner has
   it open, so nothing is read before that. A worker in a Workbench terminal
   has its own pane and does not use this. */
export function StepTerminal({ scope, task, attempt }: { scope: TaskScope; task: Task; attempt: TaskAttempt }) {
  const [text, setText] = useState("");
  const [state, setState] = useState<"loading" | "none" | "live" | "ended" | "error">("loading");
  const box = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const { id } = attempt;

  useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let next = 0;
    const read = async () => {
      let again = true;
      try {
        const out = await readAttemptOutput(scope, task.id, id, next);
        if (!alive) return;
        const more = out.next > next && out.text !== "";
        if (out.text) setText((old) => (next === 0 ? out.text : old + out.text).split("\n").slice(-KEEP_LINES).join("\n"));
        next = out.next;
        again = out.running || more;
        setState(out.running ? "live" : out.available ? "ended" : "none");
      } catch {
        if (!alive) return;
        setState("error");
      }
      if (again) timer = setTimeout(() => void read(), POLL_MS);
    };
    void read();
    return () => {
      alive = false;
      clearTimeout(timer);
    };
  }, [scope, task.id, id, attempt.state]);

  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [text]);

  if (state === "none") return <p className="tk-note">No terminal output was recorded for this attempt.</p>;
  if (state === "loading") return null;
  return (
    <section className="tk-section tk-terminal" aria-label="Terminal">
      <div className="tk-terminal-head">
        <h3>Terminal</h3>
        {state === "live" ? <Badge tone="green">Live</Badge> : null}
        {state === "error" ? <span className="tk-muted">Connection lost. Trying again.</span> : null}
      </div>
      <pre
        ref={box}
        tabIndex={0}
        aria-label={"Output of attempt " + attempt.sequence}
        onScroll={(event) => {
          const el = event.currentTarget;
          follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
        }}
      >
        {text
          ? text.split("\n").map((line, index) => (
              <span key={index} className={/^[$>] /.test(line) ? "is-command" : line.startsWith("  ") ? "is-output" : undefined}>
                {line + "\n"}
              </span>
            ))
          : state === "live"
            ? "Nothing to show yet."
            : "This attempt showed nothing."}
      </pre>
    </section>
  );
}

/* Opens the recorded changes here, in the same view as the Proof tab. */
export function ViewChanges({ feed, task, attempt, ghost = false }: { feed: TaskFeed; task: Task; attempt?: string; ghost?: boolean }) {
  return (
    <TaskScopeProvider scope={feed.scope}>
      <ViewChangesButton {...{ feed, task, attempt, ghost }} />
    </TaskScopeProvider>
  );
}

function ViewChangesButton({ feed, task, attempt, ghost }: { feed: TaskFeed; task: Task; attempt?: string; ghost: boolean }) {
  const labelOf = useTaskAgentLabel(feed.scope);
  const [index, setIndex] = useState(-1);
  const all = (task.evidence ?? []).filter(isChanges);
  const media = attempt ? all.filter((item) => item.attempt_id === attempt) : all.filter((item) => item.status === "valid");
  if (!feed.scope || !media.length) return null;
  return (
    <>
      <Button size="sm" variant={ghost ? "ghost" : "secondary"} icon="git-compare" onClick={() => setIndex(media.length - 1)}>
        View changes
      </Button>
      {media[index] ? <ProofViewer {...{ task, labelOf, media, index }} scope={feed.scope} move={setIndex} /> : null}
    </>
  );
}
