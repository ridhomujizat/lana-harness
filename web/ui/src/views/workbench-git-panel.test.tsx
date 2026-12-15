import { afterEach, describe, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  within,
} from "@testing-library/react";

import type { GitInfo, GitStatus } from "../api/workbench-git";

vi.mock("../api/workbench-git", async (orig) => {
  const never = () => new Promise<never>(() => {});
  return {
    ...(await orig<typeof import("../api/workbench-git")>()),
    resolveGitDirs: vi.fn(() => Promise.resolve({ dirs: {} })),
    getGitStatus: vi.fn(never),
    getGitDiff: vi.fn(never),
    getGitSettings: vi.fn(() =>
      Promise.resolve({
        base: "development",
        worktree_root: "",
        warn_shared: true,
      }),
    ),
    putGitSettings: vi.fn(never),
    listGitWorktrees: vi.fn(never),
    getGitRoot: vi.fn(never),
    getGitTree: vi.fn(never),
  };
});

import { ChangesTab } from "./workbench-changes";
import { GitPanel, readWidth, type GitPanelProps } from "./workbench-git-panel";
import { useWorkbenchGit } from "./workbench-git-state";
import type { WbLayout } from "./workbench-model";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

const info: GitInfo = {
  repo: "/Users/me/lana",
  worktree: "/Users/me/lana",
  branch: "feature/workbench-r2-a-really-descriptive-branch",
  short: "workbench-r2",
  head: "abc1234",
  color: "#a78bfa",
  detached: false,
  main: true,
};

const status: GitStatus = {
  worktree: info.worktree,
  branch: info.branch,
  ahead: 0,
  behind: 0,
  scope: "uncommitted",
  files: [
    {
      path: "web/ui/src/views/workbench-git-panel.tsx",
      status: "M",
      add: 12,
      del: 3,
      binary: false,
    },
    {
      path: "web/ui/src/styles/workbench-git.css",
      status: "A",
      add: 40,
      del: 0,
      binary: false,
    },
    { path: "README.md", status: "D", add: 0, del: 7, binary: false },
  ],
  totals: { files: 3, add: 52, del: 10 },
} as GitStatus;

function panel(over: Partial<GitPanelProps> = {}) {
  const props: GitPanelProps = {
    tab: "changes",
    onTab: () => {},
    worktree: info,
    inSpace: [],
    pinned: false,
    onPin: () => {},
    onPick: () => {},
    maximized: false,
    onMaximize: () => {},
    onClose: () => {},
    status,
    onRefresh: () => {},
    file: { path: null },
    onFile: () => {},
    external: null,
    worktreesTab: null,
    focusMode: false,
    onFocusMode: () => {},
    ...over,
  };
  return render(<GitPanel {...props} />);
}

describe("panel header", () => {
  it("has labelled tabs with the change count", () => {
    panel();
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual([
      "Files",
      "Changes3",
      "Worktrees",
    ]);
    expect(
      screen
        .getByRole("tab", { name: /Changes/ })
        .getAttribute("aria-selected"),
    ).toBe("true");
    for (const name of [
      "Focus mode",
      "Refresh",
      "Maximize panel",
      "Close panel",
    ])
      expect(screen.getByRole("button", { name })).toBeTruthy();
  });

  it("shows the full branch, the base and that it follows the focused pane", async () => {
    const { container } = panel();
    const row = container.querySelector(".wbg-branch-row");
    expect(row).not.toBeNull();
    expect(row?.textContent).toContain(info.branch);
    expect(row?.querySelector(".wbg-vs")?.textContent).toBe("vs");
    expect(
      await screen.findByRole("button", { name: "Base branch development" }),
    ).toBeTruthy();
    expect(row?.textContent).toContain("Follows focused pane");
    /* The header holds no picker any more. */
    expect(container.querySelector(".wbg-head .wbg-picker")).toBeNull();
  });

  it("shows a pin instead of following, and a click follows again", () => {
    const onFollow = vi.fn();
    panel({ pinned: true, onFollow });
    fireEvent.click(screen.getByRole("button", { name: /Pinned/ }));
    expect(onFollow).toHaveBeenCalled();
  });
});

