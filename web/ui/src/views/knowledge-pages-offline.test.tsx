import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { __setDevicesForTest } from "../api/devices";
import { fixtureOnlinePeer } from "../preview/devices-fixtures";

vi.mock("../api/knowledge", async (orig) => {
  const actual = await orig<typeof import("../api/knowledge")>();
  return {
    ...actual,
    getKnowledgePages: vi.fn((_scope: string, _q: string, _limit?: number, device?: string) => {
      if (device) {
        return Promise.resolve({
          pages: [
            {
              path: "wiki/nixos-note.md",
              title: "NixOS Note",
              scope: "shared",
              type: "note",
              description: "",
              updated: "2026-12-21",
              mtime: 100,
            },
          ],
          total: 1,
        });
      }
      return Promise.resolve({ pages: [], total: 0 });
    }),
    getKnowledgePageDetail: vi.fn(() =>
      Promise.resolve({
        path: "wiki/nixos-note.md",
        title: "NixOS Note",
        scope: "shared",
        from: 1,
        to: 1,
        total: 1,
        markdown: "Remote content from NixOS",
        links_out: [],
        links_in: [],
      })
    ),
  };
});

import { PagesTab } from "./knowledge-pages";

describe("PagesTab remote offline regression", () => {
  beforeEach(() => {
    __setDevicesForTest([fixtureOnlinePeer]);
  });

  it("clears remote page content and laptop label when its laptop goes offline", async () => {
    const { rerender } = render(
      <PagesTab
        scopes={[{ scope: "shared", pages: 0, journal_days: 0, updated_at: 0 }]}
        defaultAgent="lana"
      />
    );

    await waitFor(() => {
      expect(screen.getByText("NixOS Note")).toBeTruthy();
    });
    fireEvent.click(screen.getByText("NixOS Note"));
    // Simulate the hash route passing the selected page path to PagesTab.
    rerender(
      <PagesTab
        scopes={[{ scope: "shared", pages: 0, journal_days: 0, updated_at: 0 }]}
        page="wiki/nixos-note.md"
        defaultAgent="lana"
      />
    );

    await waitFor(() => {
      expect(screen.getByText(/Saved on NixOS laptop/)).toBeTruthy();
      expect(screen.getByText("Remote content from NixOS")).toBeTruthy();
    });

    // Laptop goes offline -> both list row AND reader content/label vanish.
    act(() => {
      __setDevicesForTest([]);
    });

    await waitFor(() => {
      expect(screen.queryByText(/Saved on NixOS laptop/)).toBeNull();
      expect(screen.queryByText("Remote content from NixOS")).toBeNull();
      expect(screen.queryByText("NixOS Note")).toBeNull();
    });
  });
});
