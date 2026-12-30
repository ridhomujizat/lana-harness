import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { normalizeBoard, normalizeSettings, normalizeTask, type EvidenceRequest, type Task } from "../api/orchestration";
import { ProofField, proofTab, TaskProof } from "./task-proof";
import { TaskDetail, type TaskTab } from "./task-detail";
import { InlineTaskCard } from "./task-card";
import type { TaskFeed } from "./task-feed";
import { NewTaskDialog } from "./task-new";
import { BoardEditor } from "./board-editor";
import { settingsPatch } from "./task-settings";
import { DecisionCard } from "./task-parts";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));

const base = {
  id: "csv", revision: 4, title: "Export notes", state: "done", allowed_actions: ["request_evidence"],
  plan: { nodes: [{ id: "query", title: "Filtered query", assignee: "claude-code", state: "passed" },
    { id: "review", title: "Check export", assignee: "lana-rina", state: "passed" }] },
};
const shot = {
  id: "a", request_id: "screen", node_id: "query", attempt_id: "at1", candidate_ref: "9f2c1e",
  kind: "image", title: "Filter dialog", media_type: "image/png", size: 183551, status: "valid",
  origin: "agent", producer: "claude-code", created_at: "2026-12-26T04:10:00Z",
};
const requests = [{ id: "screen", node_id: "query", description: "screenshot of the export dialog", kind: "image", required: true }];
const evidence = [
  shot,
  { ...shot, id: "b", request_id: "", kind: "video", title: "Export flow", media_type: "video/mp4", status: "outdated" },
  { id: "c", node_id: "review", kind: "text", origin: "runtime", title: "Test output", excerpt: "61 passed", status: "valid" },
  { id: "d", node_id: "review", kind: "file", origin: "agent", producer: "lana-rina", title: "notes.csv", size: 411, status: "valid" },
  { id: "e", node_id: "review", kind: "link", origin: "owner", title: "Pull request", url: "https://example.org/pr", status: "valid" },
];
const task = normalizeTask({ ...base, evidence_requests: requests, evidence });
function feed(t: Task = task): TaskFeed {
  return {
    scope: { kind: "workbench", spaceId: "notes", device: "mac" }, status: "ready", stale: false,
    tasks: [t], events: [], error: "", refresh: vi.fn(), create: vi.fn(), act: vi.fn(), decide: vi.fn(),
  };
}
const button = (name: string) => screen.getByRole("button", { name });
const path = "/v1/devices/mac/api/workbench/spaces/notes/tasks/csv/evidence/";
beforeEach(() => window.localStorage.clear());
afterEach(() => vi.unstubAllGlobals());

it("stays absent without evidence fields or action support", () => {
  const old = normalizeTask({ id: "old", title: "Legacy task", state: "done" });
  render(<TaskDetail task={old} feed={feed(old)} tab="overview" onTab={vi.fn()} />);
  expect(screen.queryByText("Proof")).toBeNull();
  expect(screen.queryByText("Ask for more proof")).toBeNull();
});

it("starts collapsed and supports multiple descriptions of the same kind", () => {
  function Field() {
    const [items, setItems] = useState<EvidenceRequest[]>([]);
    return <ProofField value={items} onChange={setItems} />;
  }
  render(<Field />);
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.click(button("Proof"));
  expect(screen.getAllByRole("checkbox")).toHaveLength(5);
  fireEvent.click(screen.getByText("Screenshot or picture"));
  fireEvent.change(screen.getByLabelText("Screenshot description"), { target: { value: "Dialog" } });
  fireEvent.click(button("Add another"));
  expect(screen.getAllByLabelText("Screenshot description")).toHaveLength(2);
  fireEvent.click(button("Proof"));
  expect(screen.getByText("Screenshot")).toBeTruthy();
});

