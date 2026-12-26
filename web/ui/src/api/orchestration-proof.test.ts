import { afterEach, expect, it, vi } from "vitest";
import {
  createTask, evidenceURL, normalizeBoard, normalizeSettings, normalizeTask, patchOrchestrationSettings,
  previewBoard, runTaskAction, type EvidenceRequest, type TaskScope,
} from "./orchestration";

const scope: TaskScope = { kind: "workbench", spaceId: "notes", device: "My laptop" };
const path = "/v1/devices/My%20laptop/api/workbench/spaces/notes";
const requests: EvidenceRequest[] = [{ kind: "image", description: "Export dialog", required: true, source: "owner" }];
const task = normalizeTask({
  id: "csv", revision: 6, state: "done", allowed_actions: ["request_evidence"],
  evidence_requests: requests, evidence: [{
    id: "ev 1", title: "Export dialog", kind: "image", status: "valid", media_type: "image/png",
    url: "/v1/workbench/spaces/notes/tasks/csv/evidence/ev%201",
  }],
});

function replies(...values: unknown[]) {
  const mock = vi.fn();
  for (const value of values) mock.mockResolvedValueOnce(Response.json(value));
  vi.stubGlobal("fetch", mock);
  return (index: number) => {
    const [url, init] = mock.mock.calls[index]!;
    return { url, method: init.method, body: JSON.parse(init.body) };
  };
}

afterEach(() => vi.unstubAllGlobals());

it("uses the authority for scoped content and downloads, but never proxies a link", () => {
  const item = task.evidence![0]!;
  expect(evidenceURL(scope, task.id, item)).toBe(path + "/tasks/csv/evidence/ev%201");
  expect(evidenceURL({ kind: "project", id: "shop" }, task.id, item, true))
    .toBe("/v1/projects/shop/tasks/csv/evidence/ev%201?download=1");
  expect(evidenceURL(scope, task.id, { ...item, kind: "link", url: "https://example.org/pr" })).toBe("https://example.org/pr");
  expect(evidenceURL(scope, task.id, { ...item, kind: "link", url: "javascript:alert(1)" })).toBe("");
});

it("sends explicit requests on creation and a revision-bound action after Done", async () => {
  const sent = replies({ task }, { task: { ...task, state: "running", revision: 7, plan: { nodes: [{ id: "proof" }] } } });
  await createTask(scope, { title: "CSV", brief: "Export", source_session_id: "chat", evidence_requests: requests });
  expect(sent(0)).toMatchObject({ url: path + "/tasks", body: { evidence_requests: requests, source_session_id: "chat" } });
  const next = await runTaskAction(scope, task, { action: "request_evidence", evidence_requests: requests });
  expect(sent(1)).toMatchObject({ method: "POST", url: path + "/tasks/csv/actions", body: {
    action: "request_evidence", evidence_requests: requests, expected_revision: 6, command_id: expect.any(String),
  } });
  expect(next.plan.nodes[0]?.id).toBe("proof");
  expect(next.evidence).toEqual(task.evidence);
});

it("round trips defaults and can clear a stage independently of its board", async () => {
  const defaults = requests.map((r) => ({ ...r, source: "default" as const }));
  const board = normalizeBoard({ id: "product", evidence_requests: defaults, stages: [{ id: "work", evidence_requests: defaults }] });
  const settings = normalizeSettings({ revision: 4, evidence_requests: defaults });
  expect(board.stages[0]?.evidence_requests).toEqual(defaults);
  const sent = replies({}, { evidence_requests: defaults });
  await previewBoard({ kind: "project", id: "shop" }, board, {
    ...board, stages: [{ ...board.stages[0]!, evidence_requests: [] }],
  });
  expect(sent(0).body).toMatchObject({ evidence_requests: defaults, stages: [{ evidence_requests: [] }] });
  await patchOrchestrationSettings(scope, 4, { evidence_requests: settings.evidence_requests });
  expect(sent(1).body.evidence_requests).toEqual(defaults);
});
