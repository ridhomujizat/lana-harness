import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "../api/client";
import { normalizeTask, type Task } from "../api/orchestration";
import { InlineTaskCard } from "./task-card";
import { TaskDetail } from "./task-detail";
import { validList, type Draft } from "./task-done-editor";
import type { TaskFeed } from "./task-feed";
import { NewTaskDialog } from "./task-new";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async orig => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listChoices: async () => [
    {
      profile_id: "claude-code", name: "Claude Code", kind: "tool", executor: "claude-code", roles: ["lead"], accounts: [], auto_account: true, available: true, reason: "",
      models: [
        { provider_id: "claude-code", model_id: "opus", label: "Claude Code · Opus (latest)", efforts: ["low", "high"] },
        { provider_id: "claude-code", model_id: "sonnet", label: "Claude Code · Sonnet (latest)" },
      ],
    },
  ],
}));

const items = [
  { id: "dw_1", text: "Keep commas", node_id: "csv", source: "owner", check: { kind: "command", command: "go test ./export" }, status: "met", reason: "exit 0" },
  { id: "dw_2", text: "Exclude archives", source: "agent", check: { kind: "review" }, status: "not_met", reason: "An archive remains" },
  { id: "dw_3", text: "Confirm the format", source: "default", check: { kind: "owner" }, status: "needs_owner", reason: "Check the date" },
];
function snapshot(extra = {}) {
  return normalizeTask({
    id: "task_1", title: "CSV export", state: "running", revision: 7, coordinator: "claude-code",
    plan: { nodes: [{ id: "csv", title: "Export", state: "running", acceptance_criteria: ["Keep titles"] }] },
    done_when: items, allowed_actions: ["set_done_when"], ...extra,
  });
}
function fake(): TaskFeed {
  return {
    scope: { kind: "project", id: "p1" }, status: "ready", stale: false, tasks: [], events: [], error: "",
    create: vi.fn(async () => snapshot()), refresh: vi.fn(),
    act: vi.fn(async t => t), decide: vi.fn(async t => t),
  };
}
function card(task: Task, feed = fake()) {
  return <InlineTaskCard task={task} feed={feed} onViewGraph={vi.fn()} />;
}
function panel(task: Task, feed = fake()) {
  return <TaskDetail task={task} tab="graph" onTab={vi.fn()} feed={feed} />;
}
const button = (name: string) => screen.getByRole("button", { name });
const input = (name: string) => screen.getByRole("textbox", { name });
const enter = (name: string, value: string) => fireEvent.change(input(name), { target: { value } });

