import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import * as chatApi from "../api/workbench-chat";
import * as workbenchApi from "../api/workbench";
import { ChatPane } from "./workbench-chat";

vi.mock("../api/workbench-chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-chat")>();
  return { ...actual, chatSay: vi.fn() };
});

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return { ...actual, uploadWorkbenchDrops: vi.fn() };
});

type NativeDragWindow = Window & { lanaNativeDrag?: { paths?: unknown; at?: unknown } | null };

function nativeDrag(): NativeDragWindow {
  return window as unknown as NativeDragWindow;
}

const realCreateObjectURL = URL.createObjectURL;
const realRevokeObjectURL = URL.revokeObjectURL;

function makeFile(name: string, body = "", type = "text/plain"): File {
  return new File([body], name, { type });
}

function renderPane() {
  return render(
    <ChatPane sessionId="s1" active={false} readOnly={false} compact={false} onOpenTerminal={vi.fn()} />,
  );
}

type DropItem = { webkitGetAsEntry?: () => { isDirectory?: boolean; name?: string } | null };

function drop(root: Element, files: File[], items: DropItem[] = []) {
  fireEvent.drop(root, { dataTransfer: { files, types: ["Files"], items } });
}

function dirItem(name: string): DropItem {
  return { webkitGetAsEntry: () => ({ isDirectory: true, name }) };
}

function fileItem(name: string): DropItem {
  return { webkitGetAsEntry: () => ({ isDirectory: false, name }) };
}

function setCaret(ta: HTMLTextAreaElement, pos: number) {
  ta.setSelectionRange(pos, pos);
  fireEvent.select(ta);
}

const tokenOf = (name: string) => "\u2063\u2003\u2009" + name + "/\u2009\u2063";

beforeEach(() => {
  let seq = 0;
  URL.createObjectURL = vi.fn(() => {
    seq += 1;
    return "blob:test-" + seq;
  });
  URL.revokeObjectURL = vi.fn();
  vi.mocked(chatApi.chatSay).mockReset().mockResolvedValue(undefined);
  vi.mocked(workbenchApi.uploadWorkbenchDrops).mockReset().mockResolvedValue([]);
  nativeDrag().lanaNativeDrag = null;
});

afterEach(() => {
  cleanup();
  URL.createObjectURL = realCreateObjectURL;
  URL.revokeObjectURL = realRevokeObjectURL;
  delete nativeDrag().lanaNativeDrag;
});

