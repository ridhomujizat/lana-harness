/* eslint-disable react-hooks/set-state-in-effect -- the tab resets its load state before each request, as in workspace.js */
import { useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { ApiError, errorMessage } from "../../api/client";
import { isErrorCode, loadAgentTab, updateAgent } from "../../api/agents";
import type { Agent } from "../../api/agents";
import { getWorkbenchOptions } from "../../api/workbench-options";
import type {
  WorkbenchAgentOptions,
  WorkbenchOptionChoice,
} from "../../api/workbench-options";
import { listWorkbenchFolders } from "../../api/workbench";
import type { ConfigWorkbench } from "../../api/settings";
import { Button, IconButton, Input, Radio, Select, Toggle } from "../../ui/gr8r";
import type { SelectOption } from "../../ui/gr8r";
import { ErrorNotice, Loading } from "../../ui/ui";
import { Ic } from "../../ui/icons";
import { AgentAvatar } from "../agent-avatar";
import { displayLabel } from "../agent-label";
import { AgentLogo, agentLogoSvg } from "../agent-logo";
import { ProviderLogo } from "../router/provider-logo";
import { gr8rColor } from "../presence";
import "../../styles/agent-workbench.css";

/* API-WBA-001, API-WBA-002: the Workbench tab of an agent's settings. The
   owner picks the coding agents, their account, model and permission mode,
   the folders they may work in, how many run at once and who answers asks. */

type AnswerRule = "light" | "full_auto";

interface AgentFormRow {
  id: string;
  allowed: boolean;
  account: string;
  model: string;
  permission: string;
}

interface WorkbenchForm {
  enabled: boolean;
  max_agents: number;
  answers: AnswerRule;
  folders: string[];
  agents: AgentFormRow[];
}

const MIN_MAX_AGENTS = 1;
const MAX_MAX_AGENTS = 10;
const DEFAULT_MAX_AGENTS = 3;
const EMPTY_FOLDERS: string[] = [];
const PHONE_QUERY = "(max-width: 760px)";

function usePhoneLayout(): boolean {
  const [phone, setPhone] = useState(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return false;
    }
    return window.matchMedia(PHONE_QUERY).matches;
  });
  useEffect(() => {
    if (typeof window.matchMedia !== "function") {
      return undefined;
    }
    const query = window.matchMedia(PHONE_QUERY);
    const update = () => setPhone(query.matches);
    query.addEventListener?.("change", update);
    return () => query.removeEventListener?.("change", update);
  }, []);
  return phone;
}

function normalizeOption(raw: WorkbenchAgentOptions): WorkbenchAgentOptions {
  return {
    ...raw,
    id: String(raw.id || ""),
    name: String(raw.name || raw.id || ""),
    installed: raw.installed === true,
    ready: String(raw.ready || "unknown"),
    accounts: Array.isArray(raw.accounts) ? raw.accounts : [],
    models: Array.isArray(raw.models) ? raw.models : [],
    permissions: Array.isArray(raw.permissions) ? raw.permissions : [],
    fixed: raw.fixed && typeof raw.fixed === "object" ? raw.fixed : {},
    limits: Array.isArray(raw.limits) ? raw.limits.map(String) : [],
  };
}

function fixedAccount(option: WorkbenchAgentOptions): string {
  return (option.fixed?.account || "").trim();
}

function fixedModel(option: WorkbenchAgentOptions): string {
  return (option.fixed?.model || "").trim();
}

/* dsh has one permission mode and offers no choice (REQ-WBA-071). */
function fixedPermission(option: WorkbenchAgentOptions, value?: string): string {
  const explicit = (option.fixed?.permission || "").trim();
  if (explicit) {
    return explicit;
  }
  if (option.permissions.length === 1) {
    const only = option.permissions[0];
    if (only && (!value || only.id === value)) {
      return only.label || "Ask";
    }
  }
  return "";
}

function permissionNeedsFullAuto(
  option: WorkbenchAgentOptions,
  permission: string
): boolean {
  return option.permissions.some(
    (choice) => choice.id === permission && choice.needs_full_auto === true
  );
}

function defaultPermission(
  option: WorkbenchAgentOptions,
  fullAuto: boolean
): string {
  const choices = option.permissions.filter(
    (choice) => fullAuto || choice.needs_full_auto !== true
  );
  const first = choices[0] || option.permissions[0];
  return first ? first.id : "ask";
}

function withDefault(
  choices: WorkbenchOptionChoice[]
): WorkbenchOptionChoice[] {
  if (choices.some((choice) => choice.id === "")) {
    return choices;
  }
  return [{ id: "", label: "Default" }, ...choices];
}

function toSelectOptions(
  choices: WorkbenchOptionChoice[],
  current: string
): SelectOption[] {
  const options: SelectOption[] = choices.map((choice) => ({
    value: choice.id,
    label: choice.label || choice.id,
  }));
  if (current && !options.some((option) => option.value === current)) {
    options.push({ value: current, label: current });
  }
  return options;
}

