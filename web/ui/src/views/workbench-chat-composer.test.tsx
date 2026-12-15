import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import * as chat from "../api/workbench-chat";
import { CODEX_AGENT, ChatAgentContext } from "./workbench-chat-agent";
import { Composer } from "./workbench-chat-composer";

vi.mock("../api/workbench-chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-chat")>();
  return { ...actual, chatModels: vi.fn(), chatModel: vi.fn() };
});

describe("Composer (Codex model picker)", () => {
  beforeEach(() => {
    vi.mocked(chat.chatModels).mockReset().mockResolvedValue({
      models: [
        { label: "GPT-6.3-Astra", current: false, efforts: ["low", "medium", "high", "xhigh"] },
        { label: "GPT-6.2-Sol", current: true, efforts: ["low", "medium", "high", "xhigh", "max", "ultra"], effort: "xhigh" },
      ],
    });
    vi.mocked(chat.chatModel).mockReset().mockResolvedValue(undefined);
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
    expect(chat.chatModel).toHaveBeenCalledWith("s1", { model: "GPT-6.2-Sol", effort: "high" });
    /* Picking an effort for the active model keeps the menu open even when
       props.model is a lowercase rollout slug. */
    expect(container.querySelector(".wbc-anchor.is-open")).toBeTruthy();
  });
});