describe("Done when", () => {
  it("creates an ordered list by keyboard, removing a row and keeping a test command optional", async () => {
    const feed = fake();
    const user = userEvent.setup();
    render(<NewTaskDialog feed={feed} onCreated={vi.fn()} onClose={vi.fn()} />);
    enter("What do you want done?", "CSV export");
    button("Add a result").focus();
    await user.keyboard("{Enter}");
    enter("Result 1", "Keep commas");
    screen.getByRole("combobox", { name: "Check 1" }).focus();
    await user.keyboard("{Enter}{Home}{Enter}");
    expect(input("Test command 1")).toBeTruthy();
    fireEvent.click(button("Add another result you expect"));
    enter("Result 2", "Exclude archives");
    input("Result 2").focus();
    await user.keyboard("{Alt>}{ArrowUp}{/Alt}");
    expect(input("Result 1")).toBe(document.activeElement);
    fireEvent.click(button("Add another result you expect"));
    fireEvent.click(button("Remove result 3"));
    fireEvent.click(button("Create task"));
    expect(feed.create).toHaveBeenCalledWith({
      title: "CSV export", brief: "CSV export", done_when: [
        { text: "Exclude archives", check: { kind: "review" }, source: "owner" },
        { text: "Keep commas", check: { kind: "command" }, source: "owner" },
      ],
    });
  });

  it("lets the owner pick the lead's model and effort once a lead is chosen", async () => {
    const feed = fake();
    render(<NewTaskDialog feed={feed} onCreated={vi.fn()} onClose={vi.fn()} />);
    enter("What do you want done?", "CSV export");
    expect(screen.queryByRole("combobox", { name: "Model of the lead" })).toBeNull();
    fireEvent.click(screen.getByRole("combobox", { name: "Lead" }));
    fireEvent.click(await screen.findByRole("option", { name: "Claude Code" }));
    fireEvent.click(screen.getByRole("combobox", { name: "Model of the lead" }));
    fireEvent.click(screen.getByRole("option", { name: /Opus \(latest\)/ }));
    fireEvent.click(screen.getByRole("radio", { name: "High" }));
    fireEvent.click(button("Create task"));
    expect(feed.create).toHaveBeenCalledWith({
      title: "CSV export", brief: "CSV export", coordinator: "claude-code", coordinator_provider_id: "claude-code", coordinator_model_id: "opus", coordinator_effort: "high",
    });
  });

  it("allows a blank list and enforces item, proof and character limits", () => {
    const row: Draft = { key: "1", text: "a".repeat(500), source: "owner", check: { kind: "review" } };
    expect(validList([])).toBe(true);
    expect(validList(Array(20).fill(row))).toBe(true);
    expect(validList(Array(21).fill(row))).toBe(false);
    expect(validList([{ ...row, text: row.text + "a" }])).toBe(false);
    expect(validList([{ ...row, text: " " }])).toBe(false);
    expect(validList([{ ...row, check: { kind: "evidence" } }])).toBe(true);
    expect(validList([{ ...row, check: { kind: "evidence", request_id: "evr_1" } }])).toBe(true);
  });

  it("saves the chosen proof kind for a new evidence result", () => {
    const feed = fake();
    render(<NewTaskDialog feed={feed} onCreated={vi.fn()} onClose={vi.fn()} />);
    enter("What do you want done?", "CSV export");
    fireEvent.click(button("Add a result"));
    enter("Result 1", "See the export");
    fireEvent.click(screen.getByRole("combobox", { name: "Check 1" }));
    fireEvent.click(screen.getByRole("option", { name: "Proof" }));
    const select = screen.getByRole("combobox", { name: "Proof kind for result 1" });
    expect(select.textContent).toContain("Picture");
    fireEvent.click(select);
    for (const name of ["Picture", "Video", "Text", "File", "Link"]) {
      expect(screen.getByRole("option", { name })).toBeTruthy();
    }
    fireEvent.click(screen.getByRole("option", { name: "Video" }));
    fireEvent.click(button("Create task"));
    expect(feed.create).toHaveBeenCalledWith(expect.objectContaining({
      done_when: [{ text: "See the export", source: "owner", check: { kind: "evidence", evidence_kind: "video" } }],
    }));
  });

  it("keeps a stored proof request and shows the kind of its request", () => {
    const feed = fake();
    const task = snapshot({
      state: "needs_input",
      decisions: [{ id: "d", action: "approve_plan", choices: ["approve", "cancel"] }],
      done_when: [{
        id: "dw_1", text: "Show the export dialog", source: "owner",
        check: { kind: "evidence", request_id: "evr_1" }, status: "open",
      }],
      evidence_requests: [{ id: "evr_1", kind: "video", description: "Export dialog", required: true, source: "owner" }],
    });
    render(card(task, feed));
    fireEvent.click(button("Edit list"));
    expect(screen.getByRole("combobox", { name: "Proof kind for result 1" }).textContent).toContain("Video");
    expect(screen.queryByRole("textbox", { name: "Proof request ID 1" })).toBeNull();
    fireEvent.click(button("Save list"));
    expect(feed.act).toHaveBeenCalledWith(task, {
      action: "set_done_when",
      done_when: [{ id: "dw_1", text: "Show the export dialog", source: "owner", check: { kind: "evidence", request_id: "evr_1" } }],
    });
  });

  it("tells the owner that a missing test command is checked by the reviewer", () => {
    render(<NewTaskDialog feed={fake()} onCreated={vi.fn()} onClose={vi.fn()} />);
    fireEvent.click(button("Add a result"));
    enter("Result 1", "Run the suite");
    fireEvent.click(screen.getByRole("combobox", { name: "Check 1" }));
    fireEvent.click(screen.getByRole("option", { name: "Test" }));
    expect(screen.getByText("Optional command. Without one, the reviewer checks it.")).toBeTruthy();
  });

  it("shows only the list on the chat card, and why a result is not met", () => {
    const list = items.map((i, n) => ({ ...i, status: n ? "open" as const : "not_met" as const, reason: n ? "waiting" : "Exit 1" }));
    render(card(snapshot({ state: "running", done_when: list, evidence_requests: [{ id: "evr_1", kind: "image", description: "The app", node_id: "w", required: true }] }), fake()));
    for (const item of list) expect(screen.getByText(item.text)).toBeTruthy();
    expect(screen.getByText("Exit 1", { exact: false })).toBeTruthy();
    for (const noise of ["From you", "Default", "waiting", "Proof", "Waiting", "Test"]) expect(screen.queryByText(noise)).toBeNull();
  });

  it("shows the cause first and opens only the findings and proof of the selected result", async () => {
    const user = userEvent.setup();
    const task = snapshot({
      done_when: [
        { ...items[0], status: "open", reason: "" },
        { ...items[1], reason: "Rejected for inadequate evidence, requests evd_one, evd_two and evd_three. The terminal was simulated." },
        items[2],
      ],
      findings: [
        { id: "first", done_when_id: "dw_2", title: "Terminal is clipped", kind: "missing", status: "open" },
        { id: "other", done_when_id: "dw_1", title: "Missing header", kind: "missing", status: "open" },
      ],
      evidence: [
        { id: "evd_one", kind: "text", title: "Terminal capture", status: "valid", excerpt: "Test capture" },
        { id: "evd_other", kind: "text", title: "Unrelated report", status: "valid", excerpt: "Other work" },
      ],
    });
    render(card(task));
    expect(screen.getByText("1 needs work · 1 awaiting your input · 1 pending")).toBeTruthy();
    const toggle = screen.getByRole("button", { name: /Exclude archives/ });
    expect(toggle.textContent).toContain("The terminal was simulated.");
    expect(toggle.textContent).not.toContain("evd_");
    expect(screen.queryByText("Terminal is clipped")).toBeNull();
    toggle.focus();
    await user.keyboard("{Enter}");
    const row = within(toggle.parentElement!);
    expect(row.getByText(/Insufficient proof \(3 proof items\)/)).toBeTruthy();
    expect(row.getByText("Terminal is clipped")).toBeTruthy();
    expect(row.getByText("Terminal capture")).toBeTruthy();
    expect(row.queryByText("Missing header")).toBeNull();
    expect(row.queryByText("Unrelated report")).toBeNull();
    expect(toggle.parentElement?.textContent).not.toContain("evd_");
    await user.keyboard("{Enter}");
    expect(row.queryByText("Terminal capture")).toBeNull();
  });

  it("edits a draft with provenance and approves the plan in chat", async () => {
    const feed = fake();
    const task = snapshot({
      state: "needs_input", done_when: items.map(i => ({ ...i, status: "open", reason: "" })),
      decisions: [{ id: "d", action: "approve_plan", choices: ["approve", "cancel"] }],
    });
    render(card(task, feed));
    for (const text of ["From you", "Drafted by Claude Code", "Default"]) expect(screen.getByText(text)).toBeTruthy();
    expect(button("View graph")).toBeTruthy();
    fireEvent.click(button("Edit list"));
    enter("Test command 1", "go test ./csv");
    fireEvent.click(button("Save list"));
    expect(feed.act).toHaveBeenCalledWith(task, { action: "set_done_when", done_when: [
      { id: "dw_1", text: "Keep commas", node_id: "csv", source: "owner", check: { kind: "command", command: "go test ./csv" } },
      expect.objectContaining({ id: "dw_2", source: "agent" }), expect.objectContaining({ id: "dw_3" }),
    ] });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    fireEvent.click(button("Start work"));
    expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "approve");
  });

  it("orders open results, shows the round and open bugs, and expands notes by keyboard", async () => {
    const user = userEvent.setup();
    render(panel(snapshot({
      review_round: 1, review_limit: 2,
      findings: [
        { id: "f", kind: "bug", title: "Empty tag crashes", file: "csv.go", line: 48, trigger: "Remove tags", status: "open" },
        { id: "g", kind: "bug", title: "Old bug", status: "fixed" },
        { id: "n", kind: "note", title: "Use a shorter name", status: "open" },
      ],
    })));
    screen.getByRole("tab", { name: "Steps" }).focus();
    await user.keyboard("{ArrowRight}");
    expect(screen.getByRole("tab", { name: "Done when" })).toBe(document.activeElement);
    for (const text of ["Review 1 of 2", "1 of 3 met", "Not met", "Needs you", "Met", "csv.go:48", "An archive remains", "Check the date", "exit 0"]) {
      expect(screen.getByText(text)).toBeTruthy();
    }
    expect(screen.getByText(/Remove tags/)).toBeTruthy();
    expect(screen.queryByText("Old bug")).toBeNull();
    expect(screen.getByText("Exclude archives").compareDocumentPosition(screen.getByText("Keep commas")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const summary = screen.getByRole("button", { name: /1 note/ });
    expect(screen.queryByText("Use a shorter name")).toBeNull();
    summary.focus();
    await user.keyboard("{Enter}");
    expect(screen.getByText("Use a shorter name")).toBeTruthy();
  });

  it("reloads after a conflict and retains typed text for the new revision", async () => {
    const feed = fake();
    vi.mocked(feed.act).mockRejectedValueOnce(new ApiError(409, "stale_revision", "Changed"));
    const view = render(panel(snapshot(), feed));
    fireEvent.click(screen.getByRole("tab", { name: "Done when" }));
    fireEvent.click(button("Add a result"));
    enter("Result 4", "Keep dates");
    fireEvent.click(button("Save list"));
    await waitFor(() => expect(feed.refresh).toHaveBeenCalled());
    const latest = snapshot({
      revision: 8,
      done_when: [...items, {
        id: "dw_4", text: "See the export", source: "owner",
        check: { kind: "evidence", request_id: "evr_9" }, status: "open",
      }],
      evidence_requests: [{ id: "evr_9", kind: "image", description: "Export dialog", required: true, source: "owner" }],
    });
    view.rerender(panel(latest, feed));
    expect(screen.getByDisplayValue("Keep dates")).toBeTruthy();
    expect(screen.getByText(/Proof: Picture/)).toBeTruthy();
    expect(screen.queryByText(/evr_9/)).toBeNull();
    fireEvent.click(button("Keep my edits"));
    fireEvent.click(button("Save list"));
    expect(feed.act).toHaveBeenLastCalledWith(latest, { action: "set_done_when", done_when: expect.arrayContaining([expect.objectContaining({ text: "Keep dates" })]) });
  });

  it.each([["Try again", "retry"], ["Accept as it is", "accept"], ["Take over", "take_over"], ["Cancel task", "cancel"]] as const)(
    "resolves the review with %s", async (label, id) => {
      const feed = fake();
      const task = snapshot({ state: "needs_input", decisions: [{
        id: "d", kind: "escalation", action: "review_not_converging", reason: "The repair made no change", candidate_ref: "c1",
        choices: ["retry", "accept", "take_over", "cancel"],
      }] });
      render(panel(task, feed));
      expect(screen.getByText("The repair made no change")).toBeTruthy();
      button(label).focus();
      await userEvent.setup().keyboard("{Enter}");
      expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], id);
    }
  );

  it("keeps the folder and the way back while the owner has the work", async () => {
    const feed = fake();
    const dir = "/p/.lana-worktrees/app/task-owner-1";
    const held = { state: "needs_input", candidate_worktree: dir, decisions: [{
      id: "d", kind: "owner_takeover", action: "owner_takeover", reason: "You are changing the files.", candidate_ref: "c1", choices: ["give_back", "cancel"],
    }] };
    const task = snapshot(held);
    const view = render(panel(task, feed));
    expect(screen.getByText("You took over this work")).toBeTruthy();
    expect(view.container.querySelector(".dw-folder")?.textContent).toBe(dir);
    expect(screen.getByRole("link", { name: "Open in Workbench" }).getAttribute("href")).toBe("#/workbench?dir=" + encodeURIComponent(dir));
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    fireEvent.click(button("Give back"));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "give_back"));
    view.unmount();
    render(panel(task, { ...feed, scope: { kind: "project", id: "app", device: "nixos" } }));
    expect(screen.queryByRole("link", { name: "Open in Workbench" })).toBeNull();
  });

  it("shows added, removed and changed results from a proposed list and sends reject", () => {
    const feed = fake();
    const task = snapshot({
      done_when: [
        { id: "dw_1", text: "All rows", source: "owner", check: { kind: "command", command: "go test ./export" }, status: "open" },
        { id: "dw_2", text: "Filtered rows", source: "agent", check: { kind: "review" }, status: "open" },
      ],
      decisions: [{
        id: "d", kind: "done_when_change",
        done_when: [
          { id: "dw_1", text: "All rows stay in one column", source: "agent", check: { kind: "command", command: "go test ./export" }, status: "open" },
          { id: "dw_3", text: "Only filtered rows", source: "agent", check: { kind: "owner" }, status: "open" },
        ],
      }],
    });
    render(card(task, feed));
    const section = screen.getByRole("region", { name: "Change the Done when list?" });
    expect(within(section).getByText("Added")).toBeTruthy();
    expect(within(section).getByText("Only filtered rows")).toBeTruthy();
    expect(within(section).getByText("Removed")).toBeTruthy();
    expect(within(section).getByText("Filtered rows")).toBeTruthy();
    expect(within(section).getByText("All rows")).toBeTruthy();
    expect(within(section).getByText("All rows stay in one column")).toBeTruthy();
    expect(button("Change the list")).toBeTruthy();
    fireEvent.click(button("Keep the list"));
    expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "reject");
  });

  it("says how many items an agent wants to add, and that the work goes on", () => {
    const old = { id: "dw_1", text: "All rows", source: "owner", check: { kind: "review" }, status: "open" };
    const task = snapshot({
      state: "running",
      done_when: [old],
      decisions: [{ id: "d", kind: "done_when_change", choices: ["accept", "reject"], done_when: [
        old,
        { text: "WhatsApp logo", source: "agent", check: { kind: "review" }, status: "open" },
        { text: "Real account name", source: "agent", check: { kind: "review" }, status: "open" },
      ] }],
    });
    const feed = fake();
    render(card(task, feed));
    const section = screen.getByRole("region", { name: "Add 2 items to Done when?" });
    expect(within(section).getByText("WhatsApp logo")).toBeTruthy();
    expect(within(section).getByText("Real account name")).toBeTruthy();
    expect(within(section).queryByText("All rows")).toBeNull();
    expect(within(section).getByText(/go on working while you decide/)).toBeTruthy();
    expect(button("Do not add")).toBeTruthy();
    fireEvent.click(button("Add to the list"));
    expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "accept");
  });

  it("shows the check labels when only the check of a result changed", () => {
    const task = snapshot({
      done_when: [{ id: "dw_1", text: "Screens match", source: "owner", check: { kind: "review" }, status: "open" }],
      decisions: [{
        id: "d", kind: "done_when_change",
        done_when: [{ id: "dw_1", text: "Screens match", source: "agent", check: { kind: "evidence", evidence_kind: "image" }, status: "open" }],
      }],
    });
    render(card(task, fake()));
    const section = screen.getByRole("region", { name: "Change the Done when list?" });
    expect(within(section).getByText("Review")).toBeTruthy();
    expect(within(section).getByText("Proof: Picture")).toBeTruthy();
  });

  it("keeps accepted results distinct from met results", () => {
    render(card(snapshot({ state: "running", done_when: [items[0], { ...items[1], status: "accepted" }] })));
    expect(screen.getByText("1 of 2 met")).toBeTruthy();
    const accepted = screen.getByText("Exclude archives");
    expect(within(accepted).getByText("Accepted by you")).toBeTruthy();
    expect(within(accepted).queryByText("Met")).toBeNull();
  });

  function ownerTask(choices = ["approve", "retry", "cancel"]) {
    return snapshot({
      state: "needs_input",
      done_when: [
        { id: "dw_1", text: "Exclude archives", source: "owner", check: { kind: "review" }, status: "needs_owner", reason: "An archive remains" },
        { id: "dw_2", text: "Keep commas", source: "owner", check: { kind: "review" }, status: "met", reason: "exit 0" },
        { id: "dw_3", text: "Confirm format", source: "owner", check: { kind: "owner" }, status: "needs_owner", reason: "Check the date" },
      ],
      decisions: [{
        id: "d", action: "done_when_owner", reason: "Confirm the remaining items.",
        open_item_ids: ["dw_1", "dw_3"], choices,
      }],
    });
  }

  it("lists the open results and offers confirm, try again and cancel", () => {
    render(card(ownerTask()));
    const section = screen.getByRole("region", { name: "Confirm these results" });
    expect(within(section).getByText("Confirm these results")).toBeTruthy();
    expect(within(section).getByText("Exclude archives")).toBeTruthy();
    expect(within(section).getByText("An archive remains")).toBeTruthy();
    expect(within(section).getByText("Confirm format")).toBeTruthy();
    expect(within(section).getByText("Check the date")).toBeTruthy();
    expect(within(section).queryByText("Keep commas")).toBeNull();
    for (const label of ["Confirm", "Try again", "Cancel task"]) {
      expect(within(section).getByRole("button", { name: label })).toBeTruthy();
    }
  });

  it("shows only the choices the server offers for done_when_owner", () => {
    render(card(ownerTask(["approve"])));
    const section = screen.getByRole("region", { name: "Confirm these results" });
    expect(within(section).getByRole("button", { name: "Confirm" })).toBeTruthy();
    expect(within(section).queryByRole("button", { name: "Try again" })).toBeNull();
    expect(within(section).queryByRole("button", { name: "Cancel task" })).toBeNull();
  });

  it.each([["Confirm", "approve"], ["Try again", "retry"], ["Cancel task", "cancel"]] as const)(
    "resolves done_when_owner with %s", (label, id) => {
      const feed = fake();
      const task = ownerTask();
      render(card(task, feed));
      const section = screen.getByRole("region", { name: "Confirm these results" });
      fireEvent.click(within(section).getByRole("button", { name: label }));
      expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], id);
    }
  );

  it("omits the tab and card section for old tasks and keeps step criteria", () => {
    const legacy = snapshot({ done_when: undefined, allowed_actions: [] });
    render(<>{card(legacy)}{panel(legacy)}</>);
    expect(screen.queryByText("Done when")).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    fireEvent.click(screen.getByRole("button", { name: /Export/ }));
    const done = screen.getByRole("region", { name: "Done when" });
    fireEvent.click(within(done).getByRole("button", { name: /^Done when/ }));
    expect(screen.getByText("Keep titles")).toBeTruthy();
  });
});