describe("Changes tab", () => {
  it("puts the file list above the diff", () => {
    const { container } = panel();
    const list = container.querySelector(".wbg-changes > .wbg-changes-list");
    const viewer = container.querySelector(".wbg-changes > .wbg-viewer");
    expect(list).not.toBeNull();
    expect(viewer).not.toBeNull();
    expect(
      list!.compareDocumentPosition(viewer!) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(container.querySelector(".wbg-split")).toBeNull();
  });

  it("labels the scopes as a segmented control", () => {
    panel();
    const group = screen.getByRole("group", { name: "Scope" });
    expect(
      [...group.querySelectorAll("button")].map(
        (b) => b.querySelector(".wbg-scope-label")?.textContent,
      ),
    ).toEqual(["Uncommitted", "Whole branch", "Last commit"]);
    expect(
      screen
        .getByRole("button", { name: /Uncommitted/ })
        .getAttribute("aria-pressed"),
    ).toBe("true");
  });

  it("shows the file position and steps the files with [ and ]", () => {
    const onSelect = vi.fn();
    const { container } = render(
      <ChangesTab
        worktree={info.worktree}
        status={status}
        scopeKind="uncommitted"
        onScopeKind={() => {}}
        commit={null}
        onCommit={() => {}}
        selected={status.files[1]!.path}
        onSelect={onSelect}
        onOpenFile={() => {}}
      />,
    );
    expect(container.querySelector(".wbg-foot-pos")?.textContent).toBe(
      "2 of 3 files",
    );
    const tab = container.querySelector(".wbg-changes")!;
    fireEvent.keyDown(tab, { key: "]" });
    expect(onSelect).toHaveBeenLastCalledWith(status.files[2]!.path);
    fireEvent.keyDown(tab, { key: "[" });
    expect(onSelect).toHaveBeenLastCalledWith(status.files[0]!.path);
  });

  it("shows the dim folder before the file name", () => {
    const { container } = panel({ status });
    const row = container.querySelector(".wbg-changes-list .wbg-change");
    expect(row?.querySelector(".wbg-change-dir")?.textContent).toBe(
      "web/ui/src/views/",
    );
    expect(row?.querySelector(".wbg-change-name")?.textContent).toBe(
      "workbench-git-panel.tsx",
    );
  });
});

describe("panel width", () => {
  it("opens 520 px wide by default", () => {
    vi.stubGlobal("innerWidth", 1440);
    expect(readWidth()).toBe(520);
    vi.unstubAllGlobals();
  });

  it("keeps a width the owner dragged", () => {
    window.localStorage.setItem("lana.workbench.previewWidth", "700");
    expect(readWidth()).toBe(700);
  });
});

describe("Files and Changes toggle", () => {
  const setup = () =>
    renderHook(() =>
      useWorkbenchGit({
        layout: {} as WbLayout,
        sessions: {},
        space: undefined,
        tab: undefined,
        phone: false,
        openTab: () => {},
      }),
    );

  it("is a pair of icon buttons named by aria-label", () => {
    const { result } = setup();
    render(<>{result.current.toggleButton}</>);
    const group = screen.getByRole("group", { name: "Files and changes" });
    expect(within(group).getByRole("button", { name: "Files" })).toBeTruthy();
    expect(within(group).getByRole("button", { name: "Changes" })).toBeTruthy();
    expect(group.textContent).toBe("");
  });

  it("opens the panel on the clicked tab", () => {
    const { result } = setup();
    const view = render(<>{result.current.toggleButton}</>);
    act(() => fireEvent.click(screen.getByRole("button", { name: "Files" })));
    expect(result.current.open).toBe(true);
    view.rerender(<>{result.current.panel}</>);
    expect(
      screen.getByRole("tab", { name: "Files" }).getAttribute("aria-selected"),
    ).toBe("true");
  });
});
