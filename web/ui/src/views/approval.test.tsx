import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

/* Spec 63 REQ-HLF-007: the web step-up approval card. The code API is mocked;
   the answer is observed through the onAnswer prop. */
vi.mock("../api/approvals", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/approvals")>();
  return { ...actual, sendApprovalCode: vi.fn() };
});

import { sendApprovalCode } from "../api/approvals";
import { ApprovalCard, approvalResultWords } from "./approval";
import type { ApprovalItem } from "./approval";

const LONG_ARGUMENT =
  "rm -rf /System/Library/Frameworks/SomeVeryLongDirectoryName/Contents";

function item(overrides: Partial<ApprovalItem> = {}): ApprovalItem {
  return {
    request_id: "a1",
    tool: "bash",
    argument: "rm -rf ~",
    risk: "high",
    expires_at: Date.now() + 60_000,
    ...overrides,
  };
}

afterEach(() => {
  vi.clearAllMocks();
});

describe("ApprovalCard plain words", () => {
  it("says what happens to a Lana task", () => {
    const argument = JSON.stringify({ operation: "create", title: "Board desain" });
    render(<ApprovalCard approval={item({ tool: "orchestration_task", argument })} onAnswer={vi.fn()} />);
    expect(screen.getByText("Lana wants to make a Lana task")).toBeTruthy();
    expect(screen.getByText("Board desain")).toBeTruthy();
    expect(screen.queryByText("Unknown effect")).toBeNull();
  });

  it("says what a change of a Lana task changes, without opening the details", () => {
    const edits = [
      { op: "edit", node_id: "write", step: { goal: "Open at 07.00", model: "opus", depends_on: [] } },
      { op: "remove", node_id: "publish" },
      { op: "reassign", node_id: "check", choice_id: "codex", force: true },
    ];
    const argument = JSON.stringify({ operation: "action", action: "edit_plan", task_id: "task_1", title: "Opens at 7", edits, remove_steps: ["old"] });
    render(<ApprovalCard approval={item({ tool: "orchestration_task", argument })} onAnswer={vi.fn()} />);
    const text = screen.getByText(/Change the step "write"/).textContent || "";
    expect(text.split("\n")).toEqual([
      "New name: Opens at 7",
      'Change the step "write"', "Goal: Open at 07.00", "Model: opus", "Depends on: none",
      'Remove the step "publish"',
      'Give the step "check" to codex', "Force: true",
      "Remove steps: old",
    ]);
  });

  it("shows the new Done when items and the answer that goes to a Lana task", () => {
    const items = [{ id: "dw1", text: "Opens at 07.00", check: { kind: "command", command: "npm test" } }];
    const { unmount } = render(<ApprovalCard approval={item({ tool: "orchestration_task", argument: JSON.stringify({ operation: "action", action: "propose_done_when", task_id: "t", done_when: items }) })} onAnswer={vi.fn()} />);
    expect(screen.getByText(/Done when: Opens at 07.00/).textContent).toContain("Checked by: command, npm test");
    unmount();
    render(<ApprovalCard approval={item({ tool: "orchestration_task", argument: JSON.stringify({ operation: "decide", response: "approve", owner_words: "ya, setuju" }) })} onAnswer={vi.fn()} />);
    expect(screen.getByText("ya, setuju")).toBeTruthy();
    expect(screen.getByText("Response: approve")).toBeTruthy();
  });

  it("shows the affected paths of a file move and keeps Allow once primary", async () => {
    const argument = JSON.stringify({
      from: "notes/draft.md",
      to: "archive/draft.md",
    });
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    render(
      <ApprovalCard
        approval={item({ tool: "move_file", argument })}
        onAnswer={onAnswer}
      />
    );

    expect(screen.getByText("Lana wants to move a file")).toBeTruthy();
    expect(screen.getByText("notes/draft.md").tagName).toBe("CODE");
    expect(screen.getByText("archive/draft.md").tagName).toBe("CODE");
    expect(
      screen.getByText("Only this time. Lana asks again next time.")
    ).toBeTruthy();
    expect(screen.queryByText("Unknown effect")).toBeNull();

    const deny = screen.getByRole("button", { name: "Deny" });
    expect(deny.className).toContain("btn-secondary");
    const allow = screen.getByRole("button", {
      name: "Allow once",
    }) as HTMLButtonElement;
    expect(allow.className).toContain("btn-primary");
    expect(allow.className).not.toContain("btn-secondary");

    fireEvent.click(screen.getByRole("button", { name: "Show details" }));
    expect(screen.getByText("move_file")).toBeTruthy();
    expect(screen.getByText(argument)).toBeTruthy();

    fireEvent.click(allow);
    await waitFor(() => expect(onAnswer).toHaveBeenCalled());
    expect(onAnswer.mock.calls[0]?.[1]).toBe("allowed_once");
  });

  it("shows the waiting countdown from the expiry time", () => {
    render(
      <ApprovalCard
        approval={item({
          tool: "edit_file",
          argument: "notes/a.txt",
          expires_at: Date.now() + 61_000,
        })}
        onAnswer={vi.fn()}
      />
    );

    expect(
      screen.getByText(/Waiting for you · closes in \d+:\d{2}/)
    ).toBeTruthy();
  });
});

