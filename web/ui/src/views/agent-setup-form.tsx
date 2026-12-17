import { useState } from "react";
import type { FormEvent, ReactNode } from "react";
import assistant from "../../../../internal/agenthome/templates/assistant.md?raw";
import coder from "../../../../internal/agenthome/templates/coder.md?raw";
import worker from "../../../../internal/agenthome/templates/worker.md?raw";
import { Button, Field, Input, Radio, Select, Textarea } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentFolder } from "./agent-folder";
import { AGENT_ID_HINT, AGENT_ID_RULE, MAX_DISPLAY_NAME, availableAgentId } from "./agent-label";
import type { SetupAgentDraft } from "./setup-draft";

export const AGENT_TEMPLATES = [
  {
    value: "assistant",
    text: assistant,
    label: "Everyday help",
    icon: "messages-square",
    description: "Plan your week, research topics and draft messages.",
  },
  {
    value: "coder",
    text: coder,
    label: "Coding",
    icon: "code-xml",
    description: "Read your code, fix bugs and run tests.",
  },
  {
    value: "worker",
    text: worker,
    label: "Step-by-step tasks",
    icon: "list-checks",
    description: "Organize files, check the results and report back.",
  },
  {
    value: "custom",
    text: "",
    label: "Custom",
    icon: "pen-line",
    description: "Write your own instructions for this agent.",
  },
];

// Preview the same files Go embeds. Only an explicit custom style sends text.
function withName(text: string, agent: SetupAgentDraft) {
  return text.replaceAll("{{name}}", () => agent.displayName.trim() || agent.name || "[agent name]");
}

export function workingStyle(agent: SetupAgentDraft) {
  return agent.template === "custom"
    ? { template: "assistant", instructions: withName(agent.instructions, agent) }
    : { template: agent.template };
}

function StylePreview({ text }: { text: string }) {
  const [intro, ...points] = text.trim().split("\n- ");
  return (
    <div className="agent-style-text" aria-live="polite">
      {intro}
      {points.length > 0 && <ul>{points.map((point) => <li key={point}>{point}</li>)}</ul>}
    </div>
  );
}

export const TOOL_PERMISSIONS = [
  { value: "ask", label: "Ask before risky tools" },
  { value: "trust", label: "Run tools without asking" },
  { value: "never", label: "Block risky tools" },
];

interface AgentSetupFormProps {
  agent: SetupAgentDraft;
  onChange: (next: SetupAgentDraft) => void;
  onSubmit: () => void;
  busy: boolean;
  agents?: readonly { name: string }[];
  defaultFolder?: string;
  showAdvanced?: boolean;
  conflict?: boolean;
  advanced?: ReactNode;
  children: ReactNode;
}

/* First setup and subsequent agents share the same defaults and validation.
   The caller supplies model choices when the wizard hasn't already done so. */