function fallbackOption(id: string): WorkbenchAgentOptions {
  return {
    id,
    name: id,
    installed: true,
    ready: "unknown",
    accounts: [{ id: "", label: "Default" }],
    models: [{ id: "", label: "Default" }],
    permissions: [{ id: "ask", label: "Ask" }],
    fixed: {},
    limits: [],
  };
}

function buildForm(
  config: ConfigWorkbench | null | undefined,
  apiOptions: WorkbenchAgentOptions[]
): { form: WorkbenchForm; options: WorkbenchAgentOptions[] } {
  const record = config || {};
  const answers: AnswerRule =
    record.answers === "full_auto" ? "full_auto" : "light";
  const enabled = record.enabled === true;
  const storedMax = Number(record.max_agents);
  const max_agents =
    Number.isInteger(storedMax) &&
    storedMax >= MIN_MAX_AGENTS &&
    storedMax <= MAX_MAX_AGENTS
      ? storedMax
      : DEFAULT_MAX_AGENTS;
  const folders = Array.isArray(record.folders)
    ? record.folders.map(String).filter((folder) => folder !== "")
    : [];
  const savedAgents = Array.isArray(record.agents) ? record.agents : [];
  const options = apiOptions.slice();
  for (const saved of savedAgents) {
    const id = String(saved && saved.id ? saved.id : "");
    if (id && !options.some((option) => option.id === id)) {
      options.push(fallbackOption(id));
    }
  }
  const agents: AgentFormRow[] = options.map((option) => {
    const saved = savedAgents.find(
      (entry) => String(entry && entry.id ? entry.id : "") === option.id
    );
    if (saved) {
      return {
        id: option.id,
        allowed: true,
        account: String(saved.account || ""),
        model: String(saved.model || ""),
        permission: String(
          saved.permission || defaultPermission(option, answers === "full_auto")
        ),
      };
    }
    return {
      id: option.id,
      allowed: false,
      account: "",
      model: "",
      permission: defaultPermission(option, answers === "full_auto"),
    };
  });
  return {
    options,
    form: { enabled, max_agents, answers, folders, agents },
  };
}

function serialize(form: WorkbenchForm): ConfigWorkbench {
  return {
    enabled: form.enabled,
    max_agents: form.max_agents,
    answers: form.answers,
    folders: form.folders.slice(),
    agents: form.agents
      .filter((row) => row.allowed)
      .map((row) => ({
        id: row.id,
        account: row.account,
        model: row.model,
        permission: row.permission,
      })),
  };
}

function folderProblem(path: string, existing: string[]): string {
  if (!path) {
    return "Enter a folder path.";
  }
  if (path === "/" || path === "~" || path === "~/") {
    return "Choose a folder inside your home folder.";
  }
  if (!path.startsWith("/") && !path.startsWith("~/")) {
    return "A folder must be absolute or start with ~/.";
  }
  if (existing.includes(path)) {
    return "This folder is already listed.";
  }
  return "";
}

function validateForm(form: WorkbenchForm, options: WorkbenchAgentOptions[]): string {
  if (
    !Number.isInteger(form.max_agents) ||
    form.max_agents < MIN_MAX_AGENTS ||
    form.max_agents > MAX_MAX_AGENTS
  ) {
    return (
      "Most at once must be a whole number from " +
      MIN_MAX_AGENTS +
      " to " +
      MAX_MAX_AGENTS +
      "."
    );
  }
  for (const folder of form.folders) {
    const problem = folderProblem(folder, []);
    if (problem) {
      return problem;
    }
  }
  if (form.answers !== "full_auto") {
    for (const row of form.agents) {
      if (!row.allowed) {
        continue;
      }
      const option = options.find((item) => item.id === row.id);
      if (option && permissionNeedsFullAuto(option, row.permission)) {
        return "A permission mode that never asks can be saved only with Full auto.";
      }
    }
  }
  return "";
}

function readyLabel(option: WorkbenchAgentOptions): string {
  if (!option.installed) {
    return "Not installed";
  }
  switch (option.ready) {
    case "signed_in":
      return "Signed in";
    case "signed_out":
      return "Signed out";
    case "key_set":
      return "API key set";
    case "key_missing":
      return "API key missing";
    default:
      return "Status unknown";
  }
}

function readyNeedsAttention(option: WorkbenchAgentOptions): boolean {
  return (
    !option.installed ||
    option.ready === "signed_out" ||
    option.ready === "key_missing"
  );
}

function accountChoiceLabel(option: WorkbenchAgentOptions, account: string): string {
  const choices = withDefault(option.accounts);
  const found = choices.find((choice) => choice.id === account);
  return found ? found.label || found.id || "Default" : account || "Default";
}

function modelChoiceLabel(option: WorkbenchAgentOptions, model: string): string {
  const fixed = fixedModel(option);
  if (fixed) {
    return fixed;
  }
  const choices = withDefault(option.models);
  const found = choices.find((choice) => choice.id === model);
  return found ? found.label || found.id || "Default" : model || "Default";
}

