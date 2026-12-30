import { useEffect, useMemo, useState } from "react";
import { listChoices, paidAccount } from "../api/orchestration";
import type { ProfileChoice, StageRole, Task, TaskDecision } from "../api/orchestration";
import { errorMessage } from "../api/client";
import { Button, Select, Toggle, cn } from "../ui/gr8r";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { plainReason } from "./task-model";
import { DecisionText, ERROR_FOLD } from "./decision-text";
import { InlineError, PlanImpactView, useTaskAgentLabel } from "./task-parts";
import { planDiff } from "./task-plan-model";
import { agentOptions } from "./task-plan-edit";
import "../styles/pages/task-plan.css";

/* Spec 99, the Project task graph: two questions only the owner can answer. */

interface Props {
  feed: TaskFeed;
  task: Task;
  decision: TaskDecision;
  plain?: boolean;
}

const ROLE: Record<StageRole, string> = { lead: "Lead", worker: "Work", reviewer: "Review" };

/* Every stage without an agent, in one question. Nothing is chosen for the
   owner: an agent works only where the owner put it. */
export function StageAssignmentDecision({ feed, task, decision, plain }: Props) {
  const scope = feed.scope;
  const missing = useMemo(() => decision.missing ?? [], [decision.missing]);
  const roles = Array.from(new Set(missing.map((m) => m.role))).join(",");
  const [agents, setAgents] = useState<Partial<Record<StageRole, ProfileChoice[]>>>({});
  const [listError, setListError] = useState("");
  const [picked, setPicked] = useState<Record<string, string>>({});
  const [persist, setPersist] = useState(false);
  const [sending, setSending] = useState("");
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!scope || !roles) return undefined;
    let alive = true;
    const names = roles.split(",") as StageRole[];
    Promise.all(names.map((role) => listChoices(scope, role))).then(
      (lists) => {
        if (!alive) return;
        setAgents(Object.fromEntries(names.map((role, i) => [role, lists[i]?.filter((a) => role !== "worker" || !a.cannot_work)])));
        setListError("");
      },
      (err) => alive && setListError("Could not load the agents. " + errorMessage(err))
    );
    return () => {
      alive = false;
    };
  }, [scope, roles, attempt]);

  const key = (m: { stage_id: string; role: string }) => m.stage_id + "/" + m.role;
  const chosen = (m: { stage_id: string; role: StageRole }) => agents[m.role]?.find((a) => a.profile_id === picked[key(m)]);
  const complete = missing.length > 0 && missing.every((m) => picked[key(m)]);
  const answer = async (response: "assign" | "cancel") => {
    setSending(response);
    setError("");
    try {
      if (response === "cancel") await feed.decide(task, decision, response);
      else {
        await feed.decide(task, decision, response, undefined, undefined, missing.map((m) => ({
          stage_id: m.stage_id,
          role: m.role,
          choice_id: picked[key(m)] ?? "",
          persist,
          /* The hint about the money stands below the choice. */
          ...(paidOf(chosen(m)) ? { paid: true } : {}),
        })));
      }
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSending("");
    }
  };

  return (
    <section className={cn("tk-decision", plain && "is-plain")} aria-label={"Decision: " + decision.title}>
      <h3>{decision.title}</h3>
      <DecisionText text={decision.reason ? plainReason(decision.reason) : "No agent is set for these stages. The work starts when you choose."} {...ERROR_FOLD} />
      <ul className="tk-assign">
        {missing.map((m) => {
          const steps = m.node_ids.flatMap((id) => task.plan.nodes.find((n) => n.id === id)?.title ?? []);
          const paid = paidOf(chosen(m));
          return (
            <li key={key(m)}>
              <span className="tk-row-text">
                <b>
                  {m.stage_name}
                  {m.stage_name === ROLE[m.role] ? null : <small>{ROLE[m.role]}</small>}
                </b>
                {paid ? <span>{paid}</span> : null}
                {steps.length ? <span data-tip={steps.length > 2 ? steps.join(", ") : undefined}>{steps.length > 2 ? steps.length + " steps" : steps.join(", ")}</span> : null}
              </span>
              <Select
                aria-label={"Agent for " + m.stage_name + ", " + ROLE[m.role]}
                value={picked[key(m)] ?? ""}
                placeholder={agents[m.role] || listError ? "Choose an agent" : "Loading…"}
                disabled={Boolean(sending) || !agents[m.role]?.length}
                onChange={(value) => setPicked((now) => ({ ...now, [key(m)]: value }))}
                options={agentOptions(agents[m.role] ?? [], leadProfile(agents[m.role], task.coordinator))}
              />
            </li>
          );
        })}
      </ul>
      {listError ? (
        <div className="tk-choices">
          <InlineError>{listError}</InlineError>
          <Button size="sm" onClick={() => setAttempt((n) => n + 1)}>
            Try again
          </Button>
        </div>
      ) : null}
      <label className="tk-switch">
        <span>
          <b>Use for later tasks too</b>
          <span>Without it the choice counts for this task only.</span>
        </span>
        <Toggle checked={persist} disabled={Boolean(sending)} onChange={setPersist} />
      </label>
      <div className="tk-choices">
        <Button size="sm" variant="primary" loading={sending === "assign"} disabled={!complete || Boolean(sending)} onClick={() => void answer("assign")}>
          Assign
        </Button>
        {!decision.choices.length || decision.choices.some((c) => c.id === "cancel") ? (
          <Button size="sm" variant="ghost" loading={sending === "cancel"} disabled={Boolean(sending)} onClick={() => void answer("cancel")}>
            Cancel the task
          </Button>
        ) : null}
      </div>
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}

/* Says that an agent costs money for each call, or nothing. */
function paidOf(agent: ProfileChoice | undefined): string {
  if (!agent) return "";
  const account = paidAccount(agent);
  return account ? "Uses the paid account " + account.label + ". Each call costs money." : agent.paid ? "Paid by use. Each call costs money." : "";
}

/* The coordinator of a task has no "lana-" in front; its profile does. */
function leadProfile(agents: ProfileChoice[] | undefined, coordinator: string): string {
  return agents?.find((a) => a.profile_id === coordinator || a.profile_id === "lana-" + coordinator)?.profile_id ?? "";
}

/* The lead wants another plan. It says why, and Lana says what that does. */
export function PlanChangeDecision({ feed, task, decision, plain }: Props) {
  const labelOf = useTaskAgentLabel(feed.scope);
  const [sending, setSending] = useState("");
  const [error, setError] = useState("");
  const impact = useMemo(() => (decision.plan ? planDiff(task.plan, decision.plan) : null), [task.plan, decision.plan]);
  const answer = async (response: string) => {
    setSending(response);
    setError("");
    try {
      await feed.decide(task, decision, response);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSending("");
    }
  };
  return (
    <section className={cn("tk-decision", plain && "is-plain")} aria-label={"Decision: " + decision.title}>
      <h3>{decision.title}</h3>
      <DecisionText text={decision.reason} />
      {impact ? <PlanImpactView impact={impact} /> : null}
      <p className="tk-decision-quiet">
        {(task.coordinator ? labelOf(task.coordinator) : "The lead") + " proposed this. Nothing changes until you answer."}
      </p>
      <div className="tk-choices">
        <Button size="sm" variant="primary" icon="check" loading={sending === "approve"} disabled={Boolean(sending)} onClick={() => void answer("approve")}>
          Approve change
        </Button>
        <Button size="sm" loading={sending === "reject"} disabled={Boolean(sending)} onClick={() => void answer("reject")}>
          Keep the plan
        </Button>
      </div>
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}
