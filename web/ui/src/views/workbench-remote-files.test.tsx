import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach } from "vitest";

const listFolderMock = vi.fn();
const readPlainFileMock = vi.fn();
const getGitStatusMock = vi.fn();
const getFigInfoMock = vi.fn();

vi.mock("../api/workbench-git", async (orig) => {
  const actual = await orig<typeof import("../api/workbench-git")>();
  return {
    ...actual,
    listFolder: (...args: unknown[]) => listFolderMock(...args),
    readPlainFile: (...args: unknown[]) => readPlainFileMock(...args),
    getGitStatus: (...args: unknown[]) => getGitStatusMock(...args),
  };
});

vi.mock("../api/workbench-figcraft", async (orig) => {
  const actual = await orig<typeof import("../api/workbench-figcraft")>();
  return {
    ...actual,
    getFigInfo: (...args: unknown[]) => getFigInfoMock(...args),
  };
});

import { RemoteWorkbenchFiles } from "./workbench-remote-files";

describe("RemoteWorkbenchFiles", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("passes explicit deviceId and renders markdown previews", async () => {
    listFolderMock.mockResolvedValue({
      dir: "/home/nadia/lana-harness",
      entries: [{ name: "README.md", kind: "file", size: 42 }],
      truncated: false,
    });
    readPlainFileMock.mockResolvedValue({
      path: "/home/nadia/lana-harness/README.md",
      kind: "text",
      size: 42,
      lines: 1,
      language: "markdown",
      text: "Hello from NixOS laptop",
    });

    render(
      <RemoteWorkbenchFiles
        deviceId="d_91be04aa"
        deviceName="NixOS laptop"
        dir="/home/nadia/lana-harness"
        onClose={() => {}}
      />
    );

    await waitFor(() => {
      expect(screen.getByText("README.md")).toBeTruthy();
    });
    expect(listFolderMock).toHaveBeenCalledWith("/home/nadia/lana-harness", "d_91be04aa");
    fireEvent.click(screen.getByText("README.md"));
    await waitFor(() => {
      expect(screen.getByText("Hello from NixOS laptop")).toBeTruthy();
    });
    expect(readPlainFileMock).toHaveBeenCalledWith("/home/nadia/lana-harness/README.md", "d_91be04aa");
  });

  it("discards stale files when switching from laptop A to B with identical path", async () => {
    let resolveA!: (v: unknown) => void;
    let resolveB!: (v: unknown) => void;
    listFolderMock.mockImplementation((_dir: string, dev: string) => {
      if (dev === "d_aaaaaaaa") {
        return new Promise((r) => {
          resolveA = r;
        });
      }
      return new Promise((r) => {
        resolveB = r;
      });
    });

    const { rerender } = render(
      <RemoteWorkbenchFiles
        deviceId="d_aaaaaaaa"
        deviceName="Laptop A"
        dir="/shared/repo"
        onClose={() => {}}
      />
    );

    // Switch to Laptop B with the EXACT same folder path before A finishes.
    rerender(
      <RemoteWorkbenchFiles
        deviceId="d_bbbbbbbb"
        deviceName="Laptop B"
        dir="/shared/repo"
        onClose={() => {}}
      />
    );

    // Laptop A resolves late -> MUST be ignored!
    resolveA({
      dir: "/shared/repo",
      entries: [{ name: "from-laptop-A.txt", kind: "file" }],
      truncated: false,
    });
    resolveB({
      dir: "/shared/repo",
      entries: [{ name: "from-laptop-B.txt", kind: "file" }],
      truncated: false,
    });

    await waitFor(() => {
      expect(screen.getByText("from-laptop-B.txt")).toBeTruthy();
    });
    expect(screen.queryByText("from-laptop-A.txt")).toBeNull();
  });

  it("renders image preview via device-proxied raw_url instead of binary placeholder", async () => {
    listFolderMock.mockResolvedValue({
      dir: "/home/nadia/lana-harness",
      entries: [{ name: "logo.png", kind: "file", size: 120 }],
      truncated: false,
    });
    readPlainFileMock.mockResolvedValue({
      path: "/home/nadia/lana-harness/logo.png",
      kind: "image",
      size: 120,
      raw_url: "/v1/devices/d_91be04aa/api/workbench/files/raw?token=abc",
    });

    render(
      <RemoteWorkbenchFiles
        deviceId="d_91be04aa"
        deviceName="NixOS laptop"
        dir="/home/nadia/lana-harness"
        onClose={() => {}}
      />
    );

    await waitFor(() => {
      expect(screen.getByText("logo.png")).toBeTruthy();
    });
    fireEvent.click(screen.getByText("logo.png"));
    await waitFor(() => {
      const img = screen.getByAltText("logo.png") as HTMLImageElement;
      expect(img.getAttribute("src")).toBe("/v1/devices/d_91be04aa/api/workbench/files/raw?token=abc");
    });
  });

  it("passes worktree-relative path to getFigInfo for remote .figcraft files", async () => {
    listFolderMock.mockResolvedValue({
      dir: "/home/user/repo",
      entries: [{ name: "mock.figcraft", kind: "file", size: 2048 }],
      truncated: false,
    });
    getFigInfoMock.mockResolvedValue({ pages: [{ name: "Page 1" }] });

    render(
      <RemoteWorkbenchFiles
        deviceId="d_91be04aa"
        deviceName="NixOS laptop"
        dir="/home/user/repo"
        onClose={() => {}}
      />
    );

    await waitFor(() => {
      expect(screen.getByText("mock.figcraft")).toBeTruthy();
    });
    fireEvent.click(screen.getByText("mock.figcraft"));
    await waitFor(() => {
      expect(screen.getByText("FigCraft file · 1 page(s)")).toBeTruthy();
    });
    expect(getFigInfoMock).toHaveBeenCalledWith("/home/user/repo", "mock.figcraft", false, "d_91be04aa");
  });
});
