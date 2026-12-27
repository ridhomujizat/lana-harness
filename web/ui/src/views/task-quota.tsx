import { useEffect, useState } from "react";
import { listChoices } from "../api/orchestration";
import type { ProfileChoice, Task, TaskDecision, TaskScope } from "../api/orchestration";
import { Button, Field, Select } from "../ui/gr8r";

/* The agent of a step has no quota left. The owner can give the step to an
   agent that can do it now; without an answer Lana waits for the quota. */
export function QuotaAgents({ scope, task, decision, busy, sending, onPick }: {
  scope: TaskScope | null;
  task: Task;
  decision: TaskDecision;
  busy: boolean;
  sending: boolean;
  onPick: (agent: string) => void;
}) {
  const [agents, setAgents] = useState<ProfileChoice[]>([]);
  const [picked, setPicked] = useState("");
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
  const value = agents.some((a) => a.profile_id === picked) ? picked : first?.profile_id ?? "";
  if (!first) return null;
  return (
    <>
      <div className="tk-quota-pick">
        <Field label="Give the step to">
          <Select
            aria-label="Give the step to"
            value={value}
            disabled={busy}
            onChange={setPicked}
            options={agents.map((a) => ({ value: a.profile_id, label: a.name, group: a.kind === "agent" ? "Lana agents" : "Tools" }))}
          />
        </Field>
      </div>
      <Button size="sm" variant="primary" loading={sending} disabled={busy} onClick={() => onPick(value)}>
        {"Use " + (agents.find((a) => a.profile_id === value)?.name ?? "this agent")}
      </Button>
    </>
  );
}
