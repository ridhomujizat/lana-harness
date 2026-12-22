import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCSRF } from "./client";
import {
  getAgentOverview,
  listRooms,
  openRoomsStream,
  sendToRoom,
  uploadRoomAttachments,
} from "./rooms";
import type { RoomRow, UploadRoomAttachmentsResponse } from "./rooms";
import { getAgentAvatar, resetAvatarStore } from "../lib/avatar-store";
import { sampleAvatar } from "../test/pixel-sample";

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

function avatarRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    avatar: sampleAvatar("#111111"),
    avatar_source: "saved",
    members: [],
    lead: "",
    presence: { state: "online", label: "Online", since: 0, session_id: "" },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 1000,
    ...overrides,
  };
}

function eventsResponse(body: string): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream({
    start(controller) {
      controller.enqueue(encoder.encode(body));
      controller.close();
    },
  });
  return { ok: true, status: 200, body: stream } as unknown as Response;
}

describe("api/rooms avatar store by device", () => {
  const fetchMock = vi.fn();

  beforeEach(() => {
    vi.stubGlobal("fetch", fetchMock);
    setCSRF("csrf-1");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    setCSRF("");
    resetAvatarStore();
  });

  it("listRooms fills only the entries of the requested device", async () => {
    fetchMock
      .mockResolvedValueOnce(
        response(200, { rooms: [avatarRoom({ color: "#0000ff", avatar: sampleAvatar("#111111") })] })
      )
      .mockResolvedValueOnce(
        response(200, { rooms: [avatarRoom({ color: "#ff0000", avatar: sampleAvatar("#222222") })] })
      );

    await listRooms();
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");

    await listRooms("laptop-b");
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/v1/devices/laptop-b/api/rooms");
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#ff0000");
  });

  it("getAgentOverview fills only the entry of the requested device", async () => {
    fetchMock.mockResolvedValueOnce(
      response(200, {
        name: "dana",
        color: "#ff0000",
        avatar: sampleAvatar("#222222"),
        avatar_source: "saved",
      })
    );
    await getAgentOverview("dana", "laptop-b");
    expect(getAgentAvatar("dana")).toBeUndefined();
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#ff0000");
  });

  it("rooms stream events fill only the handler's device entries", async () => {
    const localRooms = avatarRoom({ color: "#0000ff", avatar: sampleAvatar("#111111") });
    const remoteRooms = avatarRoom({ color: "#ff0000", avatar: sampleAvatar("#222222") });
    fetchMock
      .mockResolvedValueOnce(
        eventsResponse(
          "event: rooms\ndata: " +
            JSON.stringify({ rooms: [localRooms] }) +
            "\n\nevent: room\ndata: " +
            JSON.stringify({ ...localRooms, color: "#00ff00" }) +
            "\n\n"
        )
      )
      .mockResolvedValueOnce(
        eventsResponse(
          "event: rooms\ndata: " +
            JSON.stringify({ rooms: [remoteRooms] }) +
            "\n\nevent: room\ndata: " +
            JSON.stringify({ ...remoteRooms, color: "#00ffff" }) +
            "\n\n"
        )
      );

    const localOnRooms = vi.fn();
    const localOnRoom = vi.fn();
    const localStream = openRoomsStream({
      onRooms: localOnRooms,
      onRoom: localOnRoom,
    });
    await vi.waitFor(() => expect(localOnRoom).toHaveBeenCalled());
    localStream.close();

    const remoteOnRooms = vi.fn();
    const remoteOnRoom = vi.fn();
    const remoteStream = openRoomsStream({
      device: "laptop-b",
      onRooms: remoteOnRooms,
      onRoom: remoteOnRoom,
    });
    await vi.waitFor(() => expect(remoteOnRoom).toHaveBeenCalled());
    remoteStream.close();

    expect(getAgentAvatar("dana")?.color).toBe("#00ff00");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#00ffff");
  });
});
