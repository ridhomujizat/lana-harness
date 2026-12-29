import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

/* 1B: first-message attachments. The room timeline is rendered without a web
   session, so the room endpoint establishes the session on Send. The API
   client is mocked like the other view tests. */
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(async () => ({ read_at: 0 })),
    uploadRoomAttachments: vi.fn(),
  };
});
vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn() };
});
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});
vi.mock("../api/secret-requests", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/secret-requests")>();
  return { ...actual, saveSecretRequest: vi.fn(), cancelSecretRequest: vi.fn() };
});
vi.mock("../api/attachments", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/attachments")>();
  return { ...actual, uploadAttachments: vi.fn() };
});

import { uploadAttachments } from "../api/attachments";
import type { UploadedAttachment } from "../api/attachments";
import { ApiError, openStream } from "../api/client";
import {
  openRoomsStream,
  roomSegments,
  sendToRoom,
  uploadRoomAttachments,
} from "../api/rooms";
import type {
  RoomRow,
  UploadRoomAttachmentsResponse,
} from "../api/rooms";
import { listEvents } from "../api/sessions";
import { RoomView } from "./room-timeline";

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Active 2 min ago",
      since: 0,
      session_id: "",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function uploaded(name: string, path: string): UploadedAttachment {
  return {
    path,
    name,
    media_type: "application/pdf",
    size: 3,
  };
}

function pdf(name: string): File {
  return new File(["%PDF"], name, { type: "application/pdf" });
}

function fileInputOf(container: HTMLElement): HTMLInputElement {
  const input = container.querySelector('input[type="file"]');
  if (!input) {
    throw new Error("no file input found");
  }
  return input as HTMLInputElement;
}

