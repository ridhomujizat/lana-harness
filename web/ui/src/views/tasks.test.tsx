import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

vi.mock("./workflows", () => ({
  WorkflowsPage: () => <div data-testid="workflows-view">Workflows view</div>,
}));
vi.mock("./schedules", () => ({
  SchedulesPage: () => <div data-testid="schedules-view">Schedules view</div>,
}));

import { TasksPage } from "./tasks";

afterEach(() => {
  window.history.replaceState(null, "", "#/");
});

describe("Tasks page (theme UX step 4)", () => {
  it("shows the page title, summary and segmented control", () => {
    render(<TasksPage />);
    expect(screen.getByRole("heading", { name: "Tasks" })).toBeTruthy();
    expect(
      screen.getByText("Automations react to something. Schedules run at a time.")
    ).toBeTruthy();
    expect(screen.getByRole("tablist", { name: "Task views" })).toBeTruthy();
    expect(
      screen.getAllByRole("tab").map((tab) => tab.textContent)
    ).toEqual(["Automations", "Schedules"]);
    expect(
      screen.getByRole("tab", { name: "Automations" }).getAttribute("aria-selected")
    ).toBe("true");
    expect(screen.getByTestId("workflows-view")).toBeTruthy();
  });

  it("switches to Schedules and keeps the tab in the hash query", () => {
    render(<TasksPage />);
    fireEvent.click(screen.getByRole("tab", { name: "Schedules" }));
    expect(screen.getByTestId("schedules-view")).toBeTruthy();
    expect(screen.queryByTestId("workflows-view")).toBeNull();
    expect(window.location.hash).toBe("#/tasks?tab=schedules");

    fireEvent.click(screen.getByRole("tab", { name: "Automations" }));
    expect(screen.getByTestId("workflows-view")).toBeTruthy();
    expect(window.location.hash).toBe("#/tasks");
  });

  it("opens the tab named by the route", () => {
    render(<TasksPage tab="schedules" />);
    expect(screen.getByTestId("schedules-view")).toBeTruthy();
    expect(
      screen.getByRole("tab", { name: "Schedules" }).getAttribute("aria-selected")
    ).toBe("true");
  });

  it("reads the tab from the hash query", () => {
    window.history.replaceState(null, "", "#/tasks?tab=schedules");
    render(<TasksPage />);
    expect(screen.getByTestId("schedules-view")).toBeTruthy();
  });
});
