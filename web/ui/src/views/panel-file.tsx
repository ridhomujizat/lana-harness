import { useEffect, useMemo, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import type { WorkbenchPreview } from "../api/workbench";
import { getGitFile, isTextFile, readPlainFile, readTextFile } from "../api/workbench-git";
import type { GitFileContent, GitTextFile } from "../api/workbench-git";
import { FilePreviewBody } from "./file-preview-body";
import { CHAR_W, Code, LINE_H } from "./workbench-changes";
import { blockCommentStates } from "./workbench-git-model";
import { useVirtualRows } from "./workbench-virtual";
import "../styles/pages/project-panel.css";

/* One file, read-only, in the Project panel and in a task. */

export interface PreviewMeta {
  language: string;
  lines: number;
  size: number;
}

/* Files the panel opens in the rendered Markdown view by default. */
export function isMarkdownPath(path: string): boolean {
  return /\.(md|markdown)$/i.test(path);
}

function isMarkdownDescriptor(content: GitFileContent): content is WorkbenchPreview {
  return !isTextFile(content) && content.kind === "markdown";
}

/* The plain endpoint answers markdown and text files with a preview descriptor
   instead of their text; follow its raw_url so the preview shows the file. */
async function readPlainPreview(path: string, device?: string): Promise<GitFileContent> {
  const content = await readPlainFile(path, device);
  if (
    !isTextFile(content) &&
    (content.kind === "markdown" || content.kind === "text") &&
    content.raw_url
  ) {
    try {
      const text = await readTextFile(path, device);
      const lines = text.split("\n");
      if (lines.length > 0 && lines[lines.length - 1] === "") {
        lines.pop();
      }
      const file: GitTextFile = {
        path: content.path || path,
        kind: "text",
        size: content.size || text.length,
        lines: lines.length,
        language: content.kind,
        text,
      };
      return file;
    } catch {
      return content;
    }
  }
  return content;
}

/* The code preview of one file, read-only, with the same line table as the
   Workbench viewer and only the rows on screen rendered. */
export function PanelFileBody({
  worktree,
  path,
  plain,
  device,
  onMeta,
}: {
  worktree: string;
  path: string;
  plain: boolean;
  device?: string;
  onMeta: (meta: PreviewMeta | null) => void;
}) {
  const [file, setFile] = useState<GitFileContent | null>(null);
  const [error, setError] = useState("");
  const bodyRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let cancelled = false;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new file starts from an empty viewer
    setFile(null);
    setError("");
    (plain
      ? readPlainPreview(path, device)
      : device
        ? getGitFile(worktree, path, device)
        : getGitFile(worktree, path))
      .then((next) => !cancelled && setFile(next))
      .catch((err) => !cancelled && setError(errorMessage(err)));
    return () => {
      cancelled = true;
    };
  }, [worktree, path, plain, device]);

  const text = file && isTextFile(file) ? file : null;
  const lines = useMemo(() => {
    const all = text ? text.text.split("\n") : [];
    if (all.length && all[all.length - 1] === "") all.pop();
    return all;
  }, [text]);
  const heights = useMemo(() => lines.map(() => LINE_H), [lines]);
  const blocks = useMemo(() => blockCommentStates(lines, text?.language ?? ""), [lines, text?.language]);
  const longest = useMemo(() => lines.reduce((m, line) => Math.max(m, line.length), 0), [lines]);
  const win = useVirtualRows(bodyRef, heights);

  useEffect(() => {
    if (text) {
      onMeta({ language: text.language, lines: text.lines, size: text.size });
      return;
    }
    onMeta(file ? { language: file.kind, lines: 0, size: file.size } : null);
  }, [text, file, onMeta]);

  if (error) {
    return <p className="pj-preview-note">{error}</p>;
  }
  if (!file) {
    return <p className="pj-preview-note">Loading…</p>;
  }
  if (!isTextFile(file)) {
    return (
      <div className="pj-rich-preview">
        <FilePreviewBody data={file} />
      </div>
    );
  }
  return (
    <div className="pj-code wbg-code-view" ref={bodyRef}>
      <table
        className="wbg-diff-table"
        style={{ minWidth: 46 + 3 + 10 + Math.ceil(longest * CHAR_W) + 24 }}
      >
        <colgroup>
          <col className="wbg-col-ln" />
          <col className="wbg-col-gutter" />
          <col />
        </colgroup>
        <tbody>
          {win.top ? <tr className="wbg-spacer" style={{ height: win.top }} /> : null}
          {lines.slice(win.start, win.end).map((line, k) => {
            const n = win.start + k + 1;
            return (
              <tr key={n} className="wbg-dl">
                <td className="wbg-ln">{n}</td>
                <td className="wbg-gutter" />
                <td className="wbg-code">
                  <Code text={line} language={file.language} inBlock={blocks[n - 1]} />
                </td>
              </tr>
            );
          })}
          {win.bottom ? <tr className="wbg-spacer" style={{ height: win.bottom }} /> : null}
        </tbody>
      </table>
    </div>
  );
}

/* The rendered preview of a Markdown file: the plain endpoint answers it with
   a markdown descriptor; anything else falls back to the source view. */
export function PanelMarkdownPreview({
  absPath,
  worktree,
  path,
  plain,
  device,
  onMeta,
}: {
  absPath: string;
  worktree: string;
  path: string;
  plain: boolean;
  device?: string;
  onMeta: (meta: PreviewMeta | null) => void;
}) {
  const [state, setState] = useState<
    | { status: "loading" }
    | { status: "markdown"; file: WorkbenchPreview }
    | { status: "source" }
  >({ status: "loading" });

  useEffect(() => {
    let cancelled = false;
    readPlainFile(absPath, device)
      .then((content) => {
        if (cancelled) return;
        setState(
          isMarkdownDescriptor(content)
            ? { status: "markdown", file: content }
            : { status: "source" }
        );
      })
      .catch(() => !cancelled && setState({ status: "source" }));
    return () => {
      cancelled = true;
    };
  }, [absPath, device]);

  useEffect(() => {
    if (state.status === "markdown") {
      onMeta({ language: "markdown", lines: 0, size: state.file.size });
    }
  }, [state, onMeta]);

  if (state.status === "loading") {
    return <p className="pj-preview-note">Loading…</p>;
  }
  if (state.status === "source") {
    return (
      <PanelFileBody
        worktree={worktree}
        path={path}
        plain={plain}
        device={device}
        onMeta={onMeta}
      />
    );
  }
  return (
    <div className="pj-rich-preview">
      <FilePreviewBody data={state.file} />
    </div>
  );
}
