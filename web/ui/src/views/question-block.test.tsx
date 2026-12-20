import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { QuestionEvent } from "../api/questions";
import { QuestionBlockCard } from "./question-block";

const baseQuestion: QuestionEvent = {
  request_id: "req-1",
  questions: [],
  expires_at: Date.now() + 60_000,
};

describe("QuestionBlockCard", () => {
  it("renders quick replies and submits clicked chip action_id", () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { getByRole } = render(
      <QuestionBlockCard
        question={baseQuestion}
        block={{
          kind: "quick_replies",
          title: "Next step?",
          quick_replies: [
            { id: "retry", label: "Retry" },
            { id: "skip", label: "Skip" },
          ],
        }}
        onSubmit={onSubmit}
      />
    );
    fireEvent.click(getByRole("button", { name: "Retry" }));
    expect(onSubmit).toHaveBeenCalledWith(baseQuestion, { action_id: "retry" });
  });

  it("renders form block, enforces required field, and submits values", () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const { getByLabelText, getByRole } = render(
      <QuestionBlockCard
        question={baseQuestion}
        block={{
          kind: "form",
          title: "Release notes",
          fields: [{ id: "summary", label: "Summary", type: "text", required: true }],
          actions: [{ id: "send", label: "Send", style: "primary" }],
        }}
        onSubmit={onSubmit}
      />
    );
    fireEvent.click(getByRole("button", { name: "Send" }));
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.change(getByLabelText(/Summary/), { target: { value: "Shipped v1" } });
    fireEvent.click(getByRole("button", { name: "Send" }));
    expect(onSubmit).toHaveBeenCalledWith(baseQuestion, {
      action_id: "send",
      values: { summary: "Shipped v1" },
    });
  });

  it("renders destructive confirm with hold-to-confirm and freezes once answered", () => {
    const pending = render(
      <QuestionBlockCard
        question={baseQuestion}
        block={{
          kind: "confirm",
          title: "Run destructive command",
          body: "`rm -rf dist`",
          risk: "bash",
          destructive: true,
          actions: [
            { id: "run", label: "Execute", style: "danger", hold_to_confirm: true },
            { id: "cancel", label: "Cancel", style: "secondary" },
          ],
        }}
      />
    );
    expect(pending.getByRole("button", { name: "Execute (hold to confirm)" })).not.toBeNull();
    expect(pending.container.querySelector(".qb-risk")?.textContent).toBe("bash");
    pending.unmount();

    const frozen = render(
      <QuestionBlockCard
        question={baseQuestion}
        state="answered"
        chosenAction="cancel"
        block={{
          kind: "confirm",
          title: "Run destructive command",
          actions: [
            { id: "run", label: "Execute", style: "danger", hold_to_confirm: true },
            { id: "cancel", label: "Cancel", style: "secondary" },
          ],
        }}
      />
    );
    expect(frozen.container.querySelector(".is-frozen")).not.toBeNull();
    expect(frozen.container.querySelector(".qb-state-answered")?.textContent).toBe("answered");
    expect((frozen.getByRole("button", { name: "Cancel" }) as HTMLButtonElement).disabled).toBe(true);
  });
});
