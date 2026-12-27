import { useState } from "react";
import type { Task, TaskAction } from "../api/orchestration";
import { openDesktopFile } from "../api/workbench";
import { Button, cn } from "../ui/gr8r";
import { FileIcon } from "../ui/file-icon";
import { Ic } from "../ui/icons";
import { DesktopOpenButtons } from "./file-preview-body";
import { isMarkdownPath, PanelFileBody, PanelMarkdownPreview } from "./panel-file";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { InlineError } from "./task-parts";

/* Spec 99 REQ-OR-45: the result of a finished task. It says where the files
   are, opens the main one, and puts them in or out of the project folder. */

/* The folder that holds the files now. */
export function resultFolder(task: Task): string {
  return task.result_place === "project" || !task.candidate_worktree ? task.workspace : task.candidate_worktree;
}

const depth = (path: string) => path.split("/").length;
const OPENS = [/(^|\/)index\.html?$/i, /\.html?$/i, /\.(pdf|docx|pptx|xlsx)$/i, /\.(png|jpe?g|gif|webp|svg|mp4|mov)$/i, /\.(md|txt|csv)$/i];

/* The file a person wants to look at: a page first, then a document, then a
   picture. "" when the result is only code. */
export function mainFile(files: string[]): string {
  const code = files.some((f) => /\.(go|py|rs|java|kt|swift|rb|php|cs|tsx?|jsx?|vue|css)$/i.test(f));
  for (const [i, rule] of OPENS.entries()) {
    /* Beside code, pictures and notes only belong to it. */
    if (code && i > 1) return "";
    const found = files.filter((f) => rule.test(f)).sort((a, b) => depth(a) - depth(b) || a.localeCompare(b))[0];
    if (found) return found;
  }
  return "";
}

export function OpenResult({ feed, task, onFiles, primary }: { feed: TaskFeed; task: Task; onFiles?: () => void; primary?: boolean }) {
  const [error, setError] = useState("");
  const folder = resultFolder(task);
  if (!folder || !task.changed_files.length) return null;
  const file = mainFile(task.changed_files);
  const open = () => {
    /* A phone or a linked laptop cannot open it, so the panel shows it. */
    if (!file || feed.scope?.device) return onFiles?.();
    setError("");
    openDesktopFile(folder + "/" + file, "open").catch((err) => (onFiles ? onFiles() : setError(taskErrorText(err))));
  };
  if ((!file || feed.scope?.device) && !onFiles) return null;
  return (
    <>
      <Button size="sm" variant={primary ? "primary" : "secondary"} icon={file ? "external-link" : "folder-open"} onClick={open}>
        {file ? "Open" : "View files"}
      </Button>
      {error ? <InlineError>{error}</InlineError> : null}
    </>
  );
}

export function TaskResult({ feed, task, onFiles, compact }: { feed: TaskFeed; task: Task; onFiles?: () => void; compact?: boolean }) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  if (task.state !== "done" || !task.changed_files.length) return null;
  /* The Workbench knows folders, not projects. */
  const place = feed.scope?.kind === "workbench" ? "folder" : "project";
  const inProject = task.result_place === "project";
  const canPush = task.allowed_actions.includes("push_result");
  const canUse = task.allowed_actions.includes("use_result");
  /* On the remote it has reached its place, so the folder is only an offer. */
  const out = !inProject && task.pushed.some((p) => p.current);
  if (!inProject && !canUse) return null;
  const act = async (action: TaskAction) => {
    setBusy(action);
    setError("");
    try {
      await feed.act(task, { action });
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setBusy("");
    }
  };
  const count = task.changed_files.length === 1 ? "1 file" : task.changed_files.length + " files";
  const repos = task.result_repos.filter((r) => r.repo).map((r) => (r.branch ? r.repo + " (" + r.branch + ")" : r.repo));
  return (
    <section className={cn("tk-result", compact && "is-compact")} aria-label="Result">
      <div className="tk-result-text">
        <b>{inProject ? "Added to your " + place : out ? "Result is pushed" : "Result is ready"}</b>
        <span>
          {count + (repos.length ? " in " + repos.join(", ") : "") + (inProject ? "" : " · not in your " + place + (out ? "" : " yet"))}
        </span>
        {task.pushed.map((p) => (
          <span key={p.repo}>
            {(p.current ? "Pushed" : "An earlier result is pushed") + (p.repo ? " " + p.repo : "") + " to " + p.remote + "/" + p.branch}
            {p.url ? (
              <>
                {" · "}
                <a href={p.url} target="_blank" rel="noreferrer">
                  {p.pull_request ? "Pull request" : "Open on the web"}
                </a>
              </>
            ) : null}
          </span>
        ))}
      </div>
      <div className="tk-result-acts">
        {canUse ? (
          <Button size="sm" variant={out ? "secondary" : "primary"} icon="check" loading={busy === "use_result"} disabled={Boolean(busy)} onClick={() => void act("use_result")}>
            Use this result
          </Button>
        ) : null}
        <OpenResult feed={feed} task={task} onFiles={onFiles} primary={!canUse || out} />
        {onFiles && mainFile(task.changed_files) ? (
          <Button size="sm" icon="files" onClick={onFiles}>
            Files
          </Button>
        ) : null}
        {canPush ? (
          <Button
            size="sm"
            icon="upload"
            data-tip="Push it to the remote as a new branch"
            loading={busy === "push_result"}
            disabled={Boolean(busy)}
            onClick={() => void act("push_result")}
          >
            Push
          </Button>
        ) : null}
        {task.allowed_actions.includes("undo_result") ? (
          <Button
            size="sm"
            variant="ghost"
            icon="undo-2"
            data-tip={"Take these files out of your " + place + " again"}
            loading={busy === "undo_result"}
            disabled={Boolean(busy)}
            onClick={() => void act("undo_result")}
          >
            Undo
          </Button>
        ) : null}
      </div>
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}

