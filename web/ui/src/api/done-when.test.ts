import { afterEach, expect, it, vi } from "vitest";
import { createTask, normalizeTask, runTaskAction } from "./orchestration";
import type { DoneInput } from "./done-when";

const scope = { kind: "workbench", spaceId: "notes" } as const;
const result: DoneInput = { text: "Export only filtered rows", source: "owner", check: { kind: "review" } };
const reply = { id: "task_csv", revision: 9, plan: { revision: 3 }, done_when: [{ ...result, id: "dw_1", status: "open" }] };

afterEach(() => { vi.unstubAllGlobals(); });

it("sends the owner list on conversion and binds replacements to the task revision", async () => {
  const fetch = vi.fn(async (_path: string, _init: RequestInit) => Response.json(reply));
  vi.stubGlobal("fetch", fetch);
  const task = await createTask(scope, {
    source_session_id: "s", title: "CSV", brief: "Export rows", done_when: [result],
  });
  const replacement = [{ ...result, id: "dw_1", text: "Exclude archived rows" }];
  await runTaskAction(scope, task, { action: "set_done_when", done_when: replacement });
  const calls = fetch.mock.calls.map(([path, init]) => ({ path, body: JSON.parse(String(init.body)) }));
  expect(calls[0]?.path).toMatch(/\/tasks$/);
  expect(calls[0]?.body).toMatchObject({ source_session_id: "s", done_when: [result] });
  expect(calls[1]?.path).toMatch(/\/tasks\/task_csv\/actions$/);
  expect(calls[1]?.body).toEqual({
    action: "set_done_when", expected_revision: 9, command_id: expect.any(String), done_when: replacement,
  });
  expect(calls[1]?.body.command_id).not.toEqual(calls[0]?.body.command_id);
});

it("keeps absent review fields absent", () => {
  const task = normalizeTask({ id: "task_csv", done_when: null, findings: null });
  expect(task.done_when).toBeUndefined();
  expect(task.findings).toBeUndefined();
  expect(task.review_round).toBeUndefined();
  expect(task.review_limit).toBeUndefined();
});