function permissionChoiceLabel(option: WorkbenchAgentOptions, permission: string): string {
  const fixed = fixedPermission(option, permission);
  if (fixed) {
    return fixed;
  }
  const found = option.permissions.find((choice) => choice.id === permission);
  return found ? found.label || found.id : permission || "Ask";
}

function agentSummary(row: AgentFormRow, option: WorkbenchAgentOptions): string {
  const parts: string[] = [];
  if (!fixedAccount(option)) {
    parts.push(accountChoiceLabel(option, row.account));
  }
  parts.push(modelChoiceLabel(option, row.model));
  parts.push(permissionChoiceLabel(option, row.permission));
  return parts.join(" · ");
}

function ToolIcon({ id }: { id: string }) {
  if (id === "claude-code") {
    const svg = agentLogoSvg("claude");
    return (
      <span className="wrk-tool-tile wrk-tool-claude" aria-hidden="true">
        {svg ? (
          <span
            className="wrk-tool-svg"
            dangerouslySetInnerHTML={{ __html: svg }}
          />
        ) : null}
      </span>
    );
  }
  if (id === "codex") {
    return (
      <span className="wrk-tool-tile wrk-tool-codex" aria-hidden="true">
        <AgentLogo agent="codex" size={20} />
      </span>
    );
  }
  if (id === "antigravity") {
    return (
      <span className="wrk-tool-tile wrk-tool-agy" aria-hidden="true">
        <AgentLogo agent="agy" size={20} />
      </span>
    );
  }
  if (id === "command-code") {
    return (
      <ProviderLogo
        logo="commandcode"
        name="Command Code"
        size={32}
        className="wrk-tool-pl wrk-tool-commandcode"
      />
    );
  }
  if (id === "dsh") {
    return (
      <ProviderLogo
        logo="deepseek"
        name="dsh"
        size={32}
        className="wrk-tool-pl wrk-tool-dsh"
      />
    );
  }
  if (id === "omp") {
    return (
      <span className="wrk-tool-tile wrk-tool-omp" aria-hidden="true">
        π<i />
      </span>
    );
  }
  return (
    <span className="wrk-tool-tile" aria-hidden="true">
      {(id || "?").slice(0, 2).toLowerCase()}
    </span>
  );
}

interface FieldControlProps {
  option: WorkbenchAgentOptions;
  value: string;
  fullAuto: boolean;
  disabled: boolean;
  onChange: (value: string) => void;
}

function AccountControl({
  option,
  value,
  disabled,
  onChange,
}: FieldControlProps) {
  const fixed = fixedAccount(option);
  if (fixed) {
    return <span className="wrk-fixed">{fixed}</span>;
  }
  if (option.accounts.length === 0) {
    return <span className="wrk-fixed">Default</span>;
  }
  return (
    <Select
      aria-label={option.name + " account"}
      options={toSelectOptions(withDefault(option.accounts), value)}
      value={value}
      disabled={disabled}
      onChange={onChange}
    />
  );
}

function ModelControl({
  option,
  value,
  disabled,
  onChange,
}: FieldControlProps) {
  const fixed = fixedModel(option);
  if (fixed) {
    return <span className="wrk-fixed">{fixed}</span>;
  }
  if (option.models.length === 0) {
    return <span className="wrk-fixed">Default</span>;
  }
  return (
    <Select
      aria-label={option.name + " model"}
      options={toSelectOptions(withDefault(option.models), value)}
      value={value}
      disabled={disabled}
      onChange={onChange}
    />
  );
}

function PermissionControl({
  option,
  value,
  fullAuto,
  disabled,
  onChange,
}: FieldControlProps) {
  const fixed = fixedPermission(option, value);
  if (fixed) {
    return <span className="wrk-fixed">{fixed}</span>;
  }
  const choices = option.permissions.filter(
    (choice) => fullAuto || choice.needs_full_auto !== true
  );
  const current = option.permissions.find((choice) => choice.id === value);
  const shown = choices.slice();
  if (current && !shown.some((choice) => choice.id === value)) {
    shown.push(current);
  }
  const options = shown.map((choice) => ({
    value: choice.id,
    label: choice.label || choice.id,
  }));
  if (value && !options.some((choice) => choice.value === value)) {
    options.push({ value, label: value });
  }
  return (
    <Select
      aria-label={option.name + " permission"}
      options={options}
      value={value}
      disabled={disabled}
      onChange={onChange}
    />
  );
}

