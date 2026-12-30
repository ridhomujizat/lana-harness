import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import * as chatApi from "../api/workbench-chat";
import { Composer, shellQuote, type ComposerProps } from "./workbench-chat-composer";

vi.mock("../api/workbench-chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-chat")>();
  return { ...actual, chatSay: vi.fn(), chatCommands: vi.fn(), chatFiles: vi.fn() };
});

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return { ...actual, uploadWorkbenchDrops: vi.fn() };
});

const tokenOf = (name: string) => "\u2063\u2003\u2009" + name + "/\u2009\u2063";

function renderComposer(extra: Partial<ComposerProps> = {}) {
  const props: ComposerProps = {
    sessionId: "s1",
    cwd: "/work",
    locked: "",
    working: false,
    readOnly: false,
    compact: false,
    mode: "default",
    model: "",
    effort: "",
    onSend: vi.fn(() => () => {}),
    onError: vi.fn(),
    dropFiles: null,
    dropPaths: null,
    dropDirs: null,
    onDropsTaken: vi.fn(),
    ...extra,
  };
  return render(<Composer {...props} />);
}

function setCaret(ta: HTMLTextAreaElement, pos: number) {
  ta.setSelectionRange(pos, pos);
  fireEvent.select(ta);
}

beforeEach(() => {
  vi.mocked(chatApi.chatSay).mockReset().mockResolvedValue(undefined);
  vi.mocked(chatApi.chatCommands).mockReset().mockResolvedValue({ commands: [] });
  vi.mocked(chatApi.chatFiles).mockReset().mockResolvedValue({ files: [], root: "" });
});

afterEach(cleanup);

describe("shellQuote mirrors claudechat/input.go", () => {
  it("leaves a plain path unchanged", () => {
    expect(shellQuote("/Users/me/Downloads/report.pdf")).toBe("/Users/me/Downloads/report.pdf");
  });

  it("single-quotes a path with a space", () => {
    expect(shellQuote("/Users/me/Downloads/My Folder")).toBe("'/Users/me/Downloads/My Folder'");
  });

  it("escapes an embedded single quote", () => {
    expect(shellQuote("/Users/me/O'Brien")).toBe("'/Users/me/O'\\''Brien'");
  });

  it("quotes shell metacharacters", () => {
    expect(shellQuote("/tmp/a$b")).toBe("'/tmp/a$b'");
    expect(shellQuote("/tmp/a(1)")).toBe("'/tmp/a(1)'");
  });
});

describe("Composer folder tokens", () => {
  it("snaps a caret inside a token to the nearest edge", async () => {
    const { container } = renderComposer({
      dropPaths: ["/Users/me/Downloads/My Folder"],
      dropDirs: ["My Folder"],
    });
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;
    const token = tokenOf("My Folder");
    await waitFor(() => expect(ta.value).toContain(token));
    const start = ta.value.indexOf(token);
    const end = start + token.length;

    setCaret(ta, start + 1);
    expect(ta.selectionStart).toBe(start);

    setCaret(ta, end - 1);
    expect(ta.selectionStart).toBe(end);
  });

  it("removes a token whole on Delete right before it", async () => {
    const { container } = renderComposer({
      dropPaths: ["/Users/me/Downloads/My Folder"],
      dropDirs: ["My Folder"],
    });
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;
    const token = tokenOf("My Folder");
    await waitFor(() => expect(ta.value).toContain(token));
    const start = ta.value.indexOf(token);

    setCaret(ta, start);
    fireEvent.keyDown(ta, { key: "Delete" });

    expect(ta.value).not.toContain(token);
    expect(container.querySelector(".wbc-pill")).toBeNull();
  });

  it("does not open the @ menu from a folder name inside a token", async () => {
    const { container } = renderComposer({
      dropPaths: ["/Users/me/@skills"],
      dropDirs: ["@skills"],
    });
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;
    const token = tokenOf("@skills");
    await waitFor(() => expect(ta.value).toContain(token));
    setCaret(ta, ta.value.indexOf(token) + token.length);

    expect(screen.queryByRole("listbox")).toBeNull();
    expect(chatApi.chatFiles).not.toHaveBeenCalled();
  });

  it("drops a mangled token and sends the leftover as plain text", async () => {
    const { container } = renderComposer({
      dropPaths: ["/Users/me/Downloads/My Folder"],
      dropDirs: ["My Folder"],
    });
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;
    const token = tokenOf("My Folder");
    await waitFor(() => expect(ta.value).toContain(token));

    fireEvent.change(ta, { target: { value: "\u2063\u2003\u2009My Folder/ ok" } });
    expect(container.querySelector(".wbc-pill")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "My Folder/ ok", [], undefined, undefined));
  });
});