describe("ChatPane file drops (REQ-WC-057)", () => {
  it("attaches fresh native drag paths without uploading and sends their paths", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/project/notes.txt"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [makeFile("notes.txt", "hello")]);

    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();
    expect(nativeDrag().lanaNativeDrag).toBeNull();
    const chip = await screen.findByTitle("/Users/me/project/notes.txt");
    expect(chip.textContent).toContain("notes.txt");
    expect(screen.getByText("5B")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "", ["/Users/me/project/notes.txt"], undefined, undefined));
    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();
  });

  it("falls back to uploading an ephemeral drag path (/TemporaryItems/)", async () => {
    const path = "/private/var/folders/xy/TemporaryItems/NSIRD_screencaptureui_abc/shot.png";
    nativeDrag().lanaNativeDrag = { paths: [path], at: Date.now() };
    vi.mocked(workbenchApi.uploadWorkbenchDrops).mockResolvedValue(["/drops/shot.png"]);
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [makeFile("shot.png", "png", "image/png")]);

    await waitFor(() => expect(workbenchApi.uploadWorkbenchDrops).toHaveBeenCalledTimes(1));
    const uploaded = vi.mocked(workbenchApi.uploadWorkbenchDrops).mock.calls[0]![0];
    expect(uploaded).toHaveLength(1);
    expect(uploaded[0]!.name).toBe("shot.png");

    await screen.findByTitle("/drops/shot.png");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "", ["/drops/shot.png"], undefined, undefined));
  });

  it("uploads a drop without window.lanaNativeDrag (browser case)", async () => {
    vi.mocked(workbenchApi.uploadWorkbenchDrops).mockResolvedValue(["/drops/note.md"]);
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [makeFile("note.md", "# hi")]);

    await waitFor(() => expect(workbenchApi.uploadWorkbenchDrops).toHaveBeenCalledTimes(1));
    await screen.findByTitle("/drops/note.md");
    expect(screen.getByText("4B")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "", ["/drops/note.md"], undefined, undefined));
  });

  it("drops a folder into an inline pill token at the caret", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/Downloads/My Folder"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;

    fireEvent.focus(ta);
    fireEvent.change(ta, { target: { value: "a b" } });
    setCaret(ta, 2);
    drop(root, [], [dirItem("My Folder")]);

    await waitFor(() => expect(ta.value).toContain(tokenOf("My Folder")));
    expect(ta.value).toBe("a " + tokenOf("My Folder") + " b");
    const pill = container.querySelector(".wbc-pill")!;
    expect(pill.textContent).toContain("My Folder/");
    expect(container.querySelectorAll(".wbc-att")).toHaveLength(0);
    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "a '/Users/me/Downloads/My Folder' b", [], undefined, undefined),
    );
    expect(nativeDrag().lanaNativeDrag).toBeNull();
  });

  it("sends a message made only of a folder token", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/project/docs"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;

    drop(root, [], [dirItem("docs")]);

    await waitFor(() => expect(ta.value).toContain(tokenOf("docs")));
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "/Users/me/project/docs", [], undefined, undefined));
  });

  it("removes a folder token whole on Backspace right after it", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/Downloads/My Folder"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;

    fireEvent.focus(ta);
    fireEvent.change(ta, { target: { value: "a b" } });
    setCaret(ta, 2);
    drop(root, [], [dirItem("My Folder")]);
    await waitFor(() => expect(ta.value).toContain(tokenOf("My Folder")));

    const token = tokenOf("My Folder");
    const end = ta.value.indexOf(token) + token.length;
    setCaret(ta, end);
    fireEvent.keyDown(ta, { key: "Backspace" });

    expect(ta.value).toBe("a  b");
    expect(container.querySelector(".wbc-pill")).toBeNull();
  });

  it("keeps a dropped file as a chip and in paths even with a file entry", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/project/notes.txt"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [makeFile("notes.txt", "hello")], [fileItem("notes.txt")]);

    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();
    const chip = await screen.findByTitle("/Users/me/project/notes.txt");
    expect(chip.textContent).toContain("notes.txt");
    expect(container.querySelector(".wbc-pill")).toBeNull();
    expect(container.querySelectorAll(".wbc-att")).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "", ["/Users/me/project/notes.txt"], undefined, undefined));
  });

  it("shows the extension instead of 0B for an unknown-size native file chip", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/docs/report.pdf"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [], [fileItem("report.pdf")]);

    const chip = await screen.findByTitle("/Users/me/docs/report.pdf");
    expect(chip.textContent).toContain("PDF");
    expect(screen.queryByText("0B")).toBeNull();
  });

  it("shows no size text for an unknown-size native file without an extension", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/docs/README"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [], [fileItem("README")]);

    const chip = await screen.findByTitle("/Users/me/docs/README");
    expect(chip.querySelector(".wbc-att-meta")).toBeNull();
    expect(screen.queryByText("0B")).toBeNull();
  });

  it("attaches a folder path as an inline pill", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/project/docs/"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;
    const ta = container.querySelector("textarea") as HTMLTextAreaElement;

    drop(root, [makeFile("docs", "", "")]);

    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();
    await waitFor(() => expect(ta.value).toContain(tokenOf("docs")));
    const pill = container.querySelector(".wbc-pill")!;
    expect(pill.textContent).toContain("docs/");
    expect(container.querySelectorAll(".wbc-att")).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(chatApi.chatSay).toHaveBeenCalledWith("s1", "/Users/me/project/docs/", [], undefined, undefined));
  });

  it("gives an image path the dropped File's thumbnail", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/pics/shot.png"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    drop(root, [makeFile("shot.png", "png", "image/png")]);

    expect(workbenchApi.uploadWorkbenchDrops).not.toHaveBeenCalled();
    const img = await screen.findByAltText("shot.png");
    expect(img.getAttribute("src")).toBe("blob:test-1");
  });

  it("clears a stale native drag when the drop has no files", async () => {
    nativeDrag().lanaNativeDrag = { paths: ["/Users/me/stale.txt"], at: Date.now() };
    const { container } = renderPane();
    const root = container.querySelector(".wbc")!;

    fireEvent.drop(root, { dataTransfer: { files: [], types: ["text/plain"] } });

    expect(nativeDrag().lanaNativeDrag).toBeNull();
  });
});