beforeEach(() => {
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_new",
    created: true,
    turn: "started",
    turn_id: "t1",
  });
  vi.mocked(openStream).mockImplementation(() => ({ close: () => {} }));
  vi.mocked(openRoomsStream).mockImplementation(() => ({ close: () => {} }));
  vi.mocked(uploadAttachments).mockResolvedValue([]);
  vi.mocked(uploadRoomAttachments).mockResolvedValue({
    session_id: "s_new",
    created: true,
    attachments: [],
  });
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("First-message attachments (1B)", () => {
  it("uploads through the room and sends with the returned session_id", async () => {
    const report = pdf("report.pdf");
    vi.mocked(uploadRoomAttachments).mockResolvedValue({
      session_id: "s_new",
      created: true,
      attachments: [
        uploaded("report.pdf", "attachments/2026-12-21/report.pdf"),
      ],
    });
    vi.mocked(sendToRoom).mockResolvedValue({
      session_id: "s_new",
      created: false,
      turn: "started",
      turn_id: "t1",
    });

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;

    fireEvent.change(fileInputOf(container), { target: { files: [report] } });
    expect(await screen.findByText("report.pdf")).toBeTruthy();
    expect(vi.mocked(uploadRoomAttachments)).not.toHaveBeenCalled();
    expect(vi.mocked(uploadAttachments)).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: "Summarize this PDF" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    const uploadCall = vi.mocked(uploadRoomAttachments).mock.calls[0];
    expect(uploadCall?.[0]).toBe("dana");
    expect(uploadCall?.[1]).toEqual([report]);
    expect(uploadCall?.[2]).toEqual(
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    );
    expect(vi.mocked(uploadAttachments)).not.toHaveBeenCalled();
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Summarize this PDF",
      attachments: ["attachments/2026-12-21/report.pdf"],
      session_id: "s_new",
      project: "",
    });
    const uploadOrder =
      vi.mocked(uploadRoomAttachments).mock.invocationCallOrder[0] ?? 0;
    const sendOrder = vi.mocked(sendToRoom).mock.invocationCallOrder[0] ?? 0;
    expect(uploadOrder).toBeLessThan(sendOrder);
  });

  it("uploads the second file through the session endpoint", async () => {
    const first = pdf("first.pdf");
    const second = pdf("second.pdf");
    vi.mocked(uploadRoomAttachments).mockResolvedValue({
      session_id: "s_new",
      created: true,
      attachments: [uploaded("first.pdf", "attachments/first.pdf")],
    });
    vi.mocked(uploadAttachments).mockResolvedValue([
      uploaded("second.pdf", "attachments/second.pdf"),
    ]);

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), {
      target: { files: [first, second] },
    });
    await screen.findByText("first.pdf");
    fireEvent.change(input, { target: { value: "Both please" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadRoomAttachments).mock.calls[0]?.[1]).toEqual([first]);
    expect(vi.mocked(uploadAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments).mock.calls[0]?.[0]).toBe("s_new");
    expect(vi.mocked(uploadAttachments).mock.calls[0]?.[1]).toEqual([second]);
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Both please",
      attachments: ["attachments/first.pdf", "attachments/second.pdf"],
      session_id: "s_new",
      project: "",
    });
  });

  it("makes no upload request when the file is removed before Send", async () => {
    const report = pdf("report.pdf");
    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;

    fireEvent.change(fileInputOf(container), { target: { files: [report] } });
    await screen.findByText("report.pdf");
    fireEvent.click(screen.getByRole("button", { name: "Remove report.pdf" }));
    await waitFor(() => {
      expect(container.querySelectorAll(".attach-chip")).toHaveLength(0);
    });
    expect(vi.mocked(uploadRoomAttachments)).not.toHaveBeenCalled();
    expect(vi.mocked(uploadAttachments)).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: "Just text" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
        text: "Just text",
        project: "",
      });
    });
    expect(vi.mocked(uploadRoomAttachments)).not.toHaveBeenCalled();
    expect(vi.mocked(uploadAttachments)).not.toHaveBeenCalled();
  });

  it("keeps the text and every file and does not send when an upload fails", async () => {
    const first = pdf("first.pdf");
    const second = pdf("second.pdf");
    vi.mocked(uploadRoomAttachments).mockResolvedValue({
      session_id: "s_new",
      created: true,
      attachments: [uploaded("first.pdf", "attachments/first.pdf")],
    });
    vi.mocked(uploadAttachments).mockRejectedValue(
      new ApiError(413, "file_too_large", "file too large", [])
    );

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), {
      target: { files: [first, second] },
    });
    await screen.findByText("first.pdf");
    fireEvent.change(input, { target: { value: "Check both" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(
      await screen.findByText("Upload failed · file too large")
    ).toBeTruthy();
    expect(
      screen.getByText(
        "Not sent yet. Retry or remove the failed file, then press Send. Your text is kept."
      )
    ).toBeTruthy();
    expect(input.value).toBe("Check both");
    expect(container.querySelectorAll(".attach-chip")).toHaveLength(2);
    expect(container.querySelector(".attach-chip.is-failed")).not.toBeNull();
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments).mock.calls[0]?.[0]).toBe("s_new");
    expect(vi.mocked(uploadAttachments).mock.calls[0]?.[1]).toEqual([second]);
  });

  it("Retry uploads the failed file only, then Send sends once", async () => {
    const first = pdf("first.pdf");
    const second = pdf("second.pdf");
    vi.mocked(uploadRoomAttachments).mockResolvedValue({
      session_id: "s_new",
      created: true,
      attachments: [uploaded("first.pdf", "attachments/first.pdf")],
    });
    vi.mocked(uploadAttachments)
      .mockRejectedValueOnce(
        new ApiError(413, "file_too_large", "file too large", [])
      )
      .mockResolvedValueOnce([
        uploaded("second.pdf", "attachments/second.pdf"),
      ]);
    vi.mocked(sendToRoom).mockResolvedValue({
      session_id: "s_new",
      created: false,
      turn: "started",
      turn_id: "t1",
    });

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), {
      target: { files: [first, second] },
    });
    await screen.findByText("first.pdf");
    fireEvent.change(input, { target: { value: "Check both" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await screen.findByText("Upload failed · file too large");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(
      await screen.findByText(
        "Both files uploaded. Press Send to send your message."
      )
    ).toBeTruthy();
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments)).toHaveBeenCalledTimes(2);
    expect(vi.mocked(uploadAttachments).mock.calls[1]?.[0]).toBe("s_new");
    expect(vi.mocked(uploadAttachments).mock.calls[1]?.[1]).toEqual([second]);

    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments)).toHaveBeenCalledTimes(2);
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Check both",
      attachments: ["attachments/first.pdf", "attachments/second.pdf"],
      session_id: "s_new",
      project: "",
    });
    await waitFor(() => {
      expect(container.querySelectorAll(".attach-chip")).toHaveLength(0);
    });
  });

  it("sends once when Send is clicked twice while the upload runs", async () => {
    const report = pdf("report.pdf");
    let resolveUpload: (value: UploadRoomAttachmentsResponse) => void = () => {};
    vi.mocked(uploadRoomAttachments).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveUpload = resolve;
        })
    );

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), { target: { files: [report] } });
    await screen.findByText("report.pdf");
    fireEvent.change(input, { target: { value: "Once only" } });

    const send = screen.getByRole("button", { name: "Send message" });
    fireEvent.click(send);
    fireEvent.click(send);

    expect(await screen.findByText("Uploading…")).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Send message" }) as HTMLButtonElement)
        .disabled
    ).toBe(true);
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);

    resolveUpload({
      session_id: "s_new",
      created: true,
      attachments: [uploaded("report.pdf", "attachments/report.pdf")],
    });
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Once only",
      attachments: ["attachments/report.pdf"],
      session_id: "s_new",
      project: "",
    });
  });

  it("Cancel upload aborts the request and drops that file", async () => {
    const report = pdf("report.pdf");
    let aborted = false;
    vi.mocked(uploadRoomAttachments).mockImplementation(
      (_name, _files, opts) =>
        new Promise((_resolve, reject) => {
          opts?.signal?.addEventListener("abort", () => {
            aborted = true;
            reject(new DOMException("Aborted", "AbortError"));
          });
        })
    );

    const { container } = render(<RoomView room={room()} project="" />);
    await screen.findByLabelText("Message dana");
    fireEvent.change(fileInputOf(container), { target: { files: [report] } });
    await screen.findByText("report.pdf");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(await screen.findByText("Uploading…")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel upload" }));
    await waitFor(() => {
      expect(container.querySelectorAll(".attach-chip")).toHaveLength(0);
    });
    expect(aborted).toBe(true);
    expect(vi.mocked(uploadAttachments)).not.toHaveBeenCalled();
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
  });

  it("keeps the text and does not send when a file is cancelled during the upload", async () => {
    const report = pdf("report.pdf");
    vi.mocked(uploadRoomAttachments).mockImplementation(
      (_name, _files, opts) =>
        new Promise((_resolve, reject) => {
          opts?.signal?.addEventListener("abort", () => {
            reject(new DOMException("Aborted", "AbortError"));
          });
        })
    );

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), { target: { files: [report] } });
    await screen.findByText("report.pdf");
    fireEvent.change(input, { target: { value: "Summarize my PDF" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(await screen.findByText("Uploading…")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel upload" }));

    expect(
      await screen.findByText(
        "Upload cancelled. Your message was not sent. Press Send to send it without that file."
      )
    ).toBeTruthy();
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(input.value).toBe("Summarize my PDF");
    expect(container.querySelectorAll(".attach-chip")).toHaveLength(0);
    const send = screen.getByRole("button", {
      name: "Send message",
    }) as HTMLButtonElement;
    expect(send.disabled).toBe(false);

    fireEvent.click(send);
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Summarize my PDF",
      project: "",
    });
  });

  it("keeps the other file and waits for Send when one of two files is cancelled", async () => {
    const first = pdf("first.pdf");
    const second = pdf("second.pdf");
    vi.mocked(uploadRoomAttachments).mockResolvedValue({
      session_id: "s_new",
      created: true,
      attachments: [uploaded("first.pdf", "attachments/first.pdf")],
    });
    let aborted = false;
    vi.mocked(uploadAttachments).mockImplementation(
      (_session, _files, opts) =>
        new Promise((_resolve, reject) => {
          opts?.signal?.addEventListener("abort", () => {
            aborted = true;
            reject(new DOMException("Aborted", "AbortError"));
          });
        })
    );

    const { container } = render(<RoomView room={room()} project="" />);
    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(fileInputOf(container), {
      target: { files: [first, second] },
    });
    await screen.findByText("first.pdf");
    fireEvent.change(input, { target: { value: "Both please" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(await screen.findByText("Uploaded")).toBeTruthy();
    expect(await screen.findByText("Uploading…")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel upload" }));

    expect(
      await screen.findByText(
        "Upload cancelled. Your message was not sent. Press Send to send it without that file."
      )
    ).toBeTruthy();
    expect(aborted).toBe(true);
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(container.querySelectorAll(".attach-chip")).toHaveLength(1);
    expect(input.value).toBe("Both please");

    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(uploadRoomAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(uploadAttachments)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
      text: "Both please",
      attachments: ["attachments/first.pdf"],
      session_id: "s_new",
      project: "",
    });
  });
});
