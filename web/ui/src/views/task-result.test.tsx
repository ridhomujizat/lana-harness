import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  openDesktopFile: vi.fn(),
}));
vi.mock("../api/workbench-git", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-git")>()),
  readPlainFile: vi.fn(),
}));

import { normalizeTask } from "../api/orchestration";
import { openDesktopFile } from "../api/workbench";
import { readPlainFile } from "../api/workbench-git";
import { InlineTaskCard } from "./task-card";
import { TaskDetail } from "./task-detail";
import type { TaskFeed } from "./task-feed";
import { DecisionCard } from "./task-parts";
import { mainFile, resultFolder } from "./task-result";

const done = (over: Record<string, unknown> = {}) =>
  normalizeTask({
    id: "t1", key: "TD-2", title: "Dashboard", state: "done", revision: 3, workspace: "/p/app",
    candidate_worktree: "/p/.lana/app/t1", candidate_branch: "lana/t1", candidate_ref: "abc",
    changed_files: ["widgets/index.html", "index.html", "shared/theme.css"],
    allowed_actions: ["reopen", "use_result"], plan: { nodes: [] }, ...over,
  });

function feedOf(device?: string): TaskFeed {
  return {
    scope: { kind: "project", id: "p", ...(device ? { device } : {}) },
    status: "ready", error: "", stale: false, tasks: [], events: [],
    refresh: vi.fn(), create: vi.fn(), act: vi.fn((t) => Promise.resolve(t)), decide: vi.fn((t) => Promise.resolve(t)),
  };
}

beforeEach(() => {
  window.localStorage.clear();
  vi.mocked(openDesktopFile).mockReset().mockResolvedValue(undefined);
  vi.mocked(readPlainFile).mockReset();
});

describe("the main file of a result", () => {
  it("prefers the top page, then a document, and nothing for plain code", () => {
    expect(mainFile(["a/index.html", "index.html", "z.pdf"])).toBe("index.html");
    expect(mainFile(["README.md", "report.pdf"])).toBe("report.pdf");
    expect(mainFile(["docs/a.png", "notes.md"])).toBe("docs/a.png");
    expect(mainFile(["main.go", "README.md", "logo.png"])).toBe("");
    expect(mainFile([])).toBe("");
  });
});

