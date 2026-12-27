import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTriggers: vi.fn(),
  createTrigger: vi.fn(),
  setTriggerEnabled: vi.fn(),
  fireTrigger: vi.fn(),
  deleteTrigger: vi.fn(),
}));

import { ApiError } from "../api/client";
import {
  createTrigger,
  deleteTrigger,
  fireTrigger,
  listTriggers,
  normalizeTask,
  setTriggerEnabled,
} from "../api/orchestration";
import type { TaskScope, TaskTrigger } from "../api/orchestration";
import { TaskTriggers, cronFor, triggerText } from "./task-triggers";

const SCOPE: TaskScope = { kind: "project", id: "postmen" };
const NIGHTLY: TaskTrigger = {
  id: "tr1",
  name: "Nightly check",
  kind: "recurring",
  enabled: true,
  cron: cronFor("09:30", "1,2,3,4,5"),
  run_at: "",
  extra: {},
};

beforeEach(() => {
  for (const fn of [listTriggers, createTrigger, setTriggerEnabled, fireTrigger, deleteTrigger]) {
    vi.mocked(fn as () => unknown).mockReset();
  }
  vi.mocked(listTriggers).mockResolvedValue([NIGHTLY]);
});

describe("schedule text", () => {
  it("reads back the local time and days it was made from", () => {
    const text = (time: string, days: string) => triggerText({ kind: "recurring", cron: cronFor(time, days), run_at: "" });
    expect(text("09:30", "0,1,2,3,4,5,6")).toBe("Every day at 09:30");
    /* Near midnight the UTC day differs from the local one in most zones. */
    expect(text("00:15", "1,2,3,4,5")).toBe("Every weekday at 00:15");
    expect(text("23:45", "6")).toBe("Every Saturday at 23:45");
  });

  it("shows a schedule it cannot put in words as it is", () => {
    expect(triggerText({ kind: "recurring", cron: "*/5 * * * *", run_at: "" })).toBe("Repeats: */5 * * * * (UTC)");
  });
});

describe("TaskTriggers", () => {
  it("runs one now and names the task the server created", async () => {
    vi.mocked(fireTrigger).mockResolvedValue(normalizeTask({ id: "t1", title: "Nightly check", state: "queued" }));
    render(<TaskTriggers scope={SCOPE} />);
    expect(await screen.findByText("Every weekday at 09:30")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Run Nightly check now" }));
    expect(await screen.findByText("Created the task “Nightly check”.")).toBeTruthy();
    expect(fireTrigger).toHaveBeenCalledWith(SCOPE, "tr1");
  });

  it("keeps the switch where the server has it when the change fails", async () => {
    vi.mocked(setTriggerEnabled).mockRejectedValue(new ApiError(500, "internal_error", "Database is locked"));
    render(<TaskTriggers scope={SCOPE} />);
    const toggle = (await screen.findByRole("checkbox", { name: "Nightly check" })) as HTMLInputElement;
    fireEvent.click(toggle);
    expect(await screen.findByText(/Database is locked/)).toBeTruthy();
    expect(toggle.checked).toBe(true);
  });

  it("adds a repeating schedule", async () => {
    vi.mocked(createTrigger).mockResolvedValue({ ...NIGHTLY, id: "tr2", name: "Update the docs" });
    render(<TaskTriggers scope={SCOPE} />);
    fireEvent.click(await screen.findByRole("button", { name: "Add schedule" }));
    const dialog = screen.getByRole("dialog", { name: "Add schedule" });
    fireEvent.change(within(dialog).getByRole("textbox", { name: "What should each task do?" }), { target: { value: "Update the docs" } });
    fireEvent.change(within(dialog).getByLabelText("Time"), { target: { value: "07:00" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add schedule" }));
    expect(await screen.findByText("Update the docs")).toBeTruthy();
    expect(createTrigger).toHaveBeenCalledWith(SCOPE, {
      name: "Update the docs",
      kind: "recurring",
      cron: cronFor("07:00", "0,1,2,3,4,5,6"),
      title_template: "Update the docs",
      brief_template: "Update the docs",
      enabled: true,
    });
  });

  it("asks before it deletes one", async () => {
    vi.mocked(deleteTrigger).mockResolvedValue(undefined);
    render(<TaskTriggers scope={SCOPE} />);
    fireEvent.click(await screen.findByRole("button", { name: "Delete Nightly check" }));
    expect(deleteTrigger).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Delete schedule" }));
    await waitFor(() => expect(screen.queryByText("Nightly check")).toBeNull());
    expect(deleteTrigger).toHaveBeenCalledWith(SCOPE, "tr1");
  });
});
