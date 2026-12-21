import { useEffect, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import { devicePath } from "../api/devices";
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
import { Ic } from "../ui/icons";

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
}: {
  deviceId: string;
  deviceName: string;
  dir: string;
  onClose: () => void;
  fullWidth?: boolean;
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
      const proxiedRaw = prev.raw_url ? devicePath(deviceId, prev.raw_url) : "";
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
    <aside
      data-testid="remote-wb-files"
      style={
        fullWidth
          ? {
              flex: 1,
              width: "100%",
              background: "var(--surface)",
              display: "flex",
              flexDirection: "column",
              minHeight: 0,
            }
          : {
              width: 340,
              maxWidth: "45%",
              borderLeft: "1px solid var(--border)",
              background: "var(--surface)",
              display: "flex",
              flexDirection: "column",
              minHeight: 0,
            }
      }
    >
      <div
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 8,
          padding: "8px 10px",
          borderBottom: "1px solid var(--border)",
        }}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6, fontSize: 12.5, fontWeight: 600 }}>
          <LaptopChip name={deviceName} />
          <span>{tab === "files" ? "Files" : "Changes"}</span>
        </span>
        <div style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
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
          <Button size="sm" variant="ghost" aria-label="Close files" onClick={onClose}>
            <Ic name="x" size={14} />
          </Button>
        </div>
      </div>

      {error ? (
        <p style={{ margin: 10, fontSize: 12, color: "var(--danger, #c43)" }}>{error}</p>
      ) : null}

      {viewer ? (
        <div style={{ display: "flex", flexDirection: "column", flex: 1, minHeight: 0 }}>
          <div
            style={{
              display: "flex",
              alignItems: "center",
              justifyContent: "space-between",
              padding: "6px 10px",
              borderBottom: "1px solid var(--border)",
              fontSize: 12,
            }}
          >
            <strong className="trunc">{viewer.title}</strong>
            <Button size="sm" variant="ghost" onClick={() => setViewer(null)}>
              Back
            </Button>
          </div>
          {viewer.kind === "image" ? (
            <div style={{ flex: 1, overflow: "auto", padding: 10, textAlign: "center" }}>
              <img src={viewer.url} alt={viewer.title} style={{ maxWidth: "100%", height: "auto" }} />
            </div>
          ) : viewer.kind === "iframe" ? (
            <iframe
              src={viewer.url}
              title={viewer.title}
              sandbox=""
              style={{ flex: 1, width: "100%", border: 0, background: "#fff" }}
            />
          ) : viewer.kind === "markdown" ? (
            <div style={{ flex: 1, overflow: "auto", padding: 12, fontSize: 13 }}>
              <Markdown text={viewer.text} />
            </div>
          ) : (
            <pre
              style={{
                margin: 0,
                padding: 10,
                flex: 1,
                overflow: "auto",
                fontSize: 11.5,
                lineHeight: 1.45,
                fontFamily: "var(--font-mono, monospace)",
                whiteSpace: "pre",
              }}
            >
              {viewer.text}
            </pre>
          )}
        </div>
      ) : loading ? (
        <div style={{ padding: 12 }}>
          <Skeleton height={80} />
        </div>
      ) : tab === "files" ? (
        <div style={{ flex: 1, overflow: "auto", padding: 6 }}>
          <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "4px 6px", fontSize: 11.5, color: "var(--text-muted)" }}>
            <Button size="sm" variant="ghost" onClick={goUp} aria-label="Parent folder">
              <Ic name="arrow-up" size={12} />
            </Button>
            <code className="trunc">{cwd}</code>
          </div>
          {entries.map((entry) => (
            <button
              key={entry.name}
              type="button"
              className="btn btn-ghost"
              style={{ width: "100%", justifyContent: "flex-start", gap: 6, padding: "5px 8px", fontSize: 12.5 }}
              onClick={() => {
                if (entry.kind === "dir") {
                  setCwd(cwd.endsWith("/") ? cwd + entry.name : cwd + "/" + entry.name);
                } else {
                  void openFile(entry.name);
                }
              }}
            >
              <Ic name={entry.kind === "dir" ? "folder" : "file-text"} size={13} />
              <span className="trunc">{entry.name}</span>
            </button>
          ))}
        </div>
      ) : (
        <div style={{ flex: 1, overflow: "auto", padding: 6 }}>
          {changes.length === 0 ? (
            <p style={{ padding: 10, fontSize: 12.5, color: "var(--text-muted)" }}>
              No uncommitted changes.
            </p>
          ) : (
            changes.map((ch) => (
              <button
                key={ch.path}
                type="button"
                className="btn btn-ghost"
                style={{ width: "100%", justifyContent: "space-between", gap: 8, padding: "5px 8px", fontSize: 12 }}
                onClick={() => openDiff(ch)}
              >
                <span className="trunc">{ch.path}</span>
                <span style={{ color: "var(--text-muted)", fontSize: 11 }}>{ch.status}</span>
              </button>
            ))
          )}
        </div>
      )}
    </aside>
  );
}