it("shows requested kinds in chat until a result arrives, omits outdated items, and prioritizes image/video", () => {
  const view = vi.fn();
  const card = (t: Task) => <InlineTaskCard task={t} feed={feed(t)} onViewGraph={vi.fn()} onViewProof={view} />;
  const { rerender } = render(card(normalizeTask({ ...base, state: "running", evidence_requests: requests })));
  expect(screen.getByText("Screenshot")).toBeTruthy();
  expect(screen.getByText("Waiting")).toBeTruthy();
  rerender(card({ ...task, state: "running" }));
  expect(screen.getByText("Filter dialog")).toBeTruthy();
  expect(screen.getByText("61 passed")).toBeTruthy();
  expect(screen.getByText("notes.csv")).toBeTruthy();
  expect(screen.queryByText("Export flow")).toBeNull();
  expect(screen.queryByText("Pull request")).toBeNull();

  const mixed = normalizeTask({
    ...base,
    evidence: [
      { id: "diff", node_id: "query", kind: "text", origin: "runtime", title: "Candidate diff",
        excerpt: "export.csv | 3 +++\n 1 file changed, 3 insertions(+)", status: "valid" },
      { id: "f1", node_id: "query", kind: "file", origin: "agent", producer: "claude-code", title: "out.csv", status: "valid" },
      { id: "t1", node_id: "query", kind: "text", origin: "runtime", title: "Test log", excerpt: "ok", status: "valid" },
      { ...shot, id: "v1", kind: "video", title: "Demo video", media_type: "video/mp4", status: "valid" },
      { ...shot, id: "i1", kind: "image", title: "Result shot", status: "valid" },
      { ...shot, id: "old", kind: "image", title: "Old shot", status: "outdated" },
    ],
  });
  rerender(card({ ...mixed, state: "running" }));
  const titles = [...document.querySelectorAll(".proof-chat .proof-title")].map((el) => el.textContent);
  expect(titles).toEqual(["Result shot", "Demo video", "Test log"]);
  expect(screen.queryByText("Old shot")).toBeNull();
  expect(screen.queryByText("Changes")).toBeNull();

  const overview = render(<TaskProof mode="overview" task={mixed} feed={feed(mixed)} />);
  expect(within(overview.container).getByText("5 items")).toBeTruthy();
  fireEvent.click(within(overview.container).getByRole("button", { name: /^Proof/ }));
  const overviewTitles = [...overview.container.querySelectorAll(".proof-title")].map((el) => el.textContent);
  expect(overviewTitles).toEqual(["Result shot", "Demo video", "Test log"]);
  expect(within(overview.container).queryByText("Old shot")).toBeNull();
  overview.unmount();

  fireEvent.click(button("View all proof"));
  expect(view).toHaveBeenCalledWith("csv");
  const hide = vi.fn();
  rerender(<InlineTaskCard task={task} feed={feed()} onViewGraph={vi.fn()} graphOpen proofOpen onHideGraph={hide} />);
  fireEvent.click(button("Hide proof"));
  expect(hide).toHaveBeenCalledOnce();
});

it("opens grouped proof from Overview with agent headings, excludes outdated from counts, and plays or seeks inline", () => {
  const withValidVideo = normalizeTask({
    ...base,
    evidence_requests: requests,
    evidence: [
      ...evidence,
      { ...shot, id: "v", request_id: "", kind: "video", title: "Live flow", media_type: "video/mp4", status: "valid" },
    ],
  });
  function Detail() {
    const [tab, setTab] = useState<TaskTab>("overview");
    return <TaskDetail task={withValidVideo} feed={feed(withValidVideo)} tab={tab} onTab={setTab} />;
  }
  const { container } = render(<Detail />);
  expect(proofTab(withValidVideo)[0]?.count).toBe(5);
  expect(screen.getByText("5 items")).toBeTruthy();
  fireEvent.click(button("View all"));
  expect(screen.getByRole("tab", { name: /Proof\s*5/ }).getAttribute("aria-selected")).toBe("true");

  const heads = [...container.querySelectorAll(".proof-group > .proof-head")];
  expect(heads[0]?.textContent).toContain("Filtered query");
  expect(heads[0]?.textContent).toContain("Claude Code");
  expect(heads[1]?.textContent).toContain("Check export");
  expect(heads[1]?.textContent).toContain("Rina");

  // Outdated video is collapsed under Earlier versions (1), not in the main list.
  expect(screen.queryByText("Outdated")).toBeNull();
  expect(button("Earlier versions (1)").getAttribute("aria-expanded")).toBe("false");
  expect(screen.getByText("Recorded by Lana")).toBeTruthy();
  expect(screen.getByText(/Provided by Rina/)).toBeTruthy();

  const video = screen.getByLabelText("Live flow") as HTMLVideoElement;
  expect(video.controls).toBe(true);
  expect(video.preload).toBe("metadata");
  expect(video.getAttribute("src")).toBe(path + "v");
  video.currentTime = 7;
  expect(video.currentTime).toBe(7);

  const link = screen.getByRole("link", { name: "Open Pull request" });
  expect(link.getAttribute("target")).toBe("_blank");
  expect(link.getAttribute("rel")).toContain("noopener");
  expect(screen.getByRole("link", { name: "Download notes.csv" }).getAttribute("href")).toBe(path + "d?download=1");
});

