/* eslint-disable react-hooks/set-state-in-effect -- loads on mount like the other pages. */
import { useCallback, useEffect, useRef, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { errorMessage } from "../api/client";
import { listGoogleAccounts } from "../api/google";
import type { GoogleAccount } from "../api/google";
import { listMcpServers, saveMcpServer, testMcpServer } from "../api/mcp";
import type { McpServerRow } from "../api/mcp";
import { listSkills } from "../api/skills";
import type { SkillRow } from "../api/skills";
import { installPackage, listPackages } from "../api/toolbox";
import type { PackageView } from "../api/toolbox";
import { Button, Input, Menu, MenuItem, Modal, SearchInput, Skeleton, useToast } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { CATALOG } from "./connect-catalog";
import type { CatalogEntry } from "./connect-catalog";
import { GoogleAccounts } from "./connect-google";
import { ConnectLogo } from "./connect-logo";
import { AddServerDialog, effectiveStatus, serverHref, statusLabel, statusTone } from "./mcp";
import { Alert } from "./settings-pages";
import { scopeAgent, skillsHref } from "./skills";
import { AddToolModal, STATE_TONES, STATE_WORDS, isInstalled, useToolboxStream } from "./tools";
import "../styles/pages/connect.css";

const GOOGLE_HREF = "#/connect/app/google";
/* The rows a group shows before "Show all". */
const INSTALLED_LIMIT = 10;
const SKILLS_LIMIT = 6;

interface Row {
  key: string;
  logo: string;
  icon?: string;
  name: string;
  detail: string;
  href?: string;
  status?: { tone: BadgeTone; label: string };
  action?: { label: string; busy?: boolean; run: () => void };
}

function RowItem({ row }: { row: Row }) {
  return (
    <li className="connect-row">
      <span className="connect-logo">
        <ConnectLogo id={row.logo} {...(row.icon ? { icon: row.icon } : {})} />
      </span>
      <span className="connect-text">
        {/* The link or button covers the whole row (connect.css). */}
        {row.href ? (
          <a className="connect-name" href={row.href}>
            {row.name}
          </a>
        ) : (
          <button type="button" className="connect-name" onClick={row.action?.run}>
            {row.name}
          </button>
        )}
        <span className="connect-detail">{row.detail}</span>
      </span>
      {row.status ? <span className={"connect-status " + row.status.tone}>{row.status.label}</span> : null}
      {row.action ? (
        <Button
          size="sm"
          variant="secondary"
          loading={Boolean(row.action.busy)}
          aria-label={row.action.label + " " + row.name}
          onClick={row.action.run}
        >
          {row.action.label}
        </Button>
      ) : null}
    </li>
  );
}

function Group({ title, rows, limit, wide, noun, link }: {
  title: string;
  rows: Row[];
  limit?: number;
  wide?: boolean;
  noun?: string;
  link?: ReactNode;
}) {
  const [all, setAll] = useState(false);
  if (rows.length === 0) return null;
  const cut = limit && !all ? limit : rows.length;
  return (
    <section className="connect-section" aria-label={title}>
      <header>
        <h2>{title}</h2>
        {link}
      </header>
      <ul className={"connect-rows" + (wide ? " wide" : "")}>
        {rows.slice(0, cut).map((row) => (
          <RowItem key={row.key} row={row} />
        ))}
      </ul>
      {rows.length > cut ? (
        <button type="button" className="connect-more" onClick={() => setAll(true)}>
          Show all {rows.length} {noun}
        </button>
      ) : null}
    </section>
  );
}

function plural(count: number, noun: string): string {
  return count + " " + noun + (count === 1 ? "" : "s");
}

function googleRow(accounts: GoogleAccount[]): Row {
  const row = { key: "google", logo: "google", name: "Google", href: GOOGLE_HREF };
  const products = "Gmail, Drive, Docs, Sheets and Calendar";
  if (accounts.length === 0) {
    return {
      ...row,
      detail: products,
      action: { label: "Connect", run: () => (window.location.hash = GOOGLE_HREF) },
    };
  }
  return {
    ...row,
    detail: plural(accounts.length, "account") + " · " + products,
    status: accounts.some((a) => a.state === "needs_reauth")
      ? { tone: "red", label: "Sign in again" }
      : accounts.some((a) => a.state === "linked")
        ? { tone: "green", label: "Connected" }
        : { tone: "gray", label: "Not signed in" },
  };
}

function serverRow(server: McpServerRow): Row {
  const status = effectiveStatus(server);
  const agents = server.agents?.length || 0;
  const entry = CATALOG.find((item) => item.id === server.name);
  return {
    key: "server-" + server.name,
    logo: entry?.id || "",
    name: entry?.name || server.name,
    detail:
      "MCP server · " +
      (server.tools_count ? plural(server.tools_count, "tool") + " · " : "") +
      (agents ? "used by " + plural(agents, "agent") : "no agent uses it yet"),
    href: serverHref(server.name),
    status: { tone: statusTone(status), label: statusLabel(status) },
  };
}

function toolRow(pkg: PackageView, busy: boolean, install: (pkg: PackageView) => void): Row {
  const state = pkg.installing ? "installing" : pkg.status;
  const canInstall = (pkg.auto_method ?? 0) >= 0 && pkg.install.length > 0;
  return {
    key: "tool-" + pkg.id,
    logo: pkg.id,
    icon: pkg.icon || "package",
    name: pkg.name,
    detail: pkg.description,
    href: "#/tools/" + encodeURIComponent(pkg.id),
    ...(state === "missing"
      ? canInstall
        ? { action: { label: "Install", busy, run: () => install(pkg) } }
        : { status: { tone: "gray" as const, label: "Install it yourself" } }
      : { status: { tone: STATE_TONES[state] || "gray", label: STATE_WORDS[state] || state } }),
  };
}

function skillRow(skill: SkillRow): Row {
  const agent = scopeAgent(skill.scope);
  return {
    key: "skill-" + skill.scope + "/" + skill.name,
    logo: "",
    icon: "sparkles",
    name: skill.name,
    detail: (agent ? "Only " + agent : "All agents") + " · " + (skill.description || skill.error || "No description"),
    href: skillsHref(skill.scope, skill.name),
    ...(skill.valid ? {} : { status: { tone: "red" as const, label: "Needs a fix" } }),
  };
}

/* The Connect page: everything the agents can use, in one list. It replaces
   the MCP page and the Tools & plugins page. */
export function ConnectPage() {
  const toast = useToast();
  const [accounts, setAccounts] = useState<GoogleAccount[]>([]);
  const [servers, setServers] = useState<McpServerRow[]>([]);
  const [version, setVersion] = useState("");
  const [packages, setPackages] = useState<PackageView[]>([]);
  const [skills, setSkills] = useState<SkillRow[]>([]);
  const [ready, setReady] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [busy, setBusy] = useState("");
  const [menuOpen, setMenuOpen] = useState(false);
  const [adding, setAdding] = useState<"server" | "tool" | null>(null);
  const [entry, setEntry] = useState<CatalogEntry | null>(null);
  const addRef = useRef<HTMLSpanElement>(null);

  /* One failed part must not hide the others. */
  const load = useCallback(async () => {
    const [google, mcp, tools, skillList] = await Promise.allSettled([
      listGoogleAccounts(),
      listMcpServers(),
      listPackages(),
      listSkills(),
    ]);
    if (google.status === "fulfilled") setAccounts(google.value.accounts);
    if (mcp.status === "fulfilled") {
      setServers(mcp.value.servers || []);
      setVersion(mcp.value.version || "");
    }
    if (tools.status === "fulfilled") setPackages(tools.value.packages);
    if (skillList.status === "fulfilled") {
      setSkills([...(skillList.value.invalid || []), ...(skillList.value.skills || [])]);
    }
    const failed = [google, mcp, tools, skillList].find((r) => r.status === "rejected");
    setError(failed ? errorMessage((failed as PromiseRejectedResult).reason) : "");
    setReady(true);
  }, []);

  useEffect(() => {
    void load();
  }, [load]);
  const loadTools = useCallback(() => {
    listPackages()
      .then((response) => setPackages(response.packages))
      .catch(() => {});
  }, []);
  useToolboxStream(loadTools);

  async function install(pkg: PackageView) {
    setBusy(pkg.id);
    try {
      await installPackage(pkg.id);
      toast.show({ title: "Installing " + pkg.name, body: "You can keep working; the row updates when it is done.", tone: "info" });
      loadTools();
    } catch (failure) {
      toast.show({ title: "Could not install " + pkg.name, body: errorMessage(failure), tone: "error" });
    } finally {
      setBusy("");
    }
  }

  /* A new server has no agent yet, and its page is where the owner picks one. */
  const added = (name: string) => {
    window.location.hash = serverHref(name);
  };

  const search = query.trim().toLowerCase();
  const match = (row: Row) => (row.name + " " + row.detail).toLowerCase().includes(search);
  const google = googleRow(accounts);
  const tool = (pkg: PackageView) => toolRow(pkg, busy === pkg.id, (item) => void install(item));
  const here = (pkg: PackageView) => isInstalled(pkg) || pkg.status === "broken";
  const installed = [
    ...(accounts.length ? [google] : []),
    ...servers.map(serverRow),
    ...packages.filter(here).map(tool),
  ].filter(match);
  /* A problem must not hide behind "Show all". */
  installed.sort((a, b) => Number(b.status?.tone === "red") - Number(a.status?.tone === "red"));
  const available = [
    ...(accounts.length ? [] : [google]),
    ...CATALOG.filter((item) => !servers.some((s) => s.name === item.id)).map((item): Row => ({
      key: item.id,
      logo: item.id,
      name: item.name,
      detail: item.description,
      action: { label: "Connect", run: () => setEntry(item) },
    })),
    ...packages.filter((pkg) => !here(pkg)).map(tool),
  ].filter(match);
  const skillRows = skills.map(skillRow).filter(match);

  return (
    <main id="main" className="page connect-page">
      <header className="ph">
        <div>
          <h1>Connect</h1>
          <p>Apps, tools and skills your agents can use.</p>
        </div>
        <div className="acts">
          <SearchInput
            aria-label="Search connections"
            placeholder="Search"
            autoComplete="off"
            spellCheck={false}
            kbd={null}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
          <span ref={addRef}>
            <Button icon="plus" aria-haspopup="menu" aria-expanded={menuOpen} onClick={() => setMenuOpen((open) => !open)}>
              Add
            </Button>
          </span>
          <Menu anchorRef={addRef} open={menuOpen} onClose={() => setMenuOpen(false)} align="end" width={200}>
            <MenuItem
              icon="server"
              onClick={() => {
                setMenuOpen(false);
                setAdding("server");
              }}
            >
              MCP server
            </MenuItem>
            <MenuItem
              icon="package"
              onClick={() => {
                setMenuOpen(false);
                setAdding("tool");
              }}
            >
              Custom tool
            </MenuItem>
          </Menu>
        </div>
      </header>
      {error ? <Alert tone="danger" message={error} /> : null}
      {!ready ? (
        <div className="connect-rows" aria-busy="true">
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} height={56} />
          ))}
        </div>
      ) : (
        <>
          <Group title="Installed" rows={installed} limit={INSTALLED_LIMIT} noun="connections" />
          <Group title="Available" rows={available} />
          <Group
            title="Skills"
            rows={skillRows}
            limit={SKILLS_LIMIT}
            noun="skills"
            wide
            link={<a href="#/skills">Manage skills</a>}
          />
          {installed.length + available.length + skillRows.length === 0 ? (
            <p className="connect-none">Nothing matches the search. Use Add for an app or tool that is not in the list.</p>
          ) : null}
        </>
      )}
      {adding === "server" ? (
        <AddServerDialog version={version} onClose={() => setAdding(null)} onAdded={added} />
      ) : null}
      {adding === "tool" ? (
        <AddToolModal
          onClose={() => setAdding(null)}
          onAdded={(pkg) => {
            window.location.hash = "#/tools/" + encodeURIComponent(pkg.id);
          }}
        />
      ) : null}
      {entry ? (
        <ConnectDialog entry={entry} version={version} onClose={() => setEntry(null)} onAdded={added} />
      ) : null}
    </main>
  );
}