function AnswerList() {
  return (
    <>
      <div className="wrk-guide-col wrk-guide-light">
        <h4 className="wrk-guide-title">Answers by itself</h4>
        <ul className="wrk-guide-list">
          <li>
            <Ic name="check" size={14} />
            <span>Read files and search</span>
          </li>
          <li>
            <Ic name="check" size={14} />
            <span>Edit files in its worktree</span>
          </li>
          <li>
            <Ic name="check" size={14} />
            <span>Run tests, builds and linters</span>
          </li>
          <li>
            <Ic name="check" size={14} />
            <span>A detail your message already settles</span>
          </li>
        </ul>
      </div>
      <div className="wrk-guide-col wrk-guide-heavy">
        <h4 className="wrk-guide-title">Asks you</h4>
        <ul className="wrk-guide-list">
          <li>
            <Ic name="user" size={14} />
            <span>Delete data, or change git history</span>
          </li>
          <li>
            <Ic name="user" size={14} />
            <span>git push, publish or deploy</span>
          </li>
          <li>
            <Ic name="user" size={14} />
            <span>Anything outside the folder, or credentials</span>
          </li>
          <li>
            <Ic name="user" size={14} />
            <span>Spend money, change the scope, choose the product</span>
          </li>
          <li>
            <Ic name="user" size={14} />
            <span>Anything it is not sure about</span>
          </li>
        </ul>
      </div>
    </>
  );
}

export interface WorkbenchTabProps {
  name: string;
}