it("renders text proof with one header line above the box, and puts single-item text header in the step heading", () => {
  const singleStep = normalizeTask({
    ...base,
    plan: { nodes: [
      { id: "csv", title: "CSV format", assignee: "lana-rina", state: "passed" },
      { id: "review", title: "Check export", assignee: "claude-code", state: "passed" },
    ] },
    evidence: [
      { id: "t1", node_id: "csv", kind: "text", origin: "agent", producer: "lana-rina", title: "CSV preview",
        excerpt: "title,tags,date\nrow1\nrow2", status: "valid", created_at: "2026-12-26T04:10:00Z" },
      { id: "t2", node_id: "review", kind: "text", origin: "runtime", title: "Test output",
        excerpt: "61 passed", status: "valid", created_at: "2026-12-26T06:13:00Z" },
      { id: "f1", node_id: "review", kind: "file", origin: "agent", producer: "claude-code", title: "notes.csv", status: "valid" },
    ],
  });
  const { container } = render(<TaskProof mode="panel" task={singleStep} feed={feed(singleStep)} />);
  const groups = container.querySelectorAll(".proof-group");

  // Single-item text step: Show all sits in the step heading, no extra text header, no footer info.
  const firstHead = groups[0]!.querySelector(".proof-head")!;
  expect(firstHead.textContent).toContain("CSV format");
  expect(firstHead.textContent).toContain("Rina");
  expect(within(firstHead as HTMLElement).getByRole("button", { name: "Show all" })).toBeTruthy();
  expect(groups[0]!.querySelector(".proof-text-head")).toBeNull();
  expect(groups[0]!.querySelector(".is-text .proof-info")).toBeNull();

  // Multi-item step: one header line above the box with title, credit, Show all; no text under the box.
  const textItem = groups[1]!.querySelector(".proof-item.is-text")!;
  const textHead = textItem.querySelector(".proof-text-head")!;
  expect(textHead.textContent).toContain("Test output");
  expect(textHead.textContent).toContain("Recorded by Lana");
  expect(within(textHead as HTMLElement).getByRole("button", { name: "Show all" })).toBeTruthy();
  expect(textItem.firstElementChild).toBe(textHead);
  expect(textItem.querySelector(".proof-info")).toBeNull();
});

it("renders runtime Candidate diff as a compact Changes row with parsed stat and Changes viewer title", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("diff --git a/export.csv b/export.csv\n--- a/export.csv\n+++ b/export.csv\n@@ -1 +1 @@\n-old\n+new")));
  const diffTask = normalizeTask({
    ...base,
    plan: { nodes: [
      { id: "step1", title: "Export notes", assignee: "claude-code", state: "passed" },
      { id: "step2", title: "Review", assignee: "lana-rina", state: "passed" },
    ] },
    evidence: [
      {
        id: "d1", node_id: "step1", kind: "text", origin: "runtime", title: "Candidate diff", status: "valid",
        excerpt: " export.csv | 3 +++\n 1 file changed, 3 insertions(+)\n\ndiff --git a/export.csv b/export.csv",
      },
      {
        id: "d2", node_id: "step2", kind: "text", origin: "runtime", title: "Candidate diff", status: "valid",
        excerpt: "raw diff with no stat summary line",
      },
    ],
  });
  const { container } = render(<TaskProof mode="panel" task={diffTask} feed={feed(diffTask)} />);

  // Never rendered as a raw text box.
  expect(container.querySelector(".proof-code")).toBeNull();
  expect(screen.queryByText(/diff --git/)).toBeNull();
  expect(screen.queryByText("Candidate diff")).toBeNull();

  const rows = container.querySelectorAll(".proof-item.is-row.is-changes");
  expect(rows).toHaveLength(2);
  expect(rows[0]!.textContent).toContain("Changes");
  expect(rows[0]!.textContent).toContain("1 file changed, +3 -0");
  expect(rows[1]!.textContent).toBe("Changes");
  expect(rows[1]!.querySelector("small")).toBeNull();

  // Clicking opens the viewer with title "Changes".
  fireEvent.click(rows[0]!);
  const dialog = within(screen.getByRole("dialog", { name: "Changes" }));
  expect(dialog.getByText("Changes")).toBeTruthy();
  /* The diff reads as in the Changes tab, not as raw text. */
  expect(await dialog.findByText("export.csv")).toBeTruthy();
  expect(dialog.queryByText(/diff --git/)).toBeNull();
});

