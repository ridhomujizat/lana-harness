import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../api/projects", async (orig) => ({
  ...(await orig<typeof import("../api/projects")>()),
  listProjects: vi.fn(),
  updateProject: vi.fn(),
}));
vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  getWorkbenchLayout: vi.fn(),
  listWorkbenchSessions: vi.fn(),
  putWorkbenchLayout: vi.fn(),
}));
vi.mock("../views/presence", async (orig) => ({
  ...(await orig<typeof import("../views/presence")>()),
  setRoomPinned: vi.fn(),
}));

import { listProjects, PROJECTS_CHANGED_EVENT, updateProject } from "../api/projects";
import type { RoomRow } from "../api/rooms";
import { getWorkbenchLayout, listWorkbenchSessions, putWorkbenchLayout } from "../api/workbench";
import { setRoomPinned } from "../views/presence";
import type { Route } from "./router";
import { SidebarPins, pinSectionKey, usePinGroups } from "./sidebar-pins";

const HOME: Route = { view: "home", section: "home", params: {}, path: "#/home" };

const project = (id: string, over = {}) => ({
  id,
  name: id,
  icon: "rocket",
  color: "blue",
  pinned: false,
  stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
  ...over,
});
const space = (id: string, over = {}) => ({ id, name: id, color: "#3E9C8F", dir: "", auto: false, tabs: [], ...over });
const room = (name: string, over = {}) =>
  ({ name, kind: "agent", color: "blue", members: [], presence: { state: "online" }, ...over }) as unknown as RoomRow;

function Pins({ route = HOME, rooms = [], rail = false }: { route?: Route; rooms?: RoomRow[]; rail?: boolean }) {
  return (
    <>
      {usePinGroups(route, rooms).map((group) => (
        <SidebarPins key={group.section} group={group} rail={rail} />
      ))}
    </>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(getWorkbenchLayout).mockResolvedValue({ version: 1, spaces: [] });
  vi.mocked(listWorkbenchSessions).mockResolvedValue({ sessions: [] } as never);
  vi.mocked(updateProject).mockResolvedValue({} as never);
  vi.mocked(putWorkbenchLayout).mockResolvedValue(undefined);
});

describe("sidebar pins (spec 100)", () => {
  it("shows nothing while nothing is pinned", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("shop")] as never);
    const { container } = render(<Pins rooms={[room("dana")]} />);
    await act(async () => {});
    expect(container.querySelector(".side-pins")).toBeNull();
    expect(listWorkbenchSessions).not.toHaveBeenCalled();
  });

  it("lists pinned projects, spaces and agents in their own sections", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      project("shop", { pinned: true, stats: { chats: 1, needs_you: 1, working: 0, last_active: 0 } }),
      project("other"),
    ] as never);
    vi.mocked(getWorkbenchLayout).mockResolvedValue({ version: 1, spaces: [space("api", { pinned: true }), space("web")] });
    render(<Pins rooms={[room("dana", { pinned_at: 5, presence: { state: "working" } }), room("rina")]} />);
    const projects = await screen.findByRole("list", { name: "Pinned projects" });
    expect(within(projects).getByRole("link").getAttribute("href")).toBe("#/projects/shop");
    expect(within(projects).getByRole("link").getAttribute("aria-label")).toBe("shop, needs you");
    const spaces = screen.getByRole("list", { name: "Pinned spaces" });
    expect(within(spaces).getByRole("link").getAttribute("href")).toBe("#/workbench?space=api");
    const agents = screen.getByRole("list", { name: "Pinned agents" });
    expect(within(agents).getAllByRole("link").map((a) => a.getAttribute("aria-label"))).toEqual(["dana, working"]);
  });

  it("folds a section and remembers it", async () => {
    render(<Pins rooms={[room("dana", { pinned_at: 5 })]} />);
    const toggle = await screen.findByRole("button", { name: "Agents" });
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(document.getElementById("sidebar-pins-agents")?.hidden).toBe(true);
    expect(window.localStorage.getItem(pinSectionKey("agents"))).toBe("closed");
  });

  it("keeps the icons of a folded section in the rail", async () => {
    window.localStorage.setItem(pinSectionKey("agents"), "closed");
    render(<Pins rail rooms={[room("dana", { pinned_at: 5 })]} />);
    await act(async () => {});
    expect(screen.getByRole("link", { name: "dana" }).getAttribute("data-tip")).toBe("dana");
  });

  it("pins and unpins each kind", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("shop", { pinned: true }), project("other")] as never);
    vi.mocked(getWorkbenchLayout).mockImplementation(async () => ({
      version: 1,
      extra: "kept",
      spaces: [space("api", { pinned: true }), space("web")],
    }));
    render(<Pins rooms={[room("dana", { pinned_at: 5 }), room("rina")]} />);
    fireEvent.click(await screen.findByRole("button", { name: "Unpin shop" }));
    expect(updateProject).toHaveBeenCalledWith("shop", { pinned: false });
    fireEvent.click(screen.getByRole("button", { name: "Unpin dana" }));
    expect(setRoomPinned).toHaveBeenCalledWith("dana", false);
    fireEvent.click(screen.getByRole("button", { name: "Pin more spaces" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /web/ }));
    await waitFor(() => expect(putWorkbenchLayout).toHaveBeenCalled());
    const saved = vi.mocked(putWorkbenchLayout).mock.calls[0]?.[0] as { extra: string; spaces: { pinned?: boolean }[] };
    expect(saved.extra).toBe("kept");
    expect(saved.spaces.map((sp) => sp.pinned)).toEqual([true, true]);
  });

  it("follows a project change and drops the section with its last pin", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("shop", { pinned: true })] as never);
    render(<Pins />);
    await screen.findByRole("link", { name: "shop" });
    vi.mocked(listProjects).mockResolvedValue([project("shop")] as never);
    act(() => void window.dispatchEvent(new Event(PROJECTS_CHANGED_EVENT)));
    await waitFor(() => expect(document.querySelector(".side-pins")).toBeNull());
  });

  it("marks the page on screen", async () => {
    render(<Pins route={{ view: "chat", section: "chats", params: { name: "dana" }, path: "" }} rooms={[room("dana", { pinned_at: 5 })]} />);
    await act(async () => {});
    expect(screen.getByRole("link", { name: "dana" }).getAttribute("aria-current")).toBe("page");
  });
});
