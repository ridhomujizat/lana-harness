import { act, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { request } from "../api/client";
import { folderName, spaceLabel } from "./workbench-model";
import { setTaskFolders, useTaskFolders, type TaskFolder } from "./workbench-task-folder";
import { TaskStrip } from "./workbench-task-strip";

vi.mock("../api/client", async (original) => ({ ...(await original<typeof import("../api/client")>()), request: vi.fn() }));

const dir = "/p/.lana-worktrees/app/task_06hb-owner-17";
const folder: TaskFolder = { dir, project_id: "rutin", project: "Rutin", task_id: "task_06HB", key: "RUT-2", title: "Timer fokus", taken_over: true };
const space = { id: "s", name: "task_06hb-owner-17", color: "", dir, tabs: [], auto: true };

describe("a task's own folder in the Workbench", () => {
  beforeEach(() => vi.mocked(request).mockReset());

  it("keeps the folder name until the task is known", () => {
    expect(folderName(dir)).toBe("task_06hb-owner-17");
    expect(folderName("")).toBe("~");
    expect(folderName("/Users/me/app")).toBe("app");
  });

  it("names the space, the pane and the strip after the project and the task", () => {
    act(() => setTaskFolders([folder]));
    expect(spaceLabel(space, {})).toBe("Rutin · RUT-2");
    expect(spaceLabel({ ...space, auto: false, name: "Mine" }, {})).toBe("Mine");
    expect(folderName(dir)).toBe("Rutin · RUT-2");
    expect(folderName(dir + "/src")).toBe("src");
    render(<TaskStrip dir={dir + "/src"} />);
    for (const text of ["You took over", "Rutin", "RUT-2", "Timer fokus"]) expect(screen.getByText(text)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open task" }).getAttribute("href")).toBe("#/projects/rutin/tasks?task=task_06HB");
    act(() => setTaskFolders([{ ...folder, taken_over: false }]));
    expect(screen.queryByText("You took over")).toBeNull();
  });

  it("shows nothing for a normal folder and asks the server only for task folders", async () => {
    vi.mocked(request).mockResolvedValue({ folders: [{ ...folder, title: "New title" }] });
    function Probe() {
      useTaskFolders([{ path: "/Users/me/app" }, { path: dir + "/src" }, { path: dir, device: "nixos" }]);
      return <><TaskStrip dir="/Users/me/app" /><TaskStrip dir={dir} /></>;
    }
    render(<Probe />);
    expect(await screen.findByText("New title")).toBeTruthy();
    expect(screen.getAllByRole("note")).toHaveLength(1);
    expect(vi.mocked(request).mock.calls.map((call) => call[1])).toEqual([
      "/v1/workbench/task-folders?dir=" + encodeURIComponent(dir),
      "/v1/devices/nixos/api/workbench/task-folders?dir=" + encodeURIComponent(dir),
    ]);
  });
});