it("orders items inside a step as image, video, text, file, link, Changes last", () => {
  const unordered = normalizeTask({
    ...base,
    plan: { nodes: [{ id: "query", title: "Filtered query", assignee: "claude-code", state: "passed" }] },
    evidence: [
      { id: "ch", node_id: "query", kind: "text", origin: "runtime", title: "Candidate diff",
        excerpt: " 2 files changed, 10 insertions(+), 4 deletions(-)", status: "valid" },
      { id: "ln", node_id: "query", kind: "link", origin: "owner", title: "PR link", url: "https://example.org", status: "valid" },
      { id: "fl", node_id: "query", kind: "file", origin: "agent", producer: "claude-code", title: "report.csv", status: "valid" },
      { id: "tx", node_id: "query", kind: "text", origin: "runtime", title: "Test output", excerpt: "ok", status: "valid" },
      { id: "vd", node_id: "query", kind: "video", origin: "agent", producer: "claude-code", title: "Flow video", status: "valid" },
      { id: "im", node_id: "query", kind: "image", origin: "agent", producer: "claude-code", title: "Dialog shot", status: "valid" },
    ],
  });
  const { container } = render(<TaskProof mode="panel" task={unordered} feed={feed(unordered)} />);
  const items = [...container.querySelectorAll(".proof-grid > .proof-item")];
  const labels = items.map((el) => el.querySelector(".proof-title, b")?.textContent);
  expect(labels).toEqual(["Dialog shot", "Flow video", "Test output", "report.csv", "PR link", "Changes"]);
  expect(items[5]!.textContent).toContain("2 files changed, +10 -4");
});

it("collapses outdated items into Earlier versions per step and keeps steps with only outdated items visible", () => {
  const withOutdated = normalizeTask({
    ...base,
    evidence: [
      { ...shot, id: "o1", node_id: "query", title: "First shot", status: "outdated" },
      { ...shot, id: "o2", node_id: "query", kind: "text", origin: "runtime", title: "Candidate diff",
        excerpt: " 1 file changed, 2 insertions(+)", status: "outdated" },
      { id: "v1", node_id: "review", kind: "file", origin: "agent", producer: "lana-rina", title: "notes.csv", status: "valid" },
    ],
  });
  const { container } = render(<TaskProof mode="panel" task={withOutdated} feed={feed(withOutdated)} />);
  expect(proofTab(withOutdated)[0]?.count).toBe(1);

  // Step with only outdated items stays visible with its heading and closed Earlier versions (2) row.
  const groups = container.querySelectorAll(".proof-group");
  expect(groups).toHaveLength(2);
  expect(groups[0]!.querySelector(".proof-head")!.textContent).toContain("Filtered query");
  expect(groups[0]!.querySelector(".proof-grid")).toBeNull();

  const toggle = within(groups[0] as HTMLElement).getByRole("button", { name: "Earlier versions (2)" });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  expect(screen.queryByText("Outdated")).toBeNull();

  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  const earlierRows = groups[0]!.querySelectorAll(".proof-earlier-row");
  expect(earlierRows).toHaveLength(2);
  expect(earlierRows[0]!.textContent).toContain("First shot");
  expect(earlierRows[0]!.textContent).toContain("Outdated");
  expect(earlierRows[1]!.textContent).toContain("Changes");
  expect(earlierRows[1]!.textContent).toContain("1 file changed, +2 -0");
  expect(earlierRows[1]!.textContent).toContain("Outdated");

  // Opening an outdated row opens the viewer with the Outdated badge.
  fireEvent.click(earlierRows[0]!);
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText("Outdated")).toBeTruthy();
});

