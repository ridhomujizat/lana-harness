import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";

import type { ChatDialog } from "../api/workbench-chat";
import { ChatAgentContext, chatAgentInfo } from "./workbench-chat-agent";
import { PermissionCard } from "./workbench-chat-cards";

afterEach(cleanup);

const approvalDialog: ChatDialog = {
  kind: "permission",
  title: "Would you like to run the following command?",
  lines: ["$ npm install -g command-code@latest"],
  options: [
    { key: "1", label: "Yes, proceed (y)", selected: true },
    { key: "2", label: "Yes, and don't ask again (p)", selected: false },
    { key: "3", label: "No, and tell Codex what to do differently (esc)", selected: false },
  ],
};

describe("PermissionCard", () => {
  it("answers Codex approval options via option index instead of arrow keys", () => {
    const keys = vi.fn();
    const option = vi.fn();
    render(
      <ChatAgentContext.Provider value={chatAgentInfo("codex")}>
        <PermissionCard dialog={approvalDialog} actions={{ keys, option, openTerminal: vi.fn() }} />
      </ChatAgentContext.Provider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Yes, and don't ask again/ }));
    expect(option).toHaveBeenCalledWith(1);
    expect(keys).not.toHaveBeenCalled();
  });

  it("answers Claude approval options with cursor arrow keys and enter", () => {
    const keys = vi.fn();
    const option = vi.fn();
    render(
      <ChatAgentContext.Provider value={chatAgentInfo("claude")}>
        <PermissionCard dialog={approvalDialog} actions={{ keys, option, openTerminal: vi.fn() }} />
      </ChatAgentContext.Provider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Yes, and don't ask again/ }));
    expect(keys).toHaveBeenCalledWith(["down", "enter"]);
    expect(option).not.toHaveBeenCalled();
  });

  it("shows the folder of a trust prompt and answers it", () => {
    const keys = vi.fn();
    const trust: ChatDialog = {
      kind: "other",
      title: "Trust this folder?",
      lines: [],
      body: ["/home/me", "Files here can run code without asking."],
      options: [
        { key: "1", label: "No, exit", selected: true },
        { key: "2", label: "Yes, I trust this folder", selected: false },
      ],
    };
    render(
      <ChatAgentContext.Provider value={chatAgentInfo("claude")}>
        <PermissionCard dialog={trust} actions={{ keys, option: vi.fn(), openTerminal: vi.fn() }} />
      </ChatAgentContext.Provider>,
    );

    expect(screen.getByText(/\/home\/me/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /Yes, I trust this folder/ }));
    expect(keys).toHaveBeenCalledWith(["down", "enter"]);
  });
});