describe("a finished task", () => {
  it("opens the page from the project and can take it out again", async () => {
    const feed = feedOf();
    const task = done({ result_place: "project", allowed_actions: ["reopen", "undo_result"] });
    expect(resultFolder(task)).toBe("/p/app");
    render(<TaskDetail feed={feed} task={task} tab="overview" onTab={vi.fn()} />);
    expect(screen.getByText("Added to your project")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Use this result" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(openDesktopFile).toHaveBeenCalledWith("/p/app/index.html", "open");
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(task, { action: "undo_result" }));
  });

  it("offers a result that is not in the project yet, also in the chat card", async () => {
    const feed = feedOf();
    render(<InlineTaskCard feed={feed} task={done()} onViewGraph={vi.fn()} />);
    expect(screen.getByText("Result is ready")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(openDesktopFile).toHaveBeenCalledWith("/p/.lana/app/t1/index.html", "open");
    fireEvent.click(screen.getByRole("button", { name: "Use this result" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(expect.anything(), { action: "use_result" }));
  });

  it("shows no result block when nothing changed", () => {
    render(<InlineTaskCard feed={feedOf()} task={done({ changed_files: [], allowed_actions: ["reopen"] })} onViewGraph={vi.fn()} />);
    expect(screen.queryByRole("region", { name: "Result" })).toBeNull();
  });

  it("shows the files in the task when this laptop cannot open them", async () => {
    vi.mocked(openDesktopFile).mockRejectedValue(new Error("macOS only"));
    const onTab = vi.fn();
    const { rerender } = render(<TaskDetail feed={feedOf()} task={done()} tab="overview" onTab={onTab} />);
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    await waitFor(() => expect(onTab).toHaveBeenCalledWith("files"));
    vi.mocked(openDesktopFile).mockClear();
    onTab.mockClear();
    rerender(<TaskDetail feed={feedOf("nixos")} task={done()} tab="overview" onTab={onTab} />);
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(onTab).toHaveBeenCalledWith("files");
    expect(openDesktopFile).not.toHaveBeenCalled();
  });
});

describe("the Files tab", () => {
  it("lists the files and shows one, from where the result is", async () => {
    vi.mocked(readPlainFile).mockResolvedValue({ path: "x", kind: "text", size: 9, lines: 1, language: "css", text: "body {}" });
    render(<TaskDetail feed={feedOf("nixos")} task={done()} tab="files" onTab={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /theme\.css/ }));
    await waitFor(() => expect(readPlainFile).toHaveBeenCalledWith("/p/.lana/app/t1/shared/theme.css", "nixos"));
    fireEvent.click(screen.getByRole("button", { name: "All files" }));
    expect(screen.getByRole("button", { name: /theme\.css/ })).toBeTruthy();
  });

  it("groups the files by repository", () => {
    const task = done({
      changed_files: ["api/main.go", "web/src/a.ts", "PLAN.md"],
      result_repos: [
        { repo: "api", branch: "staging", files: ["main.go"] },
        { repo: "web", branch: "main", files: ["src/a.ts"] },
        { repo: "", files: ["PLAN.md"] },
      ],
    });
    render(<TaskDetail feed={feedOf()} task={task} tab="files" onTab={vi.fn()} />);
    expect(screen.getByRole("region", { name: "api" }).textContent).toContain("staging · 1");
    expect(screen.getByRole("region", { name: "web" }).textContent).toContain("a.ts");
    expect(screen.getByRole("heading", { name: "Project folder" })).toBeTruthy();
  });
});

describe("a result that needs the owner", () => {
  const waiting = (over: Record<string, unknown>) =>
    done({
      state: "needs_input", allowed_actions: ["cancel"],
      decisions: [{ id: "d1", kind: "result_approval", action: "use_result", reason: "It goes into the branch main on this laptop. Nothing is pushed.", choices: ["approve", "reject", "keep"], status: "pending", ...over }],
    });

  it("asks what should change before it sends the work back", async () => {
    const feed = feedOf();
    const task = waiting({});
    render(<DecisionCard feed={feed} task={task} decision={task.decisions[0]!} />);
    expect(screen.getByRole("heading", { name: "Result is ready" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Not now" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Ask for changes" }));
    expect(feed.decide).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("What should change?"), { target: { value: "Make it blue" } });
    fireEvent.click(screen.getByRole("button", { name: "Send changes" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "reject", "Make it blue"));
  });

  it("asks before a push, and shows where the result went", async () => {
    const feed = feedOf();
    const task = waiting({ kind: "push_approval", action: "push_result", reason: "Lana pushes it to github.com/me/app as its own branch lana/td-2-dashboard.", choices: ["approve", "keep"] });
    const { unmount } = render(<DecisionCard feed={feed} task={task} decision={task.decisions[0]!} />);
    expect(screen.getByRole("heading", { name: "Push the result?" })).toBeTruthy();
    expect(screen.getByText(/lana\/td-2-dashboard/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Not now" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Push" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "approve", ""));
    unmount();

    const branch = { remote: "origin", branch: "lana/td-2-dashboard", candidate_ref: "abc" };
    const pushed = done({ pushed: [{ ...branch, url: "https://github.com/me/app/pull/7", pull_request: true }] });
    const view = render(<InlineTaskCard feed={feed} task={pushed} onViewGraph={vi.fn()} />);
    expect(screen.getByText("Result is pushed")).toBeTruthy();
    expect(screen.getByText(/Pushed to origin\/lana\/td-2-dashboard/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Pull request" }).getAttribute("href")).toBe("https://github.com/me/app/pull/7");
    expect(screen.queryByRole("button", { name: "Push" })).toBeNull();
    view.unmount();

    const later = done({ allowed_actions: ["reopen", "use_result", "push_result"], pushed: [{ ...branch, candidate_ref: "old", url: "javascript:alert(1)" }] });
    render(<InlineTaskCard feed={feed} task={later} onViewGraph={vi.fn()} />);
    expect(screen.getByText(/An earlier result is pushed to/)).toBeTruthy();
    expect(screen.queryByRole("link")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Push" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(later, { action: "push_result" }));
  });

  it("asks what should change in the plan", async () => {
    const feed = feedOf();
    const task = waiting({ kind: "plan_approval", action: "approve_plan", choices: ["approve", "revise_plan", "cancel"] });
    render(<DecisionCard feed={feed} task={task} decision={task.decisions[0]!} />);
    fireEvent.click(screen.getByRole("button", { name: "Change the plan" }));
    expect(feed.decide).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("What should change?"), { target: { value: "Add an icon" } });
    fireEvent.click(screen.getByRole("button", { name: "Send changes" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledWith(task, task.decisions[0], "revise_plan", "Add an icon"));
  });

  it("asks above the Done when list", () => {
    const listed = { ...waiting({}), done_when: done({ done_when: [{ id: "a", text: "Tests pass", check: { kind: "command", command: "npm test" } }] }).done_when };
    const { container } = render(<TaskDetail feed={feedOf()} task={listed} tab="overview" onTab={vi.fn()} />);
    fireEvent.click(within(screen.getByRole("region", { name: "Done when" })).getByRole("button", { name: /^Done when/ }));
    const text = container.textContent ?? "";
    expect(text).toContain("Tests pass");
    expect(text.indexOf("Use this result")).toBeLessThan(text.indexOf("Tests pass"));
  });

  it("names the owner's unsaved changes", () => {
    const task = waiting({ kind: "git_integration", action: "save_owner_changes", reason: "The result changes files that you also changed: a.txt.", choices: ["save", "keep"] });
    render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    expect(screen.getByRole("heading", { name: "You have unsaved changes" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Save mine and add the result" })).toBeTruthy();
  });

  it("folds a 95,000-character one-line reason and opens it again", () => {
    const long = "a".repeat(95000);
    const task = waiting({ reason: long });
    const { container } = render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    const folded = container.querySelector(".is-folded");
    expect(folded?.textContent).toHaveLength(95000);
    fireEvent.click(screen.getByRole("button", { name: /^Show all 95,000 characters$/ }));
    expect(container.querySelector(".is-folded")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show less" }));
    expect(container.querySelector(".is-folded")?.textContent).toHaveLength(95000);
  });

  it("shows no fold button for a short reason", () => {
    const task = waiting({});
    const { container } = render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    expect(container.querySelector(".is-folded")).toBeNull();
    expect(screen.queryByRole("button", { name: /^Show all/ })).toBeNull();
  });
});
it("audit: show external terms on approval card",()=>{
  const reason="Approve this plan. These steps act outside the project, and your approval allows them: Publish the campaign to destination B";
  const task=done({state:"needs_input",allowed_actions:["cancel"],decisions:[{id:"d",kind:"plan_approval",action:"approve_plan",reason,choices:["approve","revise_plan","cancel"],status:"pending"}],plan:{nodes:[{id:"a",title:"Release",kind:"work",assignee:"worker",state:"pending",side_effect_risk:true}]}});
  expect(task.decisions[0]!.reason).toContain("destination B");
  const {container}=render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
  expect(container.textContent).toContain("destination B");
});

/* An approval counts for every word that the server sent, so each card that can
   approve shows them all and in the same words. */
describe("what leaves the project", () => {
  const long = "Send the mail. ".repeat(200) + "destination B";
  const plan = (reason: string, over: Record<string, unknown> = {}) => done({
    state: "needs_input", allowed_actions: ["cancel"], done_when: [{ id: "w", text: "It is out", source: "owner", status: "open", check: { kind: "agent" } }],
    decisions: [{ id: "d", kind: "plan_approval", action: "approve_plan", reason, choices: ["approve", "revise_plan", "cancel"], status: "pending" }],
    plan: { nodes: [{ id: "a", title: "Release", kind: "work", assignee: "worker", state: "pending", side_effect_risk: true }] }, ...over,
  });
  const named = "Ask first policy requires plan approval before dispatching workers. These steps act outside the project, and your approval allows them: \"Release\": ";

  it("stands above the button of the chat card", () => {
    const { container } = render(<InlineTaskCard feed={feedOf()} task={plan(named + "publish to destination B")} onViewGraph={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Start work" })).toBeTruthy();
    expect(container.textContent).toContain("your approval allows them: \"Release\": publish to destination B");
    expect(container.textContent).not.toContain("Ask first policy");
  });
  it("opens to the last word", () => {
    const task = plan(named + long);
    const { container } = render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    expect(container.querySelector(".is-folded")?.textContent).toContain("destination B");
    fireEvent.click(screen.getByRole("button", { name: /^Show all [\d,]+ characters$/ }));
    expect(container.querySelector(".is-folded")).toBeNull();
    expect(screen.getByRole("button", { name: "Show less" }).getAttribute("aria-expanded")).toBe("true");
  });
  it.each(["publish_approval", "reconcile_uncertain", "plan_change"])("is never put in other words: %s", (kind) => {
    /* These words match a rule that shortens the reasons of the scheduler. */
    const reason = "This step acts outside the project. Say that the policy requires plan approval and mail destination B (evr_1)";
    const task = plan("", { decisions: [{ id: "d", kind, reason, choices: ["approve", "cancel"], status: "pending", node_id: "a" }] });
    const { container } = render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    expect(container.textContent).toContain(reason);
  });
  it("leaves a plan without such a step as it was", () => {
    const task = plan("Ask first policy requires plan approval before dispatching workers");
    const { container } = render(<DecisionCard feed={feedOf()} task={task} decision={task.decisions[0]!} />);
    expect(container.querySelector(".tk-decision-text")).toBeNull();
  });
});
