import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCSRF } from "./client";
import {
  sendToRoom,
  uploadRoomAttachments,
} from "./rooms";
import type { UploadRoomAttachmentsResponse } from "./rooms";

function response(status: number, body: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => (body === null ? "" : JSON.stringify(body)),
  } as Response;
}

describe("api/rooms first-message attachments (1B)", () => {
  const fetchMock = vi.fn();

  beforeEach(() => {
    vi.stubGlobal("fetch", fetchMock);
    setCSRF("csrf-1");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    setCSRF("");
  });

  it("uploads to the room endpoint with optional new_topic and project fields", async () => {
    const file = new File(["%PDF"], "report.pdf", { type: "application/pdf" });
    const body: UploadRoomAttachmentsResponse = {
      session_id: "s_new",
      created: true,
      attachments: [
        {
          path: "attachments/2026-12-21/report.pdf",
          name: "report.pdf",
          media_type: "application/pdf",
          size: 4,
        },
      ],
    };
    fetchMock.mockResolvedValueOnce(response(200, body));

    const result = await uploadRoomAttachments("dana team", [file], {
      newTopic: true,
      project: "postmen",
    });

    expect(result).toEqual(body);
    const [path, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(path).toBe("/v1/rooms/dana%20team/attachments");
    expect(init.method).toBe("POST");
    const form = init.body as FormData;
    expect(form).toBeInstanceOf(FormData);
    const sent = form.get("files") as File;
    expect(sent.name).toBe("report.pdf");
    expect(sent.type).toBe("application/pdf");
    expect(form.get("new_topic")).toBe("true");
    expect(form.get("project")).toBe("postmen");
  });

  it("sends an empty project field for a no-project room and keeps project omitted when unset", async () => {
    const file = new File(["%PDF"], "report.pdf", { type: "application/pdf" });
    fetchMock
      .mockResolvedValueOnce(
        response(200, { session_id: "s_new", created: false, attachments: [] })
      )
      .mockResolvedValueOnce(
        response(200, { session_id: "s_new", created: false, attachments: [] })
      );

    const first = new AbortController();
    await uploadRoomAttachments("dana", [file], {
      project: "",
      signal: first.signal,
    });
    const firstForm = fetchMock.mock.calls[0]?.[1]?.body as FormData;
    expect(firstForm.get("project")).toBe("");
    expect(firstForm.get("new_topic")).toBeNull();
    expect(fetchMock.mock.calls[0]?.[1]?.signal).toBe(first.signal);

    await uploadRoomAttachments("dana", [file]);
    const secondForm = fetchMock.mock.calls[1]?.[1]?.body as FormData;
    expect(secondForm.get("project")).toBeNull();
    expect(secondForm.get("new_topic")).toBeNull();
  });

  it("sends session_id with a room message for a no-project conversation", async () => {
    fetchMock.mockResolvedValueOnce(
      response(200, { session_id: "s_new", created: false, turn: "started" })
    );
    await sendToRoom("dana", { text: "hello", session_id: "s_new" });
    expect(fetchMock).toHaveBeenCalledWith(
      "/v1/rooms/dana/messages",
      expect.objectContaining({
        body: JSON.stringify({ text: "hello", session_id: "s_new" }),
      })
    );
  });
});
