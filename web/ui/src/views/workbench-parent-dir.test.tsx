import { afterEach, expect, it, vi } from "vitest";
import { cleanup, renderHook, waitFor } from "@testing-library/react";

import { resolveGitDirs, type GitInfo } from "../api/workbench-git";
import { parentDir, useGitResolve } from "./workbench-git-hooks";

vi.mock("../api/workbench-git", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-git")>()),
  resolveGitDirs: vi.fn(),
}));

afterEach(cleanup);

function info(over: Partial<GitInfo>): GitInfo {
  return { repo: "/code/lana/.git", worktree: "/code/lana", branch: "b", short: "b", head: "1", color: "#fff", detached: false, main: false, ...over };
}

it("sends a new tab from a linked worktree to the main checkout and leaves other folders alone", async () => {
  vi.mocked(resolveGitDirs).mockResolvedValue({
    dirs: {
      "/code/lana-worktree/login/web": info({ worktree: "/code/lana-worktree/login" }),
      "/code/lana/web": info({ main: true }),
      "/code/bare-wt": info({ repo: "/code/store.git", worktree: "/code/bare-wt" }),
      "/code": { repo: null },
    },
  });
  const dirs = ["/code/lana-worktree/login/web", "/code/lana/web", "/code/bare-wt", "/code"];
  const { result } = renderHook(() => useGitResolve(dirs, { device: "d_nix" }));
  await waitFor(() => expect(Object.keys(result.current.map)).toHaveLength(4));
  expect(resolveGitDirs).toHaveBeenCalledWith([...dirs].sort(), "d_nix");

  expect(parentDir("/code/lana-worktree/login/web", "d_nix")).toBe("/code/lana");
  expect(parentDir("/code/lana/web", "d_nix")).toBe("/code/lana/web");
  /* A bare repository has no main checkout. */
  expect(parentDir("/code/bare-wt", "d_nix")).toBe("/code/bare-wt");
  expect(parentDir("/code", "d_nix")).toBe("/code");
  /* Not resolved: another laptop, an unknown folder, no folder. */
  expect(parentDir("/code/lana-worktree/login/web")).toBe("/code/lana-worktree/login/web");
  expect(parentDir("")).toBe("");
});
