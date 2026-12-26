import { useMemo, useState } from "react";
import type { GitDiff, GitDiffLine, GitFileChange, GitHunk } from "../api/workbench-git";
import { FileIcon } from "../ui/file-icon";
import { Counts, DiffView, StatusLetter } from "./workbench-changes";
import { baseName, dirName } from "./workbench-git-model";

export interface PatchFile {
  change: GitFileChange;
  diff: GitDiff;
}

const CUT = "... (diff truncated)";

/* Git quotes a path that holds special characters: "b/caf\303\251.txt". */
function pathOf(raw: string): string {
  let path = raw.replace(/\t.*$/, "");
  if (path.startsWith('"') && path.endsWith('"')) {
    const bytes: number[] = [];
    const inner = path.slice(1, -1);
    const plain: Record<string, string> = { n: "\n", t: "\t", r: "\r" };
    for (let i = 0; i < inner.length; i++) {
      if (inner[i] !== "\\") {
        bytes.push(...new TextEncoder().encode(inner[i]));
        continue;
      }
      const octal = /^[0-7]{3}/.exec(inner.slice(i + 1));
      if (octal) {
        bytes.push(parseInt(octal[0], 8));
        i += 3;
      } else {
        i += 1;
        const char = inner[i] ?? "";
        bytes.push(...new TextEncoder().encode(plain[char] ?? char));
      }
    }
    path = new TextDecoder().decode(new Uint8Array(bytes));
  }
  return path === "/dev/null" ? "" : path.replace(/^[ab]\//, "");
}

/* The files of a recorded `git diff --stat --patch`. The stat part before the
   first file is skipped: the list shows the same numbers. */
export function parsePatch(text: string): PatchFile[] {
  const files: PatchFile[] = [];
  let file: PatchFile | null = null;
  let hunk: GitHunk | null = null;
  let left = 0;
  let right = 0;
  let oldLeft = 0;
  let newLeft = 0;
  for (const line of text.split("\n")) {
    if (hunk && (oldLeft > 0 || newLeft > 0) && line !== CUT) {
      const kind = line[0] === "+" ? "add" : line[0] === "-" ? "del" : line[0] === "\\" ? "" : "ctx";
      if (!kind) continue;
      const row: GitDiffLine = { kind, text: line.slice(1) };
      if (kind !== "add") {
        row.old = left++;
        oldLeft--;
      }
      if (kind !== "del") {
        row.new = right++;
        newLeft--;
      }
      if (kind === "add") file!.change.add++;
      if (kind === "del") file!.change.del++;
      hunk.lines.push(row);
      continue;
    }
    if (line.startsWith("diff --git ")) {
      /* Without a rename both names are equal, so the second half is the path;
         the lines below correct it. */
      const names = line.slice(11);
      const path = pathOf(names.slice((names.length + 1) / 2));
      hunk = null;
      file = {
        change: { path, status: "M", add: 0, del: 0 } as GitFileChange,
        diff: { path, status: "M", binary: false, truncated: false, hunks: [] },
      };
      files.push(file);
      continue;
    }
    if (!file) continue;
    const setPath = (path: string) => {
      if (path) file!.change.path = file!.diff.path = path;
    };
    const setStatus = (status: GitDiff["status"]) => {
      file!.change.status = file!.diff.status = status;
    };
    const at = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (at) {
      left = Number(at[1]);
      right = Number(at[3]);
      oldLeft = Number(at[2] ?? 1);
      newLeft = Number(at[4] ?? 1);
      hunk = { header: line, old_start: left, new_start: right, lines: [] };
      file.diff.hunks.push(hunk);
    } else if (line === CUT) file.diff.truncated = true;
    else if (hunk) continue;
    else if (line.startsWith("new file")) setStatus("A");
    else if (line.startsWith("deleted file")) setStatus("D");
    else if (line.startsWith("rename from ")) {
      setStatus("R");
      file.change.old_path = pathOf(line.slice(12));
    } else if (line.startsWith("rename to ")) setPath(pathOf(line.slice(10)));
    else if (line.startsWith("--- ") || line.startsWith("+++ ")) setPath(pathOf(line.slice(4)));
    else if (line.startsWith("Binary files ")) file.change.binary = file.diff.binary = true;
  }
  return files;
}

/* The recorded changes of a step, read like the Workbench Changes tab. */
export function ProofChanges({ text }: { text: string }) {
  const files = useMemo(() => parsePatch(text), [text]);
  const [index, setIndex] = useState(0);
  const file = files[index];
  if (!file) return <pre className="proof-full" tabIndex={0}>{text}</pre>;
  const step = (by: number) => setIndex((i) => Math.max(0, Math.min(files.length - 1, i + by)));
  return (
    <div
      className={"proof-changes" + (files.length === 1 ? " is-single" : "")}
      onKeyDown={(e) => {
        if (e.key === "]") step(1);
        else if (e.key === "[") step(-1);
      }}
    >
      {files.length > 1 ? (
        <div className="proof-files wbg-changes-list" role="group" aria-label="Changed files">
          {files.map(({ change }, i) => {
            const dir = dirName(change.path);
            return (
              <button
                key={change.path}
                type="button"
                className={"wbg-change" + (i === index ? " is-on" : "")}
                aria-current={i === index ? "true" : undefined}
                title={change.old_path ? change.old_path + " → " + change.path : change.path}
                onClick={() => setIndex(i)}
              >
                <StatusLetter status={change.status} />
                <FileIcon name={change.path} size={14} />
                <span className="wbg-change-text">
                  {dir ? <small className="wbg-change-dir">{dir.replace(/\/?$/, "/")}</small> : null}
                  <span className={"wbg-change-name" + (change.status === "D" ? " is-deleted" : "")}>{baseName(change.path)}</span>
                </span>
                {change.binary ? <span className="wbg-bin">bin</span> : <Counts add={change.add} del={change.del} />}
              </button>
            );
          })}
        </div>
      ) : null}
      <DiffView key={file.change.path} data={file.diff} path={file.change.path} change={file.change} fileNav={{ index, total: files.length }} />
    </div>
  );
}