it("formats the requested proof line in plain words with counts and keeps Waiting for descriptions", () => {
  const reqTask = normalizeTask({
    ...base,
    evidence_requests: [
      { id: "r1", kind: "image", description: "dialog with filter on", required: true, source: "owner" },
      { id: "r2", kind: "image", description: "empty state", required: true, source: "owner" },
      { id: "r3", kind: "video", description: "full export recording", required: true, source: "owner" },
    ],
    evidence: [
      { ...shot, id: "a1", request_id: "r1", status: "valid" },
      { ...shot, id: "a2", request_id: "r2", status: "valid" },
    ],
  });
  const { rerender } = render(<TaskProof mode="panel" task={reqTask} feed={feed(reqTask)} />);
  expect(screen.getByText("You asked for 2 screenshots and a video.")).toBeTruthy();
  expect(screen.queryByText(/dialog with filter on/)).toBeNull();
  expect(screen.getByText("Waiting for: full export recording")).toBeTruthy();

  const pairTask = normalizeTask({
    ...base,
    evidence_requests: [
      { id: "r1", kind: "image", description: "dialog", required: true, source: "owner" },
      { id: "r2", kind: "video", description: "flow", required: true, source: "owner" },
    ],
    evidence: [],
  });
  rerender(<TaskProof mode="panel" task={pairTask} feed={feed(pairTask)} />);
  expect(screen.getByText("You asked for a screenshot and a video.")).toBeTruthy();

  const defaultTask = normalizeTask({
    ...base,
    evidence_requests: [{ id: "d1", kind: "file", description: "csv", required: true, source: "default" }],
    evidence: [],
  });
  rerender(<TaskProof mode="panel" task={defaultTask} feed={feed(defaultTask)} />);
  expect(screen.getByText("Requested proof: a file.")).toBeTruthy();
});

it("uses ZoomImage and navigates current items by keyboard and thumbnail", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("All tests passed")));
  render(<TaskProof mode="panel" task={task} feed={feed()} />);
  fireEvent.click(button("Open Filter dialog"));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("toolbar", { name: "Zoom" })).toBeTruthy();
  expect(dialog.getByText("Matches the current changes")).toBeTruthy();
  fireEvent.keyDown(document, { key: "ArrowRight" });
  expect(dialog.getByRole("status")).toBeTruthy();
  expect(await dialog.findByText("All tests passed")).toBeTruthy();
  fireEvent.click(dialog.getByRole("button", { name: "Proof 3 of 4" }));
  expect(dialog.getByText("notes.csv")).toBeTruthy();
  fireEvent.keyDown(document, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
});

it.each([404, 410])("handles a missing file or full text (%i)", async (status) => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status })));
  render(<TaskProof mode="step" task={task} feed={feed()} node="review" />);
  expect(screen.queryByText("Filter dialog")).toBeNull();
  fireEvent.click(button(status === 404 ? "Show all" : "Open notes.csv"));
  expect(await screen.findByText("This proof is no longer available.")).toBeTruthy();
});

it("shows broken media, waits again on an outdated capture and keeps waivers visible", () => {
  const t = normalizeTask({ ...base, evidence_requests: requests, evidence: [
    { ...shot, id: "v-img", node_id: "review", request_id: "", status: "valid" },
    { ...shot, id: "v-vid", node_id: "review", request_id: "", kind: "video", title: "Live flow", media_type: "video/mp4", status: "valid" },
    { ...shot, id: "old", request_id: "screen", status: "outdated" },
    { id: "w", title: "Log", kind: "text", status: "waived" },
  ] });
  const { container } = render(<TaskProof mode="panel" task={t} feed={feed(t)} />);
  fireEvent.error(container.querySelector(".proof-tile img")!);
  fireEvent.error(container.querySelector(".proof-tile video")!);
  expect(screen.getByText("Unavailable")).toBeTruthy();
  expect(screen.getByText(/cannot play/)).toBeTruthy();
  expect(screen.getByText("Waiting for: screenshot of the export dialog")).toBeTruthy();
  expect(screen.getByText(/Continued without it/)).toBeTruthy();
});