const EXPLAIN_REASON =
  "The owner wants an explanation first. Explain in plain words what this command will change, then ask for approval again.";

describe("ApprovalCard unknown effect", () => {
  it("explains before allowing and reveals Allow once only under details", async () => {
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    const { container } = render(
      <ApprovalCard approval={item()} onAnswer={onAnswer} />
    );

    expect(screen.getByText("Lana wants to run a command")).toBeTruthy();
    expect(screen.getByText("Unknown effect")).toBeTruthy();
    expect(
      screen.getByText("Lana can't tell what this command changes.")
    ).toBeTruthy();
    expect(
      container.querySelector(".approval-effect-warning .approval-effect-ic")
    ).not.toBeNull();
    const command = screen.getByText("$ rm -rf ~");
    expect(command.tagName).toBe("CODE");

    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
    const deny = screen.getByRole("button", { name: "Deny" });
    expect(deny.className).toContain("btn-secondary");
    const explain = screen.getByRole("button", {
      name: "Ask Lana to explain",
    });
    expect(explain.className).toContain("btn-primary");

    fireEvent.click(screen.getByRole("button", { name: "Show details" }));
    expect(screen.getByText("bash")).toBeTruthy();
    expect(screen.getByText("rm -rf ~")).toBeTruthy();
    const allow = screen.getByRole("button", {
      name: "Allow once",
    }) as HTMLButtonElement;
    expect(allow.className).toContain("btn-secondary");
    expect(allow.className).not.toContain("btn-primary");
    expect(allow.className).toContain("btn-sm");

    fireEvent.click(allow);
    await waitFor(() => expect(onAnswer).toHaveBeenCalled());
    expect(onAnswer.mock.calls[0]?.[1]).toBe("allowed_once");
  });

  it("asks for an explanation by denying with a reason, never by sending a chat message", async () => {
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    const onSendMessage = vi.fn();
    render(
      <ApprovalCard
        approval={item()}
        onAnswer={onAnswer}
        onSendMessage={onSendMessage}
      />
    );

    fireEvent.click(screen.getByRole("button", { name: "Ask Lana to explain" }));
    await waitFor(() => expect(onAnswer).toHaveBeenCalled());
    expect(onAnswer.mock.calls[0]?.[1]).toBe("rejected");
    expect(onAnswer.mock.calls[0]?.[3]).toBe(EXPLAIN_REASON);
    expect(onSendMessage).not.toHaveBeenCalled();
    expect(
      await screen.findByText("You asked Lana to explain first.")
    ).toBeTruthy();
  });

  it("uses the agent display name in the explain button and result", async () => {
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    render(
      <ApprovalCard
        approval={item({ agent: "Dana" })}
        onAnswer={onAnswer}
      />
    );

    expect(screen.getByText("Dana wants to run a command")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Ask Dana to explain" }));
    await waitFor(() => expect(onAnswer).toHaveBeenCalled());
    expect(
      await screen.findByText("You asked Dana to explain first.")
    ).toBeTruthy();
  });

  it("hides Ask to explain when there is no answer handler", () => {
    render(<ApprovalCard approval={item()} />);

    expect(
      screen.queryByRole("button", { name: /Ask .* to explain/ })
    ).toBeNull();
    expect(screen.getByRole("button", { name: "Show details" })).toBeTruthy();
  });
});

describe("ApprovalCard answers and results", () => {
  it("never offers allow for this session while keeping the history words", () => {
    const { rerender } = render(
      <ApprovalCard
        approval={item({ tool: "edit_file", argument: "notes/a.txt" })}
        onAnswer={vi.fn()}
      />
    );
    expect(
      screen.queryByRole("button", { name: /allow for this session/i })
    ).toBeNull();
    expect(screen.queryByText(/allow for this session/i)).toBeNull();

    rerender(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-001",
            tier: "block",
            reason: "recursive delete of a system directory",
            step_up: "password",
          },
        })}
        onAnswer={vi.fn()}
      />
    );
    expect(
      screen.queryByRole("button", { name: /allow for this session/i })
    ).toBeNull();
    expect(approvalResultWords("allowed_session")).toBe(
      "Approved for this session"
    );
  });

  it("shows the denied result row", () => {
    render(
      <ApprovalCard
        approval={item({
          tool: "move_file",
          argument: JSON.stringify({ from: "a.md", to: "b.md" }),
          decided: "rejected",
        })}
        onAnswer={vi.fn()}
      />
    );

    expect(screen.getByText("Request denied")).toBeTruthy();
    expect(
      screen.getByText("You denied: move a file. Lana did not move it.")
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
  });

  it("shows the expired card, sends Ask again, and dismisses", () => {
    const onSendMessage = vi.fn();
    const onDismiss = vi.fn();
    render(
      <ApprovalCard
        approval={item({
          tool: "edit_file",
          argument: "notes/a.txt",
          decided: "unavailable",
        })}
        onAnswer={vi.fn()}
        onSendMessage={onSendMessage}
        onDismiss={onDismiss}
      />
    );

    expect(screen.getByText("Request expired")).toBeTruthy();
    expect(
      screen.getByText(
        "Nobody answered in time, so Lana did not edit a file."
      )
    ).toBeTruthy();

    const dismiss = screen.getByRole("button", { name: "Dismiss" });
    expect(dismiss.className).toContain("btn-secondary");
    const askAgain = screen.getByRole("button", { name: "Ask again" });
    expect(askAgain.className).toContain("btn-primary");

    fireEvent.click(askAgain);
    expect(onSendMessage).toHaveBeenCalledWith(
      "Please ask again for: edit a file."
    );
    fireEvent.click(dismiss);
    expect(onDismiss).toHaveBeenCalled();
  });

  it("hides Ask again on an expired card without a message handler", () => {
    render(
      <ApprovalCard
        approval={item({ decided: "unavailable" })}
        onAnswer={vi.fn()}
      />
    );

    expect(screen.queryByRole("button", { name: "Ask again" })).toBeNull();
    expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
  });
});