/* Connects one catalog entry: it tests the server first, so a wrong token
   never ends up in the config. */
function ConnectDialog({
  entry,
  version,
  onClose,
  onAdded,
}: {
  entry: CatalogEntry;
  version: string;
  onClose: () => void;
  onAdded: (name: string) => void;
}) {
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setError("");
    const definition = entry.token
      ? { ...entry.definition, headers: { [entry.token.header]: "Bearer " + token.trim() } }
      : entry.definition;
    try {
      const result = await testMcpServer(definition);
      if (!result.ok) {
        setError(result.message || "The server did not report tools.");
        setBusy(false);
        return;
      }
      await saveMcpServer(entry.id, definition, version);
      onAdded(entry.id);
    } catch (failure) {
      setError(errorMessage(failure));
      setBusy(false);
    }
  }

  const where: ReactNode =
    entry.definition.type === "command"
      ? "Runs on this laptop: " + [entry.definition.command, ...(entry.definition.args || [])].join(" ")
      : "Server: " + entry.definition.url;

  return (
    <Modal title={"Connect " + entry.name} size="sm" dismissible={!busy} onClose={onClose}>
      <form className="connect-form" onSubmit={submit}>
        <p>{entry.description}.</p>
        <p className="connect-where">{where}</p>
        {entry.token ? (
          <div className="connect-token">
            <label htmlFor="connect-token">{entry.token.label}</label>
            <Input
              id="connect-token"
              type="password"
              autoComplete="off"
              spellCheck={false}
              value={token}
              onChange={(event) => setToken(event.target.value)}
            />
            <p>{entry.token.hint} It is stored on this laptop.</p>
            <a className="btn btn-secondary btn-sm" href={entry.token.url} target="_blank" rel="noopener noreferrer">
              <Ic name="external-link" size={13} />
              Create a token
            </a>
          </div>
        ) : null}
        {error ? <Alert tone="danger" message={error} /> : null}
        <div className="gacc-actions">
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="submit"
            variant="primary"
            loading={busy}
            disabled={busy || !version || Boolean(entry.token && !token.trim())}
          >
            {busy ? "Connecting…" : "Connect"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/* Connect › Google: the accounts behind the Google card. */
export function ConnectGooglePage() {
  return (
    <main id="main" className="page connect-page">
      <a className="mcp-back" href="#/connect">
        <Ic name="arrow-left" size={14} />
        Connect
      </a>
      <GoogleAccounts />
    </main>
  );
}