it.each([["Try again", "retry"], ["Continue without it", "waive"], ["Cancel task", "cancel"]])(
  "answers evidence_missing with %s", (label, response) => {
    const t = normalizeTask({ ...base, evidence, decisions: [{ id: "missing", kind: "evidence_missing",
      title: "The recording stopped", choices: ["retry", "waive", "cancel"], status: "pending" }] });
    const f = feed(t);
    const decision = t.decisions[0]!;
    render(<DecisionCard task={t} feed={f} decision={decision} />);
    expect(button("Open Filter dialog")).toBeTruthy();
    fireEvent.click(button(label!));
    expect(f.decide).toHaveBeenCalledWith(t, decision, response, "");
  }
);

it("says how a stopped step can go on, and asks for the change", () => {
  const t = normalizeTask({ ...base, decisions: [{ id: "s", kind: "step_stopped", action: "step_stopped", node_id: "design",
    reason: "You stopped this step: Design. Nothing runs until you choose.", choices: ["retry", "reject", "cancel"], status: "pending" }] });
  const f = feed(t);
  render(<DecisionCard task={t} feed={f} decision={t.decisions[0]!} />);
  expect(screen.getByText("This step is stopped")).toBeTruthy();
  expect(screen.getByText(/Nothing runs until you choose/)).toBeTruthy();
  expect(button("Continue")).toBeTruthy();
  fireEvent.click(button("Change something"));
  expect(f.decide).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("What should change?"), { target: { value: "Collapse the sidebar" } });
  expect(screen.queryByRole("button", { name: /Approve|Continue|Cancel/ })).toBeNull();
  fireEvent.click(button("Send changes"));
  expect(f.decide).toHaveBeenCalledWith(t, t.decisions[0], "reject", "Collapse the sidebar");
});

it("shows only the proof of the step that a question is about", () => {
  const t = normalizeTask({ ...base,
    evidence_requests: [{ id: "later", kind: "image", description: "the running app", node_id: "later-step" }],
    evidence: evidence.map((e) => ({ ...e, node_id: "design" })),
    decisions: [{ id: "g", kind: "gate_approval", action: "approve_gate", node_id: "design", choices: ["approve", "reject"], status: "pending" }] });
  const f = feed(t);
  render(<DecisionCard task={t} feed={f} decision={t.decisions[0]!} />);
  expect(button("Open Filter dialog")).toBeTruthy();
  expect(screen.queryByText(/the running app/)).toBeNull();
  // Asking for changes asks which ones, before the step starts again.
  fireEvent.click(button("Request changes"));
  expect(f.decide).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("What should change?"), { target: { value: "Green, not blue" } });
  expect(screen.queryByRole("button", { name: /Approve|Continue|Cancel/ })).toBeNull();
  fireEvent.click(button("Send changes"));
  expect(f.decide).toHaveBeenCalledWith(t, t.decisions[0], "reject", "Green, not blue");
});

it("requests more proof after Done and keeps the description on a failed submission", async () => {
  const f = feed();
  vi.mocked(f.act).mockRejectedValueOnce(new Error("Offline")).mockResolvedValue(task);
  render(<TaskProof mode="panel" task={task} feed={f} />);
  fireEvent.click(button("Ask for more proof"));
  fireEvent.click(screen.getByText("Screenshot or picture"));
  fireEvent.change(screen.getByLabelText("Screenshot description"), { target: { value: "Show the filters" } });
  fireEvent.click(button("Request proof"));
  expect(await screen.findByText(/Could not reach the daemon/)).toBeTruthy();
  fireEvent.click(button("Request proof"));
  await waitFor(() => expect(button("Ask for more proof")).toBeTruthy());
  expect(f.act).toHaveBeenLastCalledWith(task, { action: "request_evidence", evidence_requests: [
    { kind: "image", required: true, source: "owner", description: "Show the filters" },
  ] });
});

it("creates an explicit task request only when selected", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ choices: [] })));
  const f = feed();
  vi.mocked(f.create).mockResolvedValue(task);
  const created = vi.fn();
  render(<NewTaskDialog feed={f} onClose={vi.fn()} onCreated={created} />);
  fireEvent.change(screen.getByPlaceholderText(/Describe the result/), { target: { value: "Export notes" } });
  fireEvent.click(button("Proof"));
  fireEvent.click(screen.getByText("Video"));
  fireEvent.change(screen.getByLabelText("Video description"), { target: { value: "Export from start to end" } });
  fireEvent.click(button("Create task"));
  await waitFor(() => expect(created).toHaveBeenCalledWith(task));
  expect(f.create).toHaveBeenCalledWith(expect.objectContaining({
    evidence_requests: [{ kind: "video", description: "Export from start to end", required: true, source: "owner" }],
  }));
});

