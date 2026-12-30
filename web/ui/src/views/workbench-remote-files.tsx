import { useEffect, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import {
  getGitDiff,
  getGitStatus,
  isTextFile,
  listFolder,
  readPlainFile,
} from "../api/workbench-git";
import type { FolderEntry, GitFileChange } from "../api/workbench-git";
import { getFigInfo } from "../api/workbench-figcraft";
import type { WorkbenchPreview } from "../api/workbench";
import { LaptopChip } from "../components/laptop-chip";
import { Markdown } from "../lib/markdown";
import { Button, Seg, Skeleton } from "../ui/gr8r";
import { FileIcon, FolderIcon } from "../ui/file-icon";
import { Ic } from "../ui/icons";
import { Counts, StatusLetter } from "./workbench-changes";
import { baseName, dirName } from "./workbench-git-model";

type ViewerState =
  | { kind: "text"; title: string; text: string }
  | { kind: "markdown"; title: string; text: string }
  | { kind: "image"; title: string; url: string }
  | { kind: "iframe"; title: string; url: string }
  | { kind: "message"; title: string; text: string };

/* Remote Files & Changes drawer for an open remote Workbench terminal
   (spec 95 REQ-MDV-031). Every request carries deviceId explicitly so background
   local Git requests can never leak to a remote laptop, and switching between
   laptops immediately resets stale state and discards in-flight responses. */
export function RemoteWorkbenchFiles({
  deviceId,
  deviceName,
  dir,
  onClose,
  fullWidth = false,
  hideDeviceChip = false,
}: {
  deviceId: string;
  deviceName: string;
  dir: string;
  onClose: () => void;
  fullWidth?: boolean;
  hideDeviceChip?: boolean;
}) {
  const [tab, setTab] = useState<"files" | "changes">("files");
  const [cwd, setCwd] = useState(dir);
  const [entries, setEntries] = useState<FolderEntry[]>([]);
  const [changes, setChanges] = useState<GitFileChange[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [viewer, setViewer] = useState<ViewerState | null>(null);
  const reqGenRef = useRef(0);
  const viewerGenRef = useRef(0);
  const lastTargetRef = useRef(`${deviceId}\0${dir}`);

  // Immediately clear stale state when switching laptop A -> B (even with the
  // exact same folder path) or changing root directory.
  useEffect(() => {
    const targetKey = `${deviceId}\0${dir}`;
    if (lastTargetRef.current !== targetKey) {
      lastTargetRef.current = targetKey;
      viewerGenRef.current += 1;
    }
    viewerGenRef.current += 1;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new target starts at its root folder
    setCwd(dir);
    setEntries([]);
    setChanges([]);
    setViewer(null);
    setError("");
    setLoading(true);
  }, [deviceId, dir]);

  useEffect(() => {
    const gen = ++reqGenRef.current;
    let alive = true;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new target or tab starts loading
    setLoading(true);
    setError("");
    const activeCwd = lastTargetRef.current === `${deviceId}\0${dir}` ? cwd : dir;
    if (tab === "files") {
      listFolder(activeCwd, deviceId)
        .then((res) => {
          if (!alive || reqGenRef.current !== gen) return;
          setEntries(Array.isArray(res.entries) ? res.entries : []);
        })
        .catch((err) => {
          if (!alive || reqGenRef.current !== gen) return;
          setEntries([]);
          setError(errorMessage(err));
        })
        .finally(() => {
          if (alive && reqGenRef.current === gen) setLoading(false);
        });
    } else {
      getGitStatus(dir, "uncommitted", deviceId)
        .then((res) => {
          if (!alive || reqGenRef.current !== gen) return;
          setChanges(Array.isArray(res.files) ? res.files : []);
        })
        .catch((err) => {
          if (!alive || reqGenRef.current !== gen) return;
          setChanges([]);
          setError(errorMessage(err));
        })
        .finally(() => {
          if (alive && reqGenRef.current === gen) setLoading(false);
        });
    }
    return () => {
      alive = false;
    };
  }, [deviceId, tab, cwd, dir]);

  const openFile = async (name: string) => {
    const gen = ++viewerGenRef.current;
    const full = cwd.endsWith("/") ? cwd + name : cwd + "/" + name;
    setError("");

    if (name.toLowerCase().endsWith(".figcraft")) {
      try {
        const cleanDir = dir.replace(/\/+$/, "");
        const rel = full.startsWith(cleanDir + "/") ? full.slice(cleanDir.length + 1) : name;
        const info = await getFigInfo(dir, rel, false, deviceId);
        if (viewerGenRef.current !== gen) return;
        setViewer({
          kind: "message",
          title: name,
          text: `FigCraft file · ${info.pages?.length ?? 0} page(s)`,
        });
      } catch (err) {
        if (viewerGenRef.current !== gen) return;
        setError(errorMessage(err));
      }
      return;
    }

    try {
      const res = await readPlainFile(full, deviceId);
      if (viewerGenRef.current !== gen) return;
      if (isTextFile(res)) {
        if (name.toLowerCase().endsWith(".md")) {
          setViewer({ kind: "markdown", title: name, text: res.text });
        } else {
          setViewer({ kind: "text", title: name, text: res.text });
        }
        return;
      }
      const prev = res as WorkbenchPreview;
      const proxiedRaw = prev.raw_url || "";
      if (prev.kind === "image" && proxiedRaw) {
        setViewer({ kind: "image", title: name, url: proxiedRaw });
        return;
      }
      if ((prev.kind === "pdf" || prev.kind === "html") && proxiedRaw) {
        setViewer({ kind: "iframe", title: name, url: proxiedRaw });
        return;
      }
      if (prev.kind === "markdown" && proxiedRaw) {
        const resp = await fetch(proxiedRaw, { credentials: "same-origin" });
        const md = resp.ok ? await resp.text() : "";
        if (viewerGenRef.current !== gen) return;
        setViewer({ kind: "markdown", title: name, text: md });
        return;
      }
      setViewer({
        kind: "message",
        title: name,
        text: `Preview unavailable for ${prev.kind || "binary"} file.`,
      });
    } catch (err) {
      if (viewerGenRef.current !== gen) return;
      setError(errorMessage(err));
    }
  };

  const openDiff = (file: GitFileChange) => {
    const gen = ++viewerGenRef.current;
    setError("");
    getGitDiff(dir, file.path, "uncommitted", deviceId)
      .then((diff) => {
        if (viewerGenRef.current !== gen) return;
        if (diff.binary) {
          setViewer({ kind: "message", title: file.path, text: "(Binary file changed)" });
          return;
        }
        const lines: string[] = [];
        for (const h of diff.hunks || []) {
          lines.push(h.header);
          for (const l of h.lines || []) {
            const p = l.kind === "add" ? "+" : l.kind === "del" ? "-" : " ";
            lines.push(p + l.text);
          }
        }
        setViewer({
          kind: "text",
          title: file.path,
          text: lines.join("\n") || "(No diff lines)",
        });
      })
      .catch((err) => {
        if (viewerGenRef.current !== gen) return;
        setError(errorMessage(err));
      });
  };

  const goUp = () => {
    const clean = cwd.replace(/\/+$/, "");
    const idx = clean.lastIndexOf("/");
    if (idx > 0) setCwd(clean.slice(0, idx));
    else if (idx === 0) setCwd("/");
  };

  return (
    <aside data-testid="remote-wb-files" className={"wbg-remote" + (fullWidth ? " is-full" : "")}>
      <div className="wbg-head">
        <span className="wbg-remote-title">
          {!hideDeviceChip ? <LaptopChip name={deviceName} /> : null}
          <span>{tab === "files" ? "Files" : "Changes"}</span>
        </span>
        <span className="wb-spacer" />
        <Seg
          value={tab}
          onChange={(v) => {
            setTab(v as "files" | "changes");
            setViewer(null);
          }}
          options={[
            { value: "files", label: "Files" },
            { value: "changes", label: "Changes" },
          ]}
        />
        <button type="button" className="wbg-icon-btn" aria-label="Close files" data-tip="Close files" onClick={onClose}>
          <Ic name="x" size={16} />
        </button>
      </div>

      {error ? <p className="wbg-error">{error}</p> : null}

      {viewer ? (
        <div className="wbg-viewer">
          <div className="wbg-viewer-head">
            <Button size="sm" variant="ghost" icon="arrow-left" onClick={() => setViewer(null)}>
              Back
            </Button>
            <strong className="wbg-viewer-name">{viewer.title}</strong>
          </div>
          {viewer.kind === "image" ? (
            <div className="wbg-viewer-body wbg-remote-doc is-image">
              <img src={viewer.url} alt={viewer.title} />
            </div>
          ) : viewer.kind === "iframe" ? (
            <iframe src={viewer.url} title={viewer.title} sandbox="" className="wbg-frame is-paper" />
          ) : viewer.kind === "markdown" ? (
            <div className="wbg-viewer-body wbg-remote-doc">
              <Markdown text={viewer.text} />
            </div>
          ) : (
            <pre className="wbg-viewer-body wbg-remote-doc is-code">{viewer.text}</pre>
          )}
        </div>
      ) : loading ? (
        <div className="wbg-remote-doc">
          <Skeleton height={80} />
        </div>
      ) : tab === "files" ? (
        <div className="wbg-remote-list">
          <div className="wbg-remote-path">
            <button type="button" className="wbg-icon-btn" aria-label="Parent folder" data-tip="Parent folder" onClick={goUp}>
              <Ic name="arrow-up" size={14} />
            </button>
            <code className="trunc">{cwd}</code>
          </div>
          {entries.map((entry) => (
            <button
              key={entry.name}
              type="button"
              className="wbg-tree-row"
              onClick={() => {
                if (entry.kind === "dir") {
                  setCwd(cwd.endsWith("/") ? cwd + entry.name : cwd + "/" + entry.name);
                } else {
                  void openFile(entry.name);
                }
              }}
            >
              {entry.kind === "dir" ? <FolderIcon name={entry.name} size={14} /> : <FileIcon name={entry.name} size={14} />}
              <span className="wbg-tree-name">{entry.name}</span>
            </button>
          ))}
        </div>
      ) : changes.length === 0 ? (
        <p className="wbg-note">No uncommitted changes.</p>
      ) : (
        <div className="wbg-changes-list wbg-remote-list">
          {changes.map((ch) => {
            const folder = dirName(ch.path);
            return (
              <button key={ch.path} type="button" className="wbg-change" title={ch.path} onClick={() => openDiff(ch)}>
                <StatusLetter status={ch.status} />
                <FileIcon name={ch.path} size={14} />
                <span className="wbg-change-text">
                  {folder ? <small className="wbg-change-dir">{folder.replace(/\/?$/, "/")}</small> : null}
                  <span className={"wbg-change-name" + (ch.status === "D" ? " is-deleted" : "")}>{baseName(ch.path)}</span>
                </span>
                {ch.binary ? <span className="wbg-bin">bin</span> : <Counts add={ch.add} del={ch.del} />}
              </button>
            );
          })}
        </div>
      )}
    </aside>
  );
}