export function WorkbenchTab({ name }: WorkbenchTabProps) {
  const phone = usePhoneLayout();
  const [status, setStatus] = useState<"loading" | "ready" | "error">("loading");
  const [options, setOptions] = useState<WorkbenchAgentOptions[]>([]);
  const [form, setForm] = useState<WorkbenchForm | null>(null);
  const [baseline, setBaseline] = useState<WorkbenchForm | null>(null);
  const [row, setRow] = useState<Partial<Agent>>({});
  const [version, setVersion] = useState("");
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState("");
  const [restartNotice, setRestartNotice] = useState(false);
  const [error, setError] = useState("");
  const [details, setDetails] = useState<unknown[]>([]);
  const [stale, setStale] = useState(false);
  const [reloadToken, setReloadToken] = useState(0);
  const [addingFolder, setAddingFolder] = useState(false);
  const [folderDraft, setFolderDraft] = useState("");
  const [folderDraftError, setFolderDraftError] = useState("");
  const [folderInfo, setFolderInfo] = useState<
    Record<string, { display: string; branch: string }>
  >({});
  const [openAgentId, setOpenAgentId] = useState("");

  useEffect(() => {
    let alive = true;
    setStatus("loading");
    setError("");
    setDetails([]);
    setStale(false);
    setNotice("");
    setRestartNotice(false);
    setOptions([]);
    setForm(null);
    setBaseline(null);
    setRow({});
    setAddingFolder(false);
    setFolderDraft("");
    setFolderDraftError("");
    setFolderInfo({});
    setOpenAgentId("");
    Promise.all([loadAgentTab(name), getWorkbenchOptions()])
      .then(([tab, response]) => {
        if (!alive) {
          return;
        }
        const rawAgents =
          response && Array.isArray(response.agents)
            ? response.agents.map(normalizeOption)
            : [];
        const built = buildForm(tab.agent ? tab.agent.workbench : undefined, rawAgents);
        setOptions(built.options);
        setForm(built.form);
        setBaseline(built.form);
        setVersion(tab.version || "");
        setRow(tab.row || {});
        setStatus("ready");
      })
      .catch((failure) => {
        if (!alive) {
          return;
        }
        setError(errorMessage(failure));
        setDetails(failure instanceof ApiError ? failure.details : []);
        setStatus("error");
      });
    return () => {
      alive = false;
    };
  }, [name, reloadToken]);

  const folders = form ? form.folders : EMPTY_FOLDERS;
  useEffect(() => {
    if (folders.length === 0) {
      return undefined;
    }
    let alive = true;
    Promise.all(
      folders.map(async (folder) => {
        try {
          const list = await listWorkbenchFolders(folder);
          return {
            folder,
            display: String(list && list.display ? list.display : ""),
            branch: String(list && list.branch ? list.branch : ""),
          };
        } catch {
          return { folder, display: "", branch: "" };
        }
      })
    ).then((entries) => {
      if (!alive) {
        return;
      }
      setFolderInfo((current) => {
        const next = { ...current };
        for (const entry of entries) {
          next[entry.folder] = {
            display: entry.display,
            branch: entry.branch,
          };
        }
        return next;
      });
    });
    return () => {
      alive = false;
    };
  }, [folders]);

  const dirty = useMemo(() => {
    if (!form || !baseline) {
      return false;
    }
    return JSON.stringify(serialize(form)) !== JSON.stringify(serialize(baseline));
  }, [form, baseline]);

  function reload() {
    setReloadToken((current) => current + 1);
  }

  function change(updater: (current: WorkbenchForm) => WorkbenchForm) {
    setForm((current) => (current ? updater(current) : current));
    setNotice("");
    setRestartNotice(false);
    if (!stale) {
      setError("");
      setDetails([]);
    }
  }

  function toggleEnabled(checked: boolean) {
    change((current) => ({ ...current, enabled: checked }));
  }

  function stepMax(delta: number) {
    change((current) => ({
      ...current,
      max_agents: Math.max(
        MIN_MAX_AGENTS,
        Math.min(MAX_MAX_AGENTS, current.max_agents + delta)
      ),
    }));
  }

  function pickAnswers(next: AnswerRule) {
    change((current) => {
      if (current.answers === next) {
        return current;
      }
      if (next === "full_auto") {
        return { ...current, answers: next };
      }
      return {
        ...current,
        answers: next,
        agents: current.agents.map((item) => {
          const option = options.find((entry) => entry.id === item.id);
          if (!option || !permissionNeedsFullAuto(option, item.permission)) {
            return item;
          }
          return { ...item, permission: defaultPermission(option, false) };
        }),
      };
    });
  }

  function toggleAgent(id: string, checked: boolean) {
    change((current) => ({
      ...current,
      agents: current.agents.map((item) => {
        if (item.id !== id) {
          return item;
        }
        if (!checked) {
          return { ...item, allowed: false };
        }
        const option = options.find((entry) => entry.id === id);
        const permission =
          option &&
          current.answers !== "full_auto" &&
          permissionNeedsFullAuto(option, item.permission)
            ? defaultPermission(option, false)
            : item.permission;
        return { ...item, allowed: true, permission };
      }),
    }));
  }

  function setAgentField(
    id: string,
    field: "account" | "model" | "permission",
    value: string
  ) {
    change((current) => ({
      ...current,
      agents: current.agents.map((item) => {
        if (item.id !== id) {
          return item;
        }
        const next = { ...item };
        next[field] = value;
        return next;
      }),
    }));
  }

  function addFolder() {
    if (!form || saving) {
      return;
    }
    const path = folderDraft.trim();
    const problem = folderProblem(path, form.folders);
    if (problem) {
      setFolderDraftError(problem);
      return;
    }
    change((current) => ({ ...current, folders: current.folders.concat([path]) }));
    setFolderDraft("");
    setFolderDraftError("");
    setAddingFolder(false);
  }

  function removeFolder(path: string) {
    if (saving) {
      return;
    }
    change((current) => ({
      ...current,
      folders: current.folders.filter((folder) => folder !== path),
    }));
  }

  function discard() {
    if (!baseline || saving) {
      return;
    }
    setForm(baseline);
    setAddingFolder(false);
    setFolderDraft("");
    setFolderDraftError("");
    setOpenAgentId("");
    setNotice("");
    setRestartNotice(false);
    setError("");
    setDetails([]);
    setStale(false);
  }

  async function submit() {
    if (!form || !baseline || saving) {
      return;
    }
    setNotice("");
    setRestartNotice(false);
    setError("");
    setDetails([]);
    setStale(false);
    const problem = validateForm(form, options);
    if (problem) {
      setError(problem);
      return;
    }
    if (!dirty) {
      return;
    }
    if (!version) {
      setError("The config version is unavailable. Reload the page and try again.");
      return;
    }
    const payload = serialize(form);
    setSaving(true);
    try {
      const result = await updateAgent(name, { workbench: payload }, version);
      if (result && result.version) {
        setVersion(String(result.version));
      }
      setBaseline(form);
      setNotice("Changes saved.");
      setRestartNotice(Boolean(result && result.restart_required));
    } catch (failure) {
      if (isErrorCode(failure, "stale_version")) {
        setStale(true);
        setError(
          "This agent changed since you opened it. Reload the Workbench settings, then save again."
        );
      } else {
        setError(errorMessage(failure));
        setDetails(failure instanceof ApiError ? failure.details : []);
      }
    } finally {
      setSaving(false);
    }
  }

  if (status === "loading") {
    return (
      <div className="agent-tabs-state">
        <Loading label="Loading Workbench…" />
      </div>
    );
  }

  if (status === "error") {
    return (
      <div className="agent-tabs-state">
        <div role="alert">
          <ErrorNotice message={error} details={details} />
        </div>
        <Button size="sm" variant="secondary" onClick={reload}>
          Try again
        </Button>
      </div>
    );
  }

  if (!form || !baseline) {
    return null;
  }

  const enabledCount = form.agents.filter((item) => item.allowed).length;
  const displayName = displayLabel({ name, display_name: row.display_name }) || name;
  const agentColor = gr8rColor(row.color || "brand");
  const openRow = openAgentId
    ? form.agents.find((item) => item.id === openAgentId)
    : undefined;
  const openOption = openAgentId
    ? options.find((item) => item.id === openAgentId)
    : undefined;
  const fullAuto = form.answers === "full_auto";

  function controls(item: AgentFormRow, option: WorkbenchAgentOptions): ReactNode {
    return (
      <>
        <div className="wrk-agent-field">
          <AccountControl
            option={option}
            value={item.account}
            fullAuto={fullAuto}
            disabled={saving}
            onChange={(value) => setAgentField(item.id, "account", value)}
          />
        </div>
        <div className="wrk-agent-field">
          <ModelControl
            option={option}
            value={item.model}
            fullAuto={fullAuto}
            disabled={saving}
            onChange={(value) => setAgentField(item.id, "model", value)}
          />
        </div>
        <div className="wrk-agent-field">
          <PermissionControl
            option={option}
            value={item.permission}
            fullAuto={fullAuto}
            disabled={saving}
            onChange={(value) => setAgentField(item.id, "permission", value)}
          />
        </div>
      </>
    );
  }

  function limitsLine(option: WorkbenchAgentOptions): ReactNode {
    if (!option.limits || option.limits.length === 0) {
      return null;
    }
    return <p className="wrk-agent-limits">{option.limits.join(" ")}</p>;
  }

  const messages = (
    <>
      <div className="agent-tabs-live wrk-live" role="status" aria-live="polite">
        {notice ? (
          <p className="notice notice-ok wrk-notice">{notice}</p>
        ) : null}
        {restartNotice ? (
          <p className="notice notice-warn wrk-notice">
            Some changes need a daemon restart.{" "}
            <a href="#/settings/general">
              Restart the daemon in Settings › General
            </a>
            .
          </p>
        ) : null}
      </div>
      {error ? (
        <div className="wrk-error" role="alert">
          <ErrorNotice message={error} details={details} />
          {stale ? (
            <Button size="sm" variant="secondary" onClick={reload}>
              Reload settings
            </Button>
          ) : null}
        </div>
      ) : null}
    </>
  );

  const agentsSection =
    phone && openRow && openOption ? (
      <section className="wrk-section" aria-label="Coding agents">
        <div
          className="wrk-agent-detail"
          role="group"
          aria-label={openOption.name + " settings"}
        >
          <div className="wrk-agent-detail-head">
            <IconButton
              icon="chevron-left"
              size="sm"
              label="Back to coding agents"
              disabled={saving}
              onClick={() => setOpenAgentId("")}
            />
            <ToolIcon id={openOption.id} />
            <span className="wrk-agent-text">
              <span className="wrk-agent-name">{openOption.name}</span>
              <span
                className={
                  "wrk-agent-sub" +
                  (readyNeedsAttention(openOption) ? " is-warn" : "")
                }
              >
                {readyLabel(openOption)}
              </span>
            </span>
            <Toggle
              className="wrk-toggle"
              role="switch"
              aria-label={"Allow " + openOption.name}
              checked={openRow.allowed}
              disabled={saving}
              onChange={(checked) => toggleAgent(openRow.id, checked)}
            />
          </div>
          <div className="wrk-detail-field">
            <span className="wrk-detail-label">Account</span>
            <div className="wrk-detail-control">
              <AccountControl
                option={openOption}
                value={openRow.account}
                fullAuto={fullAuto}
                disabled={saving}
                onChange={(value) => setAgentField(openRow.id, "account", value)}
              />
            </div>
          </div>
          <div className="wrk-detail-field">
            <span className="wrk-detail-label">Model</span>
            <div className="wrk-detail-control">
              <ModelControl
                option={openOption}
                value={openRow.model}
                fullAuto={fullAuto}
                disabled={saving}
                onChange={(value) => setAgentField(openRow.id, "model", value)}
              />
            </div>
          </div>
          <div className="wrk-detail-field">
            <span className="wrk-detail-label">Permission mode</span>
            <div className="wrk-detail-control">
              <PermissionControl
                option={openOption}
                value={openRow.permission}
                fullAuto={fullAuto}
                disabled={saving}
                onChange={(value) =>
                  setAgentField(openRow.id, "permission", value)
                }
              />
            </div>
          </div>
          {limitsLine(openOption)}
        </div>
      </section>
    ) : (
      <section className="wrk-section" aria-label="Coding agents">
        <div className="wrk-section-head">
          <h2 className="wrk-section-title">Coding agents</h2>
          <span className="wrk-meta">{enabledCount + " on"}</span>
        </div>
        <p className="wrk-section-desc">
          The account, model and permission each one starts with. The agent
          cannot use anything else.
        </p>
        <ul className="wrk-agent-list">
          {form.agents.map((item) => {
            const option = options.find((entry) => entry.id === item.id);
            if (!option) {
              return null;
            }
            return (
              <li className="wrk-agent-item" key={item.id}>
                {phone ? (
                  <div className="wrk-agent-row is-phone">
                    <button
                      type="button"
                      className="wrk-agent-open"
                      aria-label={"Edit " + option.name}
                      disabled={saving}
                      onClick={() => setOpenAgentId(item.id)}
                    >
                      <ToolIcon id={item.id} />
                      <span className="wrk-agent-text">
                        <span className="wrk-agent-name">{option.name}</span>
                        <span className="wrk-agent-summary">
                          {agentSummary(item, option)}
                        </span>
                      </span>
                    </button>
                    <Toggle
                      className="wrk-toggle"
                      role="switch"
                      aria-label={"Allow " + option.name}
                      checked={item.allowed}
                      disabled={saving}
                      onChange={(checked) => toggleAgent(item.id, checked)}
                    />
                    <Ic
                      name="chevron-right"
                      size={18}
                      className="wrk-agent-chevron"
                    />
                  </div>
                ) : (
                  <>
                    <div className="wrk-agent-row">
                      <div className="wrk-agent-id">
                        <ToolIcon id={item.id} />
                        <span className="wrk-agent-text">
                          <span className="wrk-agent-name">{option.name}</span>
                          <span
                            className={
                              "wrk-agent-sub" +
                              (readyNeedsAttention(option) ? " is-warn" : "")
                            }
                          >
                            {readyLabel(option)}
                          </span>
                        </span>
                      </div>
                      <div className="wrk-agent-fields">
                        {controls(item, option)}
                      </div>
                      <Toggle
                        className="wrk-toggle"
                        role="switch"
                        aria-label={"Allow " + option.name}
                        checked={item.allowed}
                        disabled={saving}
                        onChange={(checked) => toggleAgent(item.id, checked)}
                      />
                    </div>
                    {limitsLine(option)}
                  </>
                )}
              </li>
            );
          })}
        </ul>
      </section>
    );

  return (
    <form
      className={"wrk-page" + (phone ? " is-phone" : "")}
      onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
      noValidate
    >
      {phone ? (
        <header className="wrk-phone-head">
          <a
            className="wrk-phone-back"
            href={"#/agents/" + encodeURIComponent(name)}
            aria-label="Back to agent settings"
          >
            <Ic name="chevron-left" size={18} />
          </a>
          <AgentAvatar name={name} color={agentColor} size="md" />
          <span className="wrk-phone-title">
            <span className="wrk-phone-name">{displayName}</span>
            <span className="wrk-phone-sub">Workbench</span>
          </span>
          <Button
            type="button"
            variant="primary"
            size="sm"
            loading={saving}
            disabled={!dirty || saving}
            onClick={() => void submit()}
          >
            Save
          </Button>
        </header>
      ) : null}

      {phone ? messages : null}

      <div className="wrk-body">
        <section className="wrk-run-card" aria-labelledby="wrk-run-title">
          <span className="wrk-run-icon" aria-hidden="true">
            <Ic name="square-terminal" size={18} />
          </span>
          <div className="wrk-run-body">
            <h2 id="wrk-run-title" className="wrk-run-title">
              Run coding agents
            </h2>
            <p className="wrk-run-desc">
              {phone
                ? "Start and steer them in the Workbench."
                : displayName +
                  " can start Claude Code, Codex and others in the Workbench, steer them and report in the chat. It never touches a terminal it did not start."}
            </p>
          </div>
          <Toggle
            className="wrk-toggle"
            role="switch"
            aria-label="Run coding agents"
            checked={form.enabled}
            disabled={saving}
            onChange={toggleEnabled}
          />
        </section>

        {!form.enabled ? (
          <p className="wrk-off-note">
            Off for every agent until you turn it on. An agent that is off does
            not get the tool.
          </p>
        ) : (
          <>
            {agentsSection}

            <section className="wrk-section" aria-labelledby="wrk-folders-title">
              <h2 id="wrk-folders-title" className="wrk-section-title">
                Folders
              </h2>
              <p className="wrk-section-desc">
                Each coding agent gets its own worktree, so two agents never edit
                the same files.
              </p>
              <div className="wrk-card">
                <ul className="wrk-folder-list">
                  {form.folders.map((folder) => {
                    const info = folderInfo[folder];
                    const shown = info && info.display ? info.display : folder;
                    const meta = info && info.branch ? "git · " + info.branch : "";
                    return (
                      <li className="wrk-folder-row" key={folder}>
                        <Ic
                          name="folder-git-2"
                          size={16}
                          className="wrk-folder-icon"
                        />
                        <span className="wrk-folder-path" data-tip={folder}>
                          {shown}
                        </span>
                        {meta ? (
                          <span className="wrk-folder-meta">{meta}</span>
                        ) : null}
                        <IconButton
                          icon="x"
                          size="sm"
                          label={"Remove folder " + folder}
                          disabled={saving}
                          onClick={() => removeFolder(folder)}
                        />
                      </li>
                    );
                  })}
                  <li className="wrk-folder-add-item">
                    {addingFolder ? (
                      <div className="wrk-folder-add-wrap">
                        <div className="wrk-folder-add-form">
                          <Ic name="folder" size={16} className="wrk-folder-icon" />
                          <Input
                            aria-label="New folder path"
                            placeholder="~/coding/project"
                            autoComplete="off"
                            spellCheck={false}
                            autoFocus
                            value={folderDraft}
                            disabled={saving}
                            invalid={Boolean(folderDraftError)}
                            onChange={(event) => {
                              setFolderDraft(event.target.value);
                              if (folderDraftError) {
                                setFolderDraftError("");
                              }
                            }}
                            onKeyDown={(event) => {
                              if (
                                event.key === "Enter" &&
                                !event.nativeEvent.isComposing
                              ) {
                                event.preventDefault();
                                addFolder();
                              }
                            }}
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="primary"
                            disabled={saving || !folderDraft.trim()}
                            onClick={addFolder}
                          >
                            Add
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={saving}
                            onClick={() => {
                              setAddingFolder(false);
                              setFolderDraft("");
                              setFolderDraftError("");
                            }}
                          >
                            Cancel
                          </Button>
                        </div>
                        {folderDraftError ? (
                          <p className="err wrk-folder-error" role="alert">
                            <Ic name="circle-alert" size={12} />
                            {folderDraftError}
                          </p>
                        ) : null}
                      </div>
                    ) : (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        icon="plus"
                        className="wrk-add-row"
                        disabled={saving}
                        onClick={() => {
                          setAddingFolder(true);
                          setFolderDraft("");
                          setFolderDraftError("");
                        }}
                      >
                        Add folder
                      </Button>
                    )}
                  </li>
                </ul>
              </div>
            </section>

            <section className="wrk-section" aria-label="Limits and answers">
              {phone ? null : (
                <h2 className="wrk-section-title">Limits and answers</h2>
              )}
              <div className="wrk-max-card">
                <div className="wrk-max-text">
                  <span className="wrk-max-title" id="wrk-max-label">
                    Most at once
                  </span>
                  {phone ? null : (
                    <span className="wrk-max-desc">
                      Working or waiting for an answer, in all chats of this
                      agent.
                    </span>
                  )}
                </div>
                <div
                  className="wrk-stepper"
                  role="group"
                  aria-labelledby="wrk-max-label"
                >
                  <IconButton
                    icon="minus"
                    size="sm"
                    className="wrk-step-btn"
                    label="Decrease most at once"
                    disabled={saving || form.max_agents <= MIN_MAX_AGENTS}
                    onClick={() => stepMax(-1)}
                  />
                  <span className="wrk-step-value" aria-live="polite">
                    {form.max_agents}
                  </span>
                  <IconButton
                    icon="plus"
                    size="sm"
                    className="wrk-step-btn"
                    label="Increase most at once"
                    disabled={saving || form.max_agents >= MAX_MAX_AGENTS}
                    onClick={() => stepMax(1)}
                  />
                </div>
              </div>

              <div className="wrk-answers">
                <h3 id="wrk-answers-title" className="wrk-subtitle">
                  {phone ? "Answers" : "When a coding agent asks something"}
                </h3>
                <div
                  className="wrk-answer-grid"
                  role="radiogroup"
                  aria-labelledby="wrk-answers-title"
                >
                  <label
                    className={
                      "wrk-answer" + (!fullAuto ? " is-selected" : "")
                    }
                  >
                    <Radio
                      name="wrk-answers"
                      value="light"
                      aria-label="Light requests only"
                      checked={!fullAuto}
                      disabled={saving}
                      onChange={() => pickAnswers("light")}
                    />
                    <span className="wrk-answer-text">
                      <span className="wrk-answer-title">
                        Light requests only
                      </span>
                      <span className="wrk-answer-desc">
                        {phone
                          ? "Heavy ones come to you as a card."
                          : "The agent answers light requests. Heavy ones come to you as a card. Say “full auto” in a chat to change it for that work."}
                      </span>
                    </span>
                  </label>
                  <label
                    className={
                      "wrk-answer" + (fullAuto ? " is-selected" : "")
                    }
                  >
                    <Radio
                      name="wrk-answers"
                      value="full_auto"
                      aria-label="Full auto"
                      checked={fullAuto}
                      disabled={saving}
                      onChange={() => pickAnswers("full_auto")}
                    />
                    <span className="wrk-answer-text">
                      <span className="wrk-answer-title">Full auto</span>
                      <span className="wrk-answer-desc">
                        {phone
                          ? "Answers everything inside the folders."
                          : "The agent answers everything inside the folders above. Only a request outside them still comes to you."}
                      </span>
                    </span>
                  </label>
                </div>
                {phone ? null : (
                  <div className="wrk-answer-guide">
                    <AnswerList />
                  </div>
                )}
              </div>
            </section>
          </>
        )}
      </div>

      {phone ? null : messages}

      {phone ? null : (
        <div className="wrk-save-bar">
          <div className="wrk-save-actions">
            <Button
              type="submit"
              variant="primary"
              loading={saving}
              disabled={!dirty || saving}
            >
              {saving ? "Saving…" : "Save changes"}
            </Button>
            <Button
              type="button"
              variant="secondary"
              disabled={!dirty || saving}
              onClick={discard}
            >
              Discard
            </Button>
          </div>
          <p className="wrk-save-note">
            Used by the next coding agent that starts.
          </p>
        </div>
      )}
    </form>
  );
}
