import { describe, expect, it } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { doneWhenBody, doneWhenOf, normalizeBoard, normalizeSettings } from "../api/orchestration";
import type { DoneWhenItem } from "../api/orchestration";
import { DONE_WHEN_MAX, StageDoneWhen } from "./stage-done-when";
import { settingsPatch } from "./task-settings";

function Harness({ start = [], seen }: { start?: DoneWhenItem[]; seen?: (items: DoneWhenItem[]) => void }) {
  const [items, setItems] = useState(start);
  return (
    <StageDoneWhen
      items={items}
      onChange={(next) => {
        setItems(next);
        seen?.(next);
      }}
    />
  );
}

const item = (id: string, text: string, over: Partial<DoneWhenItem> = {}): DoneWhenItem => ({
  id,
  text,
  kind: "review",
  command: "",
  extra: {},
  ...over,
});

const texts = () => screen.getAllByRole("textbox", { name: /^Result \d+$/ }).map((el) => (el as HTMLInputElement).value);

describe("StageDoneWhen", () => {
  it("adds an item, gives it a Test with a command and keeps the keyboard on it", async () => {
    let last: DoneWhenItem[] = [];
    render(<Harness seen={(items) => (last = items)} />);
    fireEvent.click(screen.getByRole("button", { name: "Add a result you expect" }));
    const input = screen.getByRole("textbox", { name: "Result 1" }) as HTMLInputElement;
    expect(document.activeElement).toBe(input);
    expect(input.maxLength).toBe(500);
    fireEvent.change(input, { target: { value: "A comma stays in one column" } });

    fireEvent.click(screen.getByRole("combobox", { name: "Check for result 1" }));
    for (const name of ["Test", "Proof", "Review", "You"]) expect(screen.getByRole("option", { name })).toBeTruthy();
    fireEvent.click(screen.getByRole("option", { name: "Test" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Test command for result 1" }), { target: { value: "go test ./export" } });

    expect(last).toEqual([{ id: "dw_1", text: "A comma stays in one column", kind: "command", command: "go test ./export", extra: {} }]);
    expect(screen.getByRole("button", { name: "Add another result you expect" })).toBeTruthy();
  });

  it("saves the chosen proof kind with a proof result", () => {
    let last: DoneWhenItem[] = [];
    render(<Harness seen={(items) => (last = items)} />);
    fireEvent.click(screen.getByRole("button", { name: "Add a result you expect" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Result 1" }), { target: { value: "Screens match the design" } });
    fireEvent.click(screen.getByRole("combobox", { name: "Check for result 1" }));
    fireEvent.click(screen.getByRole("option", { name: "Proof" }));
    expect(last[0]?.evidence_kind).toBe("image");
    const select = screen.getByRole("combobox", { name: "Proof kind for result 1" });
    expect(select.textContent).toContain("Picture");
    fireEvent.click(select);
    for (const name of ["Picture", "Video", "Text", "File", "Link"]) {
      expect(screen.getByRole("option", { name })).toBeTruthy();
    }
    fireEvent.click(screen.getByRole("option", { name: "Video" }));
    expect(last[0]).toEqual({
      id: "dw_1", text: "Screens match the design", kind: "evidence",
      command: "", evidence_kind: "video", extra: {},
    });
  });

  it("shows no proof kind select when a proof names a stored request", () => {
    const stored = item("a", "Screens match the design", {
      kind: "evidence",
      extra: { check: { kind: "evidence", request_id: "evr_1" } },
    });
    render(<Harness start={[stored]} />);
    expect(screen.queryByRole("combobox", { name: /Proof kind for result/ })).toBeNull();
    expect(doneWhenBody([stored], [])?.[0]?.check).toEqual({ kind: "evidence", request_id: "evr_1" });
  });

  it("tells the owner that a missing test command is checked by the reviewer", () => {
    render(<Harness start={[item("a", "Tests pass", { kind: "command" })]} />);
    expect(screen.getByText("Optional command. Without one, the reviewer checks it.")).toBeTruthy();
  });

  it("moves and removes items with the move buttons and labelled controls", () => {
    render(<Harness start={[item("a", "First"), item("b", "Second"), item("c", "Third")]} />);
    const up = screen.getByRole("button", { name: "Move result 1 up" }) as HTMLButtonElement;
    expect(up.disabled).toBe(true);
    expect(up.getAttribute("data-tip")).toBe("Move up");
    expect(up.getAttribute("title")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Move result 1 down" }));
    expect(texts()).toEqual(["Second", "First", "Third"]);
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Move result 2 down" }));

    fireEvent.click(screen.getByRole("button", { name: "Move result 3 up" }));
    expect(texts()).toEqual(["Second", "Third", "First"]);

    fireEvent.click(screen.getByRole("button", { name: "Remove result 1" }));
    expect(texts()).toEqual(["Third", "First"]);
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Result 1" }));
  });

  it("stops at twenty items", () => {
    const many = Array.from({ length: DONE_WHEN_MAX - 1 }, (_, i) => item("dw_" + (i + 1), "Item " + (i + 1)));
    render(<Harness start={many} />);
    const add = screen.getByRole("button", { name: "Add another result you expect" }) as HTMLButtonElement;
    fireEvent.click(add);
    expect(screen.getAllByRole("textbox", { name: /^Result \d+$/ })).toHaveLength(20);
    expect(add.disabled).toBe(true);
    expect(screen.getByText("A list holds up to 20 results.")).toBeTruthy();
    /* A new ID never repeats an existing one. */
    expect(new Set(within(screen.getByRole("group", { name: "Done when" })).getAllByRole("textbox").map((el) => el.getAttribute("data-dw-focus"))).size).toBe(20);
  });

  it("names a result that is longer than the limit", () => {
    render(<Harness start={[item("a", "x".repeat(501))]} />);
    expect(screen.getByRole("alert").textContent).toContain("500 characters");
  });
});

describe("Done when on the wire", () => {
  it("reads stage items and sends them back with their unknown fields", () => {
    const board = normalizeBoard({
      id: "b1",
      stages: [
        {
          id: "review",
          name: "Review",
          done_when: [
            { id: "dw_1", text: "Tests pass", source: "default", check: { kind: "command", command: "npm test", timeout: 60 }, note: "keep" },
            { id: "dw_2", text: "Looks right", source: "default", check: { kind: "owner" } },
            { id: "dw_3", text: "Screens match", source: "default", check: { kind: "evidence", evidence_kind: "video" } },
            { id: "dw_4", text: "See the dialog", source: "default", check: { kind: "evidence" } },
          ],
        },
        { id: "todo", name: "To do" },
      ],
    });
    const [review, todo] = board.stages;
    expect(review!.done_when!.map((i) => [i.id, i.kind, i.command, i.evidence_kind])).toEqual([
      ["dw_1", "command", "npm test", undefined],
      ["dw_2", "owner", "", undefined],
      ["dw_3", "evidence", "", "video"],
      ["dw_4", "evidence", "", "image"],
    ]);
    expect(todo!.done_when).toEqual([]);

    const edited = review!.done_when!.map((i) => (i.id === "dw_1" ? { ...i, command: "", text: " Tests pass " } : i));
    expect(doneWhenBody([...edited, item("dw_5", "  ")], review!.extra.done_when)).toEqual([
      { id: "dw_1", text: "Tests pass", source: "default", check: { kind: "command", timeout: 60, command: undefined }, note: "keep" },
      { id: "dw_2", text: "Looks right", source: "default", check: { kind: "owner" } },
      { id: "dw_3", text: "Screens match", source: "default", check: { kind: "evidence", evidence_kind: "video" } },
      { id: "dw_4", text: "See the dialog", source: "default", check: { kind: "evidence", evidence_kind: "image" } },
    ]);
    /* Another check drops the target of the old one. */
    expect(doneWhenBody([{ ...edited[0]!, kind: "evidence" }], [])?.[0]?.check).toEqual({ kind: "evidence", evidence_kind: "image" });
    /* A stored request keeps its ID. */
    expect(doneWhenBody([item("dw_6", "Screens", { kind: "evidence", extra: { check: { kind: "evidence", request_id: "evr_1" } } })], [])?.[0]?.check)
      .toEqual({ kind: "evidence", request_id: "evr_1" });
  });

  it("sends nothing to a server without the field unless the owner added items", () => {
    expect(doneWhenBody([], undefined)).toBeUndefined();
    expect(doneWhenBody([item("a", "")], undefined)).toBeUndefined();
    expect(doneWhenBody([], [])).toEqual([]);
    expect(doneWhenBody([item("a", "Done")], undefined)).toEqual([
      { id: "a", text: "Done", source: "default", check: { kind: "review" } },
    ]);
    expect(doneWhenOf(undefined)).toEqual([]);
  });

  it("patches the Workbench defaults only when they changed", () => {
    const saved = normalizeSettings({ revision: 2 });
    expect(saved.done_when).toEqual([]);
    expect(settingsPatch(saved, { ...saved, done_when: [] })).toEqual({});
    const next = { ...saved, done_when: [item("dw_1", "Docs updated")] };
    expect(settingsPatch(saved, next)).toEqual({ done_when: next.done_when });
  });
});