it("keeps board and stage defaults distinct, and only patches edited task defaults", () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ choices: [] })));
  const board = normalizeBoard({ id: "b", name: "Product", stages: [{ id: "work", name: "Work", evidence_requests: requests }] });
  render(<BoardEditor scope={{ kind: "project", id: "shop" }} board={board} onBack={vi.fn()} onApplied={vi.fn()} />);
  expect(button("Stage proof").textContent).toContain("Screenshot");
  expect(button("Board proof").textContent).toContain("Optional");
  fireEvent.click(button("Stage proof"));
  fireEvent.click(screen.getByText("Screenshot or picture"));
  expect(button("Stage proof").textContent).toContain("Optional");
  const before = normalizeSettings({ evidence_requests: requests });
  expect(settingsPatch(before, before)).toEqual({});
  expect(settingsPatch(before, { ...before, evidence_requests: [] })).toEqual({ evidence_requests: [] });
});

it("opens the file and displays PDF failure using the existing preview", async () => {
  const mock = vi.fn().mockResolvedValueOnce(new Response("n")).mockResolvedValueOnce(new Response(null, { status: 410 }));
  vi.stubGlobal("fetch", mock);
  const t = normalizeTask({ ...base, evidence: [evidence[3], {
    id: "pdf", title: "Report.pdf", kind: "file", media_type: "application/pdf", size: 1234, status: "valid",
  }] });
  render(<TaskProof mode="panel" task={t} feed={feed(t)} />);
  fireEvent.click(button("Open notes.csv"));
  const dialog = within(screen.getByRole("dialog"));
  expect((await dialog.findByRole("link", { name: "Open notes.csv" })).getAttribute("href")).toBe(path + "d");
  fireEvent.click(button("Next proof"));
  expect(await dialog.findByText(/HTTP 410/)).toBeTruthy();
});

describe("failure decision proof", () => {
  const nodes = [
    { id: "design", title: "Design", assignee: "claude-code", state: "passed" },
    { id: "work", title: "Work", assignee: "claude-code", state: "failed" },
  ];
  const designShot = { ...shot, id: "design-shot", node_id: "design", title: "Design shot", status: "valid" };
  const workShot = { ...shot, id: "work-shot", node_id: "work", title: "Work shot", status: "valid" };

  it("shows only the failed step's own proof", () => {
    const t = normalizeTask({
      ...base,
      plan: { nodes },
      evidence: [designShot, workShot],
      decisions: [
        {
          id: "f1",
          kind: "escalation",
          node_id: "work",
          title: "A step failed again",
          reason: "It failed again",
          choices: ["retry", "cancel"],
          status: "pending",
        },
      ],
    });
    render(<DecisionCard task={t} feed={feed(t)} decision={t.decisions[0]!} />);
    expect(button("Open Work shot")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Open Design shot" })).toBeNull();
  });

  it("shows no proof when the failed step has none", () => {
    const t = normalizeTask({
      ...base,
      plan: { nodes },
      evidence: [designShot],
      decisions: [
        {
          id: "f2",
          action: "resolve_failure",
          node_id: "work",
          title: "A step failed again",
          reason: "It failed again",
          choices: ["retry", "cancel"],
          status: "pending",
        },
      ],
    });
    render(<DecisionCard task={t} feed={feed(t)} decision={t.decisions[0]!} />);
    expect(screen.queryByRole("button", { name: "Open Design shot" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Proof" })).toBeNull();
    expect(document.querySelector(".proof-decision")).toBeNull();
  });

  it("keeps the whole-task fallback for a result decision", () => {
    const t = normalizeTask({
      ...base,
      plan: { nodes },
      evidence: [designShot],
      decisions: [
        {
          id: "r1",
          kind: "result_approval",
          action: "result_approval",
          node_id: "work",
          title: "Approve the result",
          reason: "Ready",
          choices: ["approve", "reject"],
          status: "pending",
        },
      ],
    });
    render(<DecisionCard task={t} feed={feed(t)} decision={t.decisions[0]!} />);
    expect(button("Open Design shot")).toBeTruthy();
  });
});
