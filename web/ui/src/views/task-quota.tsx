import { useEffect, useState } from "react";
import { listChoices } from "../api/orchestration";
import type { ProfileChoice, Task, TaskDecision } from "../api/orchestration";
import { Button, Field, Select } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText, type TaskFeed } from "./task-feed";
import { clockOf, dateTimeOf } from "./task-model";
import { InlineError, StatusGlyph } from "./task-parts";

/* When the quota is back: the clock, with the date when it is not today. */
function resumeText(at: string): string {
  return new Date(at).toDateString() === new Date().toDateString() ? clockOf(at) : dateTimeOf(at);
}

/* The agent of a step has no quota left. The owner can give the step to an
   agent that can do it now; without an answer Lana waits for the quota. */
export function QuotaDecision({ feed, task, decision }: { feed: TaskFeed; task: Task; decision: TaskDecision }) {
  const scope = feed.scope;
  const [agents, setAgents] = useState<ProfileChoice[]>([]);
  const [picked, setPicked] = useState("");
  const [sending, setSending] = useState("");
  const [error, setError] = useState("");
  const node = task.plan.nodes.find((item) => item.id === decision.node_id);
  const role = node?.role === "reviewer" ? "reviewer" : node?.role === "coordinator" ? "lead" : "worker";
  const from = node?.assignee ?? "";
  useEffect(() => {
    if (!scope) return;
    let alive = true;
    listChoices(scope, role).then(
      (all) => alive && setAgents(all.filter((a) => a.available && a.profile_id !== from && !(role === "worker" && a.cannot_work))),
      /* Try now and Cancel still work without the list. */
      () => {}
    );
    return () => { alive = false; };
  }, [scope, role, from]);
  /* An agent that already works on this task comes first. */
  const used = new Set(task.plan.nodes.map((item) => item.assignee));
  const first = agents.find((a) => used.has(a.profile_id)) ?? agents.find((a) => a.kind === "tool") ?? agents[0];
  const chosen = agents.find((a) => a.profile_id === picked) ?? first;
  const resume = resumeText(decision.resume_at ?? "");

  const answer = async (response: string, agent?: string) => {
    setSending(response);
    setError("");
    try {
      await feed.decide(task, decision, response, "", agent);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSending("");
    }
  };

  return (
    <section className="tk-decision tk-quota" aria-label={"Decision: " + decision.title}>
      <h3><StatusGlyph glyph="alert" size={15} />{decision.title}</h3>
      {node ? <p>Stopped at the step <b>{node.title}</b>.</p> : null}
      <p className="tk-quota-when">
        <Ic name="clock" size={14} />
        <span>{resume ? <>Continues by itself at <b>{resume}</b></> : "Try again when the quota is back."}</span>
      </p>
      {chosen ? (
        <div className="tk-quota-pick">
          <Field label="Or give the step to">
            <Select
              aria-label="Give the step to"
              value={chosen.profile_id}
              disabled={Boolean(sending)}
              onChange={setPicked}
              options={agents.map((a) => ({ value: a.profile_id, label: a.name, group: a.kind === "agent" ? "Lana agents" : "Tools" }))}
            />
          </Field>
          <Button variant="primary" loading={sending === "reassign"} disabled={Boolean(sending)} onClick={() => void answer("reassign", chosen.profile_id)}>
            {"Use " + chosen.name}
          </Button>
        </div>
      ) : null}
      <div className="tk-choices">
        {decision.choices.map((choice) => (
          <Button key={choice.id} size="sm" loading={sending === choice.id} disabled={Boolean(sending)} onClick={() => void answer(choice.id)}>
            {choice.label}
          </Button>
        ))}
      </div>
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}