describe("ApprovalCard hardline", () => {
  function reviewDetails() {
    fireEvent.click(screen.getByRole("button", { name: "Review details" }));
  }

  it("shows Review details first, then the password step-up and Allow once", async () => {
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    render(
      <ApprovalCard
        approval={item({
          argument: LONG_ARGUMENT,
          hardline: {
            rule: "HL-B-001",
            tier: "block",
            reason: "recursive delete of a system directory",
            step_up: "password",
          },
        })}
        onAnswer={onAnswer}
      />
    );

    expect(
      screen.queryByRole("button", { name: "Allow for this session" })
    ).toBeNull();
    expect(screen.getByText("HL-B-001")).toBeTruthy();
    expect(screen.getByText("recursive delete of a system directory")).toBeTruthy();
    /* The full argument shows, not a shortened one. */
    expect(screen.getByText("$ " + LONG_ARGUMENT)).toBeTruthy();
    expect(screen.queryByLabelText("Lana password")).toBeNull();
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
    const review = screen.getByRole("button", { name: "Review details" });
    expect(review.className).toContain("btn-primary");
    expect(screen.getByRole("button", { name: "Deny" }).className).toContain(
      "btn-secondary"
    );

    reviewDetails();

    const password = screen.getByLabelText("Lana password") as HTMLInputElement;
    expect(password.type).toBe("password");
    expect(password.autocomplete).toBe("current-password");

    const allow = screen.getByRole("button", {
      name: "Allow once",
    }) as HTMLButtonElement;
    expect(allow.disabled).toBe(true);

    fireEvent.change(password, { target: { value: "hunter2" } });
    expect(allow.disabled).toBe(false);
    fireEvent.click(allow);

    await waitFor(() =>
      expect(onAnswer).toHaveBeenCalledWith(
        expect.objectContaining({ request_id: "a1" }),
        "allowed_once",
        { password: "hunter2" }
      )
    );
  });

  it("shows the wrong-password error inline, keeps the card, and clears the field", async () => {
    const onAnswer = vi
      .fn()
      .mockResolvedValue({ ok: false, code: "invalid_password" });
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-004",
            tier: "block",
            reason: "write to a protected path",
            step_up: "password",
          },
        })}
        onAnswer={onAnswer}
      />
    );

    reviewDetails();
    const password = screen.getByLabelText("Lana password") as HTMLInputElement;
    fireEvent.change(password, { target: { value: "nope" } });
    fireEvent.click(screen.getByRole("button", { name: "Allow once" }));

    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toBe("Wrong password.")
    );
    expect(password.value).toBe("");
    /* The card stays open. */
    expect(screen.getByRole("button", { name: "Allow once" })).toBeTruthy();
    expect(screen.getByLabelText("Lana password")).toBeTruthy();
  });

  it("password_or_telegram sends a Telegram code and submits the code", async () => {
    vi.mocked(sendApprovalCode).mockResolvedValue({ sent_to: 1 });
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-002",
            tier: "block",
            reason: "disk destruction",
            step_up: "password_or_telegram",
          },
        })}
        onAnswer={onAnswer}
      />
    );

    reviewDetails();
    fireEvent.click(screen.getByRole("button", { name: "Send code" }));
    await waitFor(() => expect(sendApprovalCode).toHaveBeenCalledWith("a1"));
    await waitFor(() =>
      expect(screen.getByRole("status").textContent).toBe("Code sent to Telegram.")
    );
    /* A second send is disabled during the cooldown. */
    expect(
      (screen.getByRole("button", { name: /Send code/ }) as HTMLButtonElement)
        .disabled
    ).toBe(true);

    const code = screen.getByLabelText("Telegram code") as HTMLInputElement;
    expect(code.getAttribute("inputmode")).toBe("numeric");
    fireEvent.change(code, { target: { value: "123456" } });
    fireEvent.click(screen.getByRole("button", { name: "Allow once" }));

    await waitFor(() =>
      expect(onAnswer).toHaveBeenCalledWith(
        expect.objectContaining({ request_id: "a1" }),
        "allowed_once",
        { code: "123456" }
      )
    );
  });

  it("sends the password when both the password and the code are filled", async () => {
    vi.mocked(sendApprovalCode).mockResolvedValue({ sent_to: 1 });
    const onAnswer = vi.fn().mockResolvedValue({ ok: true });
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-002",
            tier: "block",
            reason: "disk destruction",
            step_up: "password_or_telegram",
          },
        })}
        onAnswer={onAnswer}
      />
    );

    reviewDetails();
    fireEvent.change(screen.getByLabelText("Lana password"), {
      target: { value: "hunter2" },
    });
    fireEvent.change(screen.getByLabelText("Telegram code"), {
      target: { value: "123456" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Allow once" }));

    await waitFor(() =>
      expect(onAnswer).toHaveBeenCalledWith(
        expect.objectContaining({ request_id: "a1" }),
        "allowed_once",
        { password: "hunter2" }
      )
    );
  });

  it("escalate card has no password field and no allow-for-session", () => {
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-E-002",
            tier: "escalate",
            reason: "privilege change",
            step_up: "",
          },
        })}
        onAnswer={vi.fn()}
      />
    );

    expect(screen.getByText("HL-E-002")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Review details" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();

    reviewDetails();

    expect(screen.queryByLabelText("Lana password")).toBeNull();
    expect(screen.queryByLabelText("Telegram code")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Allow for this session" })
    ).toBeNull();
    const allow = screen.getByRole("button", {
      name: "Allow once",
    }) as HTMLButtonElement;
    expect(allow.disabled).toBe(false);
  });

  it("keeps the block action row under the inputs and out of the header", () => {
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-001",
            tier: "block",
            reason: "recursive delete of a system directory",
            step_up: "password",
          },
        })}
        onAnswer={vi.fn()}
      />
    );

    reviewDetails();

    const password = screen.getByLabelText("Lana password");
    const allow = screen.getByRole("button", { name: "Allow once" });
    const deny = screen.getByRole("button", { name: "Deny" });

    /* The header holds no action buttons; both live in the bottom row. */
    expect(document.querySelectorAll(".approval-head button").length).toBe(0);
    expect(allow.closest(".approval-stepup-actions")).toBeTruthy();
    expect(deny.closest(".approval-stepup-actions")).toBeTruthy();
    /* The action row comes after the password field in document order. */
    expect(
      password.compareDocumentPosition(allow) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy();
  });

  it("offers no Telegram control when step_up is password", () => {
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-001",
            tier: "block",
            reason: "recursive delete of a system directory",
            step_up: "password",
          },
        })}
        onAnswer={vi.fn()}
      />
    );

    reviewDetails();

    expect(
      screen.getByText("This command needs your Lana password to run.")
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Send code" })).toBeNull();
    expect(screen.queryByLabelText("Telegram code")).toBeNull();
    expect(screen.queryByTestId("stepup-or")).toBeNull();
  });

  it("offers the password or a Telegram code when step_up is password_or_telegram", () => {
    vi.mocked(sendApprovalCode).mockResolvedValue({ sent_to: 1 });
    render(
      <ApprovalCard
        approval={item({
          hardline: {
            rule: "HL-B-002",
            tier: "block",
            reason: "disk destruction",
            step_up: "password_or_telegram",
          },
        })}
        onAnswer={vi.fn()}
      />
    );

    reviewDetails();

    expect(
      screen.getByText(
        "This command needs your Lana password or a Telegram code to run."
      )
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Send code" })).toBeTruthy();
    expect(screen.getByLabelText("Telegram code")).toBeTruthy();
    expect(screen.queryByTestId("stepup-or")).toBeTruthy();
  });
});
