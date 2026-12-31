import { afterEach, describe, expect, it, vi, beforeEach } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import * as chat from "../api/workbench-chat";
import { AGY_AGENT, CODEX_AGENT, DSH_AGENT, ChatAgentContext } from "./workbench-chat-agent";
import { Composer } from "./workbench-chat-composer";

vi.mock("../api/workbench-chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-chat")>();
  return { ...actual, chatModels: vi.fn(), chatModel: vi.fn(), chatMode: vi.fn() };
});

afterEach(cleanup);

describe("Composer (Codex model picker)", () => {
  beforeEach(() => {
    vi.mocked(chat.chatModels).mockReset().mockResolvedValue({
      models: [
        { label: "GPT-6.3-Astra", current: false, efforts: ["low", "medium", "high", "xhigh"] },
        { label: "GPT-6.2-Sol", current: true, efforts: ["low", "medium", "high", "xhigh", "max", "ultra"], effort: "xhigh" },
      ],
    });
    vi.mocked(chat.chatModel).mockReset().mockResolvedValue(undefined);
    vi.mocked(chat.chatMode).mockReset().mockResolvedValue({ mode: "auto" });
  });

  it("keeps Codex model hyphens, highlights xhigh for 'extra high', and leaves the menu open on effort pick", async () => {
    const { container } = render(
      <ChatAgentContext.Provider value={CODEX_AGENT}>
        <Composer
          sessionId="s1"
          cwd="/work"
          locked=""
          working={false}
          readOnly={false}
          compact={false}
          mode=""
          model="gpt-6.2-sol"
          effort="extra high"
          onSent={vi.fn()}
          onError={vi.fn()}
          dropFiles={null}
          onDropsTaken={vi.fn()}
        />
      </ChatAgentContext.Provider>,
    );

    const modelBtn = screen.getByRole("button", { name: /GPT-6\.2-Sol/ });
    expect(modelBtn.textContent).toContain("GPT-6.2-Sol · extra high");

    fireEvent.click(modelBtn);
    const solRow = (await screen.findByText("GPT-6.2-Sol")).closest("button")!;
    expect(solRow.className).toContain("is-checked");

    const xhighBtn = screen.getByRole("button", { name: "xhigh" });
    expect(xhighBtn.className).toContain("is-on");

    fireEvent.click(screen.getByRole("button", { name: "high" }));
    expect(chat.chatModel).toHaveBeenCalledWith("s1", { model: "GPT-6.2-Sol", effort: "high" }, undefined);
    /* Picking an effort for the active model keeps the menu open even when
       props.model is a lowercase rollout slug. */
    expect(container.querySelector(".wbc-anchor.is-open")).toBeTruthy();
  });

  it("shows Codex mode menu (Plan, Approve for me, Read only, Full access) and switches mode", () => {
    render(
      <ChatAgentContext.Provider value={CODEX_AGENT}>
        <Composer
          sessionId="s1"
          cwd="/work"
          locked=""
          working={false}
          readOnly={false}
          compact={false}
          mode="default"
          model="gpt-6.2-sol"
          effort="low"
          onSent={vi.fn()}
          onError={vi.fn()}
          dropFiles={null}
          onDropsTaken={vi.fn()}
        />
      </ChatAgentContext.Provider>,
    );

    const modeBtn = screen.getByRole("button", { name: /⏸ ask/ });
    fireEvent.click(modeBtn);
    expect(screen.getByText("⏸ Plan mode")).toBeTruthy();
    expect(screen.getByText("⏵⏵ Approve for me")).toBeTruthy();
    expect(screen.getByText("⏸ Read only")).toBeTruthy();
    expect(screen.getByText("⏵⏵ Full access")).toBeTruthy();

    fireEvent.click(screen.getByText("⏵⏵ Approve for me"));
    expect(chat.chatMode).toHaveBeenCalledWith("s1", "auto", undefined);
    expect(screen.getByRole("button", { name: /⏵⏵ auto/ })).toBeTruthy();
  });
});

describe("Composer (context popover compact action)", () => {
  beforeEach(() => {
    vi.mocked(chat.chatModels).mockReset().mockResolvedValue({
      models: [{ label: "GPT-6.2-Sol", current: true, efforts: ["low", "high"] }],
    });
    vi.mocked(chat.chatModel).mockReset().mockResolvedValue(undefined);
    vi.mocked(chat.chatMode).mockReset().mockResolvedValue({ mode: "auto" });
  });

  it.each([
    ["Codex", CODEX_AGENT],
    ["agy", AGY_AGENT],
  ])("shows the Compact now button for %s", (_label, agent) => {
    render(
      <ChatAgentContext.Provider value={agent}>
        <Composer
          sessionId="s1"
          cwd="/work"
          locked=""
          working={false}
          readOnly={false}
          compact={false}
          mode=""
          model=""
          effort=""
          onSent={vi.fn()}
          onError={vi.fn()}
          dropFiles={null}
          onDropsTaken={vi.fn()}
        />
      </ChatAgentContext.Provider>,
    );

    const btn = screen.getByRole("button", { name: /Compact now/ });
    expect(btn.textContent).toContain("/compact");
    expect(btn.hasAttribute("disabled")).toBe(false);
  });
});

describe("Composer (Spec 101 controlled coding agents)", () => {
  it("uses the custom Message placeholder and enforces dsh model/image limits", () => {
    const onError = vi.fn();
    render(
      <ChatAgentContext.Provider value={DSH_AGENT}>
        <Composer
          sessionId="s1"
          cwd="/work"
          locked=""
          working={false}
          readOnly={false}
          compact={false}
          mode=""
          model="deepseek-v3.2"
          effort=""
          placeholder="Message dsh…"
          onSent={vi.fn()}
          onError={onError}
          dropFiles={null}
          onDropsTaken={vi.fn()}
        />
      </ChatAgentContext.Provider>,
    );

    const textarea = screen.getByPlaceholderText("Message dsh…");
    expect(textarea).toBeTruthy();
    expect(screen.getByText("deepseek-v3.2")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /deepseek-v3\.2/ })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Attach" }));
    expect(screen.queryByText("Paste image from clipboard")).toBeNull();

    const img = new File(["x"], "shot.png", { type: "image/png" });
    fireEvent.paste(textarea, { clipboardData: { files: [img] } });
    expect(onError).toHaveBeenCalledWith("dsh does not support images in a message.");
  });
});