export function AgentSetupForm({
  agent,
  onChange,
  onSubmit,
  busy,
  agents = [],
  defaultFolder,
  showAdvanced = false,
  conflict = false,
  advanced,
  children,
}: AgentSetupFormProps) {
  const [expanded, setExpanded] = useState(showAdvanced);
  const [idTouched, setIdTouched] = useState(
    () => agent.name !== "default" && agent.name !== availableAgentId(agent.displayName, agents)
  );
  const [nameError, setNameError] = useState("");
  const [idError, setIdError] = useState("");
  const [styleError, setStyleError] = useState("");
  const [preview, setPreview] = useState(false);
  const style = AGENT_TEMPLATES.find((item) => item.value === agent.template);
  const custom = agent.template === "custom";
  const open = expanded || conflict;

  function update(field: keyof SetupAgentDraft, value: string) {
    if (conflict) setExpanded(true);
    const next = { ...agent, [field]: value };
    if (field === "displayName") {
      setNameError("");
      if (!idTouched) next.name = availableAgentId(value, agents);
    }
    if (field === "name") setIdTouched(true);
    if (field === "template" || field === "instructions") setStyleError("");
    if (field === "name" || !idTouched) setIdError("");
    onChange(next);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    const name = agent.displayName.trim();
    if (!name || Array.from(name).length > MAX_DISPLAY_NAME) {
      setNameError(name ? "Use up to " + MAX_DISPLAY_NAME + " characters." : "Enter a name for this agent.");
      form.querySelector<HTMLInputElement>('input[name="name"]')?.focus();
      return;
    }
    const id = agent.name.trim();
    if (!AGENT_ID_RULE.test(id) || id === "archived") {
      setIdError(id === "archived"
        ? "This ID opens the chat archive. Choose a different ID."
        : "The ID is not valid. " + AGENT_ID_HINT);
      setExpanded(true);
      requestAnimationFrame(() => form.querySelector<HTMLInputElement>('input[name="id"]')?.focus());
      return;
    }
    if (custom && !agent.instructions.trim()) {
      setExpanded(true);
      setStyleError("Write some instructions or select a built-in style.");
      requestAnimationFrame(() => form.querySelector<HTMLTextAreaElement>('textarea[name="instructions"]')?.focus());
      return;
    }
    onSubmit();
  }

  return (
    <form className="agent-setup-form" onSubmit={submit} noValidate>
      <Field label="Name" error={nameError}>
        <Input
          data-autofocus
          name="name"
          placeholder="Research assistant"
          value={agent.displayName}
          autoComplete="off"
          required
          disabled={busy}
          maxLength={MAX_DISPLAY_NAME}
          onChange={(event) => update("displayName", event.target.value)}
        />
      </Field>
      <Field
        label="What should this agent do? (optional)"
        hint="Teach it in chat as you go. Try “Always start my weekly reports with the risks.”"
      >
        <Textarea
          name="job"
          value={agent.job}
          placeholder="Help me prepare weekly reports."
          rows={3}
          maxLength={4000}
          disabled={busy}
          onChange={(event) => update("job", event.target.value)}
        />
      </Field>

      <Button
        variant="ghost"
        size="sm"
        className="agent-setup-expand"
        icon={open ? "chevron-down" : "chevron-right"}
        aria-expanded={open}
        disabled={busy || conflict}
        onClick={() => setExpanded(!open)}
      >
        Advanced settings
      </Button>
      {open ? (
        <div className="agent-setup-options">
          <fieldset className="agent-roles" disabled={busy}>
            <legend className="label">Working style</legend>
            {AGENT_TEMPLATES.map(({ value, icon, label, description }) => (
              <label key={value} className="agent-role">
                <Ic name={icon} size={17} />
                <span>
                  <span className="label">{label}</span>
                  <span className="hint">
                    {value === "custom" && agent.instructions.trim() && !custom
                      ? "Return to your custom draft."
                      : description}
                  </span>
                </span>
                <Radio
                  name="template"
                  value={value}
                  checked={agent.template === value}
                  onChange={() => update("template", value)}
                />
              </label>
            ))}
          </fieldset>
          {custom ? (
            <Field
              label="Custom instructions"
              error={styleError}
              hint={agent.instructions.includes("{{name}}")
                ? "Lana replaces {{name}} with the agent’s name when you create it."
                : "These apply only to this agent. You can edit them later in Instructions & memory."}
            >
              <Textarea
                name="instructions"
                value={agent.instructions}
                placeholder="Ask who the audience is before drafting. Use short sentences and end with one next step."
                rows={8}
                required
                disabled={busy}
                onChange={(event) => update("instructions", event.target.value)}
              />
            </Field>
          ) : style ? (
            <div className="agent-style-preview">
              <div className="agent-style-actions">
                <Button
                  size="sm"
                  variant="ghost"
                  icon={preview ? "chevron-down" : "chevron-right"}
                  aria-expanded={preview}
                  onClick={() => setPreview(!preview)}
                >
                  {preview ? "Hide instructions" : "View instructions"}
                </Button>
                {!agent.instructions.trim() && (
                  <Button
                    size="sm"
                    icon="pen-line"
                    disabled={busy}
                    onClick={(event) => {
                      const form = event.currentTarget.form;
                      if (conflict) setExpanded(true);
                      onChange({ ...agent, template: "custom", instructions: style.text.trimEnd() });
                      requestAnimationFrame(() => form?.querySelector<HTMLTextAreaElement>('textarea[name="instructions"]')?.focus());
                    }}
                  >
                    Customize
                  </Button>
                )}
              </div>
              {preview && <StylePreview text={withName(style.text, agent)} />}
            </div>
          ) : null}
          <AgentFolder
            value={agent.workspace}
            defaultFolder={defaultFolder}
            coding={agent.template === "coder"}
            disabled={busy}
            onChange={(value) => update("workspace", value)}
          />
          {advanced}
          <Field label="Tool permission">
            <Select
              aria-label="Tool permission"
              options={TOOL_PERMISSIONS}
              value={agent.permission}
              disabled={busy}
              onChange={(value) => update("permission", value)}
            />
          </Field>
          <Field label="ID" hint="Used in links and @mentions. You can’t change it later." error={idError}>
            <Input
              name="id"
              value={agent.name}
              autoComplete="off"
              spellCheck={false}
              maxLength={32}
              required
              disabled={busy}
              onChange={(event) => update("name", event.target.value)}
            />
          </Field>
        </div>
      ) : null}
      {children}
    </form>
  );
}
