import { useMemo, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent } from "react";
import { Ic } from "../ui/icons";
import { Button, Skeleton } from "../ui/gr8r";
import { useAgentLabel } from "./agent-label";
import { ancestorsOf, buildTree } from "./knowledge-model";
import type { TreeNode } from "./knowledge-model";
import { useScrollMemory, useShell } from "./knowledge-shell";

/* Spec 96 REQ-KRD-010: the notes of this device as folders. The folder of the
   open note opens by itself; what the owner opened or closed is remembered. */

const OPEN_KEY = "lana.knowledge.folders";
const PAGE = 200;

function loadFolders(): Record<string, boolean> {
  try {
    const saved: unknown = JSON.parse(window.localStorage.getItem(OPEN_KEY) || "null");
    return saved && typeof saved === "object" ? (saved as Record<string, boolean>) : {};
  } catch {
    return {};
  }
}

function saveFolders(folders: Record<string, boolean>): void {
  try {
    window.localStorage.setItem(OPEN_KEY, JSON.stringify(folders));
  } catch {
    /* Private browsing: the folders reset on the next visit. */
  }
}

const OPEN_FIRST = new Set(["wiki", "wiki/Topics", "memory", "sources"]);

function Row({ node, depth, active, open, onToggle }: {
  node: TreeNode;
  depth: number;
  active: string;
  open: (id: string) => boolean;
  onToggle: (id: string) => void;
}) {
  const { library } = useShell();
  const [limit, setLimit] = useState(PAGE);
  const indent = { paddingLeft: 8 + depth * 14 };
  if (node.message) {
    return (
      <li className="kn-tree-msg" style={indent} role={node.retry ? "alert" : undefined}>
        <span>{node.message}</span>
        {node.retry ? <Button size="sm" variant="secondary" onClick={library.refresh}>Try again</Button> : null}
      </li>
    );
  }
  const text = (
    <>
      {node.icon ? <Ic name={node.icon} size={15} /> : null}
      <span className="kn-row-t trunc" data-tip-compact={node.label}>{node.label}</span>
      {node.mark ? (
        <span
          className={"kn-mark is-" + node.mark}
          role="img"
          aria-label={node.mark === "pending" ? "Queued" : "Failed"}
          data-tip={node.mark === "pending" ? "Queued: Lana will compile it" : "Lana could not compile it"}
        />
      ) : null}
      {node.count !== undefined ? <span className="kn-count">{node.count}</span> : null}
    </>
  );
  const on = node.href === active;
  if (!node.children) {
    return (
      <li>
        <a
          className={"kn-row" + (on ? " on" : "")}
          href={node.href}
          aria-current={on ? "page" : undefined}
          data-kn-row=""
          style={{ paddingLeft: indent.paddingLeft + 18 }}
        >
          {text}
        </a>
      </li>
    );
  }
  const expanded = open(node.id);
  const children = node.children.slice(0, limit);
  const left = node.children.length - children.length;
  const chevron = <Ic name={expanded ? "chevron-down" : "chevron-right"} size={13} />;
  const top = depth === 0 ? " is-top" : "";
  return (
    <li>
      {node.href ? (
        <div className={"kn-row kn-row-split" + top + (on ? " on" : "")} style={indent}>
          <button
            type="button"
            className="kn-twist"
            aria-expanded={expanded}
            aria-label={(expanded ? "Close " : "Open ") + node.label}
            onClick={() => onToggle(node.id)}
          >
            {chevron}
          </button>
          <a href={node.href} aria-current={on ? "page" : undefined} data-kn-row="">{text}</a>
        </div>
      ) : (
        <button
          type="button"
          className={"kn-row" + top}
          aria-expanded={expanded}
          data-kn-row=""
          style={indent}
          onClick={() => onToggle(node.id)}
        >
          {chevron}
          {text}
        </button>
      )}
      {expanded ? (
        <ul>
          {children.map((child) => (
            <Row key={child.id} node={child} depth={depth + 1} active={active} open={open} onToggle={onToggle} />
          ))}
          {left > 0 ? (
            <li>
              <button type="button" className="kn-row kn-more" onClick={() => setLimit(limit + PAGE)}>
                Show {Math.min(left, PAGE)} more
              </button>
            </li>
          ) : null}
        </ul>
      ) : null}
    </li>
  );
}

function moveFocus(event: ReactKeyboardEvent<HTMLElement>) {
  const step = event.key === "ArrowDown" ? 1 : event.key === "ArrowUp" ? -1 : 0;
  const side = event.key === "ArrowRight" ? "false" : event.key === "ArrowLeft" ? "true" : "";
  if ((!step && !side) || event.metaKey || event.ctrlKey || event.altKey) return;
  const row = (event.target as HTMLElement).closest<HTMLElement>("[data-kn-row]");
  if (!row) return;
  if (step) {
    const rows = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("[data-kn-row]"));
    rows[rows.indexOf(row) + step]?.focus();
  } else {
    const twist = row.hasAttribute("aria-expanded") ? row : row.parentElement?.querySelector<HTMLElement>(".kn-twist");
    if (twist?.getAttribute("aria-expanded") !== side) return;
    twist.click();
  }
  event.preventDefault();
}

export function FileTree({ active, available }: { active: string; available: boolean }) {
  const label = useAgentLabel();
  const { library } = useShell();
  const tree = useMemo(() => buildTree(library, label, available), [library, label, available]);
  const [folders, setFolders] = useState(loadFolders);
  const loading = available && !library.graph.data && !library.graph.error;
  const { ref, onScroll } = useScrollMemory("files", !loading);

  /* The open note is always reachable in the tree: its folders open once when
     it is shown, and the owner may still close them. */
  const path = ancestorsOf(tree, active);
  const reveal = path.length ? active + "\n" + path.join("\n") : "";
  const [revealed, setRevealed] = useState("");
  if (reveal && reveal !== revealed) {
    setRevealed(reveal);
    setFolders({ ...folders, ...Object.fromEntries(path.map((id) => [id, true])) });
  }

  /* One project is the common case: show its notes right away. */
  const only = library.projects.data?.length === 1 ? "memory/" + library.projects.data[0]?.id : "";
  const open = (id: string) => folders[id] ?? (OPEN_FIRST.has(id) || id === only);
  const toggle = (id: string) => {
    const next = { ...folders, [id]: !open(id) };
    setFolders(next);
    saveFolders(next);
  };

  return (
    <div ref={ref} onScroll={onScroll} className="kn-tree">
      {loading ? (
        <div className="kn-tree-wait" aria-busy="true">
          <span className="sr" role="status">Loading notes…</span>
          {[58, 72, 64, 80, 52].map((width, index) => <Skeleton key={index} width={width + "%"} height={13} />)}
        </div>
      ) : (
        <nav aria-label="Notes" onKeyDown={moveFocus}>
          <ul>
            {tree.map((node) => (
              <Row key={node.id} node={node} depth={0} active={active} open={open} onToggle={toggle} />
            ))}
          </ul>
          {library.graph.data?.truncated ? (
            <p className="kn-quiet kn-tree-foot">Only the most linked notes are listed. Search finds the others.</p>
          ) : null}
        </nav>
      )}
    </div>
  );
}
