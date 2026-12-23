import { useEffect, useState } from "react";
import { errorMessage } from "../api/client";
import { getCodingAgents, putCodingAgent } from "../api/coding-agents";
import type { CodingAgent, CodingAgentId, CodingAgentPart, CodingAgents } from "../api/coding-agents";
import { Badge, Button, Skeleton } from "../ui/gr8r";
import type { BadgeProps } from "../ui/gr8r";
import { AgentLogo } from "./agent-logo";
import { SettingsPanel, SettingsTabs, StatusLine } from "./settings-pages";

/* Spec 97 REQ-MSY-050: Settings > Hooks. One setup per agent
   for the Workbench hooks (specs 69, 77, 90) and shared memory. */

const NAMES: Record<CodingAgentId, string> = { claude: "Claude Code", codex: "Codex", agy: "Antigravity" };

const STATES: Record<CodingAgent["state"], { label: string; tone: BadgeProps["tone"] }> = {
  absent: { label: "Not found", tone: "gray" },
  none: { label: "Not installed", tone: "gray" },
  outdated: { label: "Update needed", tone: "amber" },
  installed: { label: "Installed", tone: "green" },
};

const PARTS: Record<CodingAgentPart, string> = { workbench: "the Workbench hooks", memory: "shared memory" };

/* Spec 90 REQ-WCH-005: Codex runs a new or changed hook only after it is
   trusted once in Codex. */
const CODEX_HOOK_TRUST = "Codex asks you to trust new hooks once: run /hooks in Codex and trust Lana's.";

function stateText(agent: CodingAgent): string {
  switch (agent.state) {
    case "absent":
      return "Not on this laptop. Install it and open it once, then reload this page.";
    case "none":
      return "Not connected to Lana yet.";
    case "outdated":
      return "Missing or from an older Lana: " + agent.missing.map((part) => PARTS[part]).join(" and ") + ".";
    case "installed":
      return "The Workbench follows its work, and it reads and writes shared memory.";
  }
}

function AgentRow({ agent, allowed, busy, onChange }: {
  agent: CodingAgent;
  allowed: boolean;
  busy: boolean;
  onChange: (install: boolean) => void;
}) {
  const state = STATES[agent.state];
  const name = NAMES[agent.id];
  const some = agent.state === "installed" || agent.state === "outdated";
  const action = agent.state === "installed" ? "Reinstall" : agent.state === "outdated" ? "Update" : "Install";
  return (
    <li className="srow" aria-label={name}>
      <div>
        <div className="t">
          <AgentLogo agent={agent.id} size={18} />
          {name}
          <Badge tone={state.tone}>{state.label}</Badge>
        </div>
        <div className="d">
          {stateText(agent)}
          {agent.id === "codex" && some ? " " + CODEX_HOOK_TRUST : ""}
        </div>
        {agent.error ? <p role="alert" className="coding-agent-error">{agent.error}</p> : null}
      </div>
      {agent.state !== "absent" && allowed ? (
        <div className="coding-agent-actions">
          {some ? (
            <Button variant="ghost" size="sm" disabled={busy} aria-label={"Remove from " + name} onClick={() => onChange(false)}>
              Remove
            </Button>
          ) : null}
          <Button
            variant={agent.state === "installed" ? "secondary" : "primary"}
            size="sm"
            disabled={busy}
            aria-label={action + " in " + name}
            onClick={() => onChange(true)}
          >
            {action}
          </Button>
        </div>
      ) : null}
    </li>
  );
}

export function CodingAgentsSection() {
  const [data, setData] = useState<CodingAgents>();
  const [error, setError] = useState("");
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    getCodingAgents().then(
      (next) => alive && setData(next),
      (failure) => alive && setError(errorMessage(failure))
    );
    return () => {
      alive = false;
    };
  }, []);

  async function change(id: CodingAgentId, install: boolean) {
    setBusy(true);
    setError("");
    setStatus("");
    try {
      const next = await putCodingAgent(id, install);
      setData(next);
      if (!next.agents.find((agent) => agent.id === id)?.error) {
        setStatus(
          install
            ? NAMES[id] + " is set up. Restart its open sessions to apply it."
            : "Removed from " + NAMES[id] + ". Your shared notes stay in Lana."
        );
      }
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="sblock" aria-labelledby="settings-coding-agents-title">
      <div className="settings-card-head">
        <div>
          <h2 id="settings-coding-agents-title">Coding agents</h2>
          <p>
            Each agent gets the Workbench hooks, so the Workbench follows its worktree, and shared memory: a hook and the
            lana-memory MCP server.
          </p>
        </div>
      </div>
      <StatusLine text={status} />
      {error ? <p role="alert" className="coding-agent-error">{error}</p> : null}
      {data ? (
        <>
          <ul className="coding-agent-list">
            {data.agents.map((agent) => (
              <AgentRow
                key={agent.id}
                agent={agent}
                allowed={data.allowed}
                busy={busy}
                onChange={(install) => void change(agent.id, install)}
              />
            ))}
          </ul>
          {!data.allowed ? (
            <p className="coding-agent-note">Only the main Lana on this laptop can change these.</p>
          ) : data.projects === 0 ? (
            <p className="coding-agent-note">
              No project shares memory on this laptop yet. Run <code>lana memory init</code> in a project folder.
            </p>
          ) : null}
        </>
      ) : error ? null : (
        <div className="settings-loading-inline" aria-busy="true">
          <Skeleton width={200} height={12} />
        </div>
      )}
    </section>
  );
}

export function SettingsHooksPage() {
  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="hooks" />
      <SettingsPanel
        active="hooks"
        title="Hooks"
        description="Connect the coding agents on this laptop to Lana. After Lana updates, update or reinstall them here."
      >
        <CodingAgentsSection />
      </SettingsPanel>
    </main>
  );
}