const noMeta = () => {};

/* The files of the result, inside the task. */
export function TaskFiles({ feed, task }: { feed: TaskFeed; task: Task }) {
  const [selected, setSelected] = useState("");
  const [source, setSource] = useState(false);
  const folder = resultFolder(task);
  const device = feed.scope?.device;
  const file = task.changed_files.includes(selected) ? selected : "";
  if (file) {
    const path = folder + "/" + file;
    const markdown = isMarkdownPath(file);
    const Body = markdown && !source ? PanelMarkdownPreview : PanelFileBody;
    return (
      <div className="pj-preview tk-file">
        <header className="pj-preview-head">
          <button type="button" className="pj-preview-back" aria-label="All files" onClick={() => setSelected("")}>
            <Ic name="chevron-left" size={16} />
          </button>
          <FileIcon name={file} size={15} className="pj-preview-fileicon" />
          <span className="pj-preview-name" data-tip-compact={file}>{file}</span>
          <span className="tk-spacer" />
          {markdown ? (
            <Button size="sm" variant="ghost" onClick={() => setSource(!source)}>
              {source ? "Preview" : "Source"}
            </Button>
          ) : null}
          {device ? null : <DesktopOpenButtons path={path} compact />}
        </header>
        <div className="pj-preview-body">
          <Body key={path} absPath={path} worktree={folder} path={path} plain device={device} onMeta={noMeta} />
        </div>
      </div>
    );
  }
  /* A folder of many repositories lists the files of each one. */
  const parts = task.result_repos.filter((r) => r.repo);
  const groups = parts.length
    ? [
        ...parts.map((p) => ({ name: p.repo, branch: p.branch, files: task.changed_files.filter((f) => f.startsWith(p.repo + "/")) })),
        { name: "", branch: "", files: task.changed_files.filter((f) => !parts.some((p) => f.startsWith(p.repo + "/"))) },
      ].filter((g) => g.files.length)
    : [{ name: "", branch: "", files: task.changed_files }];
  return (
    <div className="tk-scroll">
      {groups.map((group) => (
        <section key={group.name} className="tk-section" aria-label={group.name || "Files"}>
          <div className="tk-sec-head">
            <h3>{group.name || (parts.length ? "Project folder" : "Files of this task")}</h3>
            <span className="tk-muted tk-sec-right">{[group.branch, String(group.files.length)].filter(Boolean).join(" · ")}</span>
          </div>
          <ul className="tk-files">
            {group.files.map((path) => {
              const shown = group.name ? path.slice(group.name.length + 1) : path;
              const cut = shown.lastIndexOf("/") + 1;
              return (
                <li key={path}>
                  <button type="button" onClick={() => setSelected(path)}>
                    <FileIcon name={shown} size={15} />
                    <span className="tk-files-name" data-tip-compact={shown}>
                      {shown.slice(cut)}
                      {cut ? <small>{shown.slice(0, cut - 1)}</small> : null}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </div>
  );
}
