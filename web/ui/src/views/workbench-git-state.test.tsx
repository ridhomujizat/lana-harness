import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WorkbenchPreview, WorkbenchSession } from "../api/workbench";
import type { GitInfo } from "../api/workbench-git";
import { useWorkbenchGit, type UseWorkbenchGit } from "./workbench-git-state";
import type { WbLayout, WbSpace, WbTab } from "./workbench-model";

const infoA: GitInfo = {
  repo: "/repo/lana-harness",
  worktree: "/repo/lana-harness",
  short: "lana",
  branch: "development",
  head: "abc1234",
  color: "#3b82f6",
  detached: false,
  main: true,
};

const infoB: GitInfo = {
  repo: "/repo/other",
  worktree: "/repo/other",
  short: "other",
  branch: "main",
  head: "def5678",
  color: "#10b981",
  detached: false,
  main: true,
};

vi.mock("./workbench-git-hooks", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./workbench-git-hooks")>();
  return {
    ...actual,
    useGitResolve: () => ({
      map: {
        "/repo/lana-harness": infoA,
        "/repo/other": infoB,
      },
      refresh: () => {},
    }),
    useGitStatus: () => ({ data: null, error: "", loading: false, refresh: () => {} }),
  };
});

vi.mock("./workbench-root", () => ({
  RootFilesTab: ({ root }: { root: { path: string } }) => (
    <div data-testid="outside-root">{root.path}</div>
  ),
  RootChangesTab: () => <div data-testid="root-changes" />,
  RootPicker: () => null,
  RootRepoChooser: () => null,
  useRootSummary: () => ({ summary: null, repoTags: {}, refresh: () => {} }),
}));

vi.mock("./workbench-files", () => ({
  FilesTab: ({ worktree, external }: { worktree: string; external?: WorkbenchPreview | null }) => (
    <div data-testid="files-tab" data-external={external?.path ?? ""}>
      {worktree}
    </div>
  ),
  ExternalView: ({ data }: { data: WorkbenchPreview }) => (
    <div data-testid="external-view">{data.path}</div>
  ),
}));

vi.mock("./workbench-changes", () => ({
  ChangesTab: ({ worktree }: { worktree: string }) => (
    <div data-testid="changes-tab">{worktree}</div>
  ),
  readScopeKind: () => "uncommitted",
  saveScopeKind: () => {},
  scopeOf: () => "uncommitted",
  StatusLetter: () => null,
  Counts: () => null,
}));

vi.mock("./workbench-worktrees", () => ({
  WorktreesTab: () => <div data-testid="worktrees-tab" />,
}));

function makeSession(id: string, dir: string): WorkbenchSession {
  return {
    id,
    dir,
    cwd: dir,
    title: id,
    state: "running",
    program: "claude",
    cols: 80,
    rows: 24,
  } as unknown as WorkbenchSession;
}

function makeSpace(id: string, sessionId: string): { space: WbSpace; tab: WbTab } {
  const tab: WbTab = {
    id: "tab-" + id,
    title: id,
    root: { type: "pane", id: "pane-" + sessionId, session: sessionId },
    focus: sessionId,
  } as unknown as WbTab;
  const space: WbSpace = {
    id,
    name: id,
    tabs: [tab],
    active: tab.id,
  } as unknown as WbSpace;
  return { space, tab };
}

const outsideDirPreview: WorkbenchPreview = {
  kind: "dir",
  path: "/Users/ridho/coding/sxored-smbc",
  name: "sxored-smbc",
  dir: "/Users/ridho/coding",
  size: 0,
  line: 0,
  col: 0,
  url: "",
  raw_url: "",
};

const externalFilePreview: WorkbenchPreview = {
  kind: "text",
  path: "/tmp/note.txt",
  name: "note.txt",
  dir: "/tmp",
  size: 12,
  line: 0,
  col: 0,
  url: "",
  raw_url: "",
};

describe("useWorkbenchGit path override reset", () => {
  let api: UseWorkbenchGit | null = null;
  const sessions: Record<string, WorkbenchSession> = {
    s1: makeSession("s1", "/repo/lana-harness"),
    s2: makeSession("s2", "/repo/other"),
  };

  function Harness({ space, tab }: { space: WbSpace; tab: WbTab }) {
    const git = useWorkbenchGit({
      layout: { spaces: [space], active: space.id } as unknown as WbLayout,
      sessions,
      space,
      tab,
      phone: true,
      openTab: () => {},
    });
    api = git;
    return <>{git.panel}</>;
  }

  beforeEach(() => {
    window.localStorage.clear();
    api = null;
  });

  afterEach(() => {
    api = null;
  });

  it("clears an outside folder when focus switches to another pane", () => {
    const first = makeSpace("sp1", "s1");
    const second = makeSpace("sp1", "s2");
    const { rerender } = render(<Harness space={first.space} tab={first.tab} />);

    act(() => {
      api?.showPreview("s1", outsideDirPreview);
    });
    expect(screen.getByTestId("outside-root").textContent).toBe("/Users/ridho/coding/sxored-smbc");

    rerender(<Harness space={second.space} tab={second.tab} />);
    expect(screen.queryByTestId("outside-root")).toBeNull();
    expect(screen.getByTestId("files-tab").textContent).toBe("/repo/other");
  });

  it("clears an outside folder when switching spaces", () => {
    const sp1 = makeSpace("sp1", "s1");
    const sp2 = makeSpace("sp2", "s1");
    const { rerender } = render(<Harness space={sp1.space} tab={sp1.tab} />);

    act(() => {
      api?.showPreview("s1", outsideDirPreview);
    });
    expect(screen.getByTestId("outside-root").textContent).toBe("/Users/ridho/coding/sxored-smbc");

    rerender(<Harness space={sp2.space} tab={sp2.tab} />);
    expect(screen.queryByTestId("outside-root")).toBeNull();
    expect(screen.getByTestId("files-tab").textContent).toBe("/repo/lana-harness");
  });

  it("clears an outside folder when closing and reopening the panel", () => {
    const sp1 = makeSpace("sp1", "s1");
    render(<Harness space={sp1.space} tab={sp1.tab} />);

    act(() => {
      api?.showPreview("s1", outsideDirPreview);
    });
    expect(screen.getByTestId("outside-root").textContent).toBe("/Users/ridho/coding/sxored-smbc");

    act(() => {
      api?.close();
    });
    act(() => {
      api?.toggle("files");
    });
    expect(screen.queryByTestId("outside-root")).toBeNull();
    expect(screen.getByTestId("files-tab").textContent).toBe("/repo/lana-harness");
  });

  it("clears an external file preview when switching panes or closing", () => {
    const first = makeSpace("sp1", "s1");
    const second = makeSpace("sp1", "s2");
    const { rerender } = render(<Harness space={first.space} tab={first.tab} />);

    act(() => {
      api?.showPreview("s1", externalFilePreview);
    });
    expect(screen.getByTestId("files-tab").getAttribute("data-external")).toBe("/tmp/note.txt");

    rerender(<Harness space={second.space} tab={second.tab} />);
    expect(screen.getByTestId("files-tab").getAttribute("data-external")).toBe("");
    expect(screen.getByTestId("files-tab").textContent).toBe("/repo/other");
  });
});
