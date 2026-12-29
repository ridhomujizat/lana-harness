import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

const onlineState = {
  devices: [] as Array<{ id: string; name: string; status: "online" | "offline"; features: string[] }>,
  listeners: new Set<() => void>(),
};

function setOnlineDevices(
  next: Array<{ id: string; name: string; status: "online" | "offline"; features: string[] }>
) {
  onlineState.devices = next;
  for (const listener of onlineState.listeners) {
    listener();
  }
}

vi.mock("../api/devices", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/devices")>();
  return {
    ...actual,
    getOnlineDevicesSnapshot: () => onlineState.devices,
    subscribeOnlineDevices: (listener: () => void) => {
      onlineState.listeners.add(listener);
      return () => {
        onlineState.listeners.delete(listener);
      };
    },
    hasDeviceFeature: (device: { features?: string[] }, feature: string) =>
      Array.isArray(device.features) && device.features.includes(feature),
  };
});

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(),
  };
});

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn(), request: vi.fn() };
});

vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});

vi.mock("../api/approvals", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/approvals")>();
  return {
    ...actual,
    answerApproval: vi.fn(),
    sendApprovalCode: vi.fn(),
  };
});

vi.mock("../api/questions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/questions")>();
  return {
    ...actual,
    answerQuestion: vi.fn(),
    skipAllQuestions: vi.fn(),
  };
});

vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, cancelTurn: vi.fn() };
});

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn().mockResolvedValue([]) };
});

vi.mock("../api/secret-requests", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/secret-requests")>();
  return {
    ...actual,
    saveSecretRequest: vi.fn(),
    cancelSecretRequest: vi.fn(),
  };
});

import { answerApproval, sendApprovalCode } from "../api/approvals";
import { ApiError, openStream, request } from "../api/client";
import type { StreamHandlers } from "../api/client";
import { listRooms, markRoomRead, openRoomsStream, roomSegments } from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { answerQuestion, skipAllQuestions } from "../api/questions";
import { cancelSecretRequest, saveSecretRequest } from "../api/secret-requests";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { cancelTurn } from "../api/turns";
import { ApprovalCard } from "./approval";
import { ChatsPage } from "./chats";
import { AgentFiles } from "./message-files";
import { patchRoom, resetRoomsStore, useRooms } from "./presence";
import { RoomView } from "./room-timeline";
import { SecretRequestCard, useSecretRequest } from "./secret-request";
import { storedAttachments } from "./session";
import { SessionDeviceContext } from "./session-device";
import { renderHook } from "@testing-library/react";

const DEVICE_ID = "d_91be04aa";
const DEVICE_NAME = "NixOS laptop";

function makeRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Online",
      since: 0,
      session_id: "",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 1000,
    ...overrides,
  };
}

function makeSegment(overrides: Partial<Segment> = {}): Segment {
  return {
    session_id: "s_web",
    channel: "web",
    address: "owner",
    created_at: 5000,
    updated_at: 6000,
    turn_count: 1,
    status: "idle",
    ...overrides,
  };
}

let lastStreamHandlers: StreamHandlers | null = null;

beforeEach(() => {
  vi.clearAllMocks();
  lastStreamHandlers = null;
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  vi.mocked(openRoomsStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(openStream).mockImplementation((_id, handlers) => {
    lastStreamHandlers = handlers || null;
    return { close: vi.fn() };
  });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(request).mockRejectedValue(new Error("unused"));
  vi.mocked(answerApproval).mockResolvedValue({ outcome: "allowed_once" });
  vi.mocked(sendApprovalCode).mockResolvedValue({ sent_to: 1 });
  vi.mocked(answerQuestion).mockResolvedValue({ outcome: "answered" });
  vi.mocked(skipAllQuestions).mockResolvedValue({ outcome: "skipped" });
  vi.mocked(cancelTurn).mockResolvedValue({ turn: "t1" });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Remote chats Round 5 regressions", () => {
  it("routes storedAttachments and AgentFiles URLs through the linked device proxy", () => {
    const remote = storedAttachments(
      "s_web",
      [{ path: "demo.png", mediaType: "image/png" }],
      DEVICE_ID
    );
    expect(remote[0]?.src).toBe(
      `/v1/devices/${DEVICE_ID}/api/sessions/s_web/attachments/demo.png`
    );

    const local = storedAttachments("s_web", [{ path: "demo.png", mediaType: "image/png" }]);
    expect(local[0]?.src).toBe("/v1/sessions/s_web/attachments/demo.png");

    const files = [
      {
        key: "img-1",
        path: "demo.png",
        name: "demo.png",
        mediaType: "image/png",
        size: 120,
        caption: "Screenshot",
        at: 1700000000,
      },
      {
        key: "doc-1",
        path: "report.pdf",
        name: "report.pdf",
        mediaType: "application/pdf",
        size: 512,
        caption: "Report",
        at: 1700000000,
      },
    ];

    const { container, rerender } = render(
      <SessionDeviceContext.Provider value={DEVICE_ID}>
        <AgentFiles sessionId="s_web" files={files} sender="Dana" />
      </SessionDeviceContext.Provider>
    );

    expect(container.querySelector("img")?.getAttribute("src")).toBe(
      `/v1/devices/${DEVICE_ID}/api/sessions/s_web/attachments/demo.png`
    );
    expect(container.querySelector("a.mf-card-download")?.getAttribute("href")).toBe(
      `/v1/devices/${DEVICE_ID}/api/sessions/s_web/attachments/report.pdf`
    );

    rerender(<AgentFiles sessionId="s_web" files={files} sender="Dana" />);
    expect(container.querySelector("img")?.getAttribute("src")).toBe(
      "/v1/sessions/s_web/attachments/demo.png"
    );
    expect(container.querySelector("a.mf-card-download")?.getAttribute("href")).toBe(
      "/v1/sessions/s_web/attachments/report.pdf"
    );
  });

  it("keeps an open remote chat readable with disabled composer when its laptop goes offline", async () => {
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);

    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [makeRoom({ name: "dana", title: "Remote ops" })];
      }
      return [makeRoom({ name: "lana", title: "Local lead" })];
    });
    vi.mocked(roomSegments).mockImplementation(async (name: string, _opts?: unknown, device?: string) => ({
      segments: [makeSegment({ session_id: device === DEVICE_ID && name === "dana" ? "s_remote" : "s_local" })],
      has_more: false,
    }));
    vi.mocked(listEvents).mockImplementation(async (sessionId: string) => {
      if (sessionId === "s_remote") {
        return {
          events: [
            {
              seq: 1,
              kind: "user/message",
              created_at: 1000,
              turn_id: "t1",
              payload: {
                content: [
                  { type: "text", text: "hello from nixos" },
                  { type: "image", path: "demo.png", media_type: "image/png" },
                ],
              },
            } as SessionEvent,
          ],
          last_seq: 1,
        };
      }
      return {
        events: [
          {
            seq: 1,
            kind: "user/message",
            created_at: 1000,
            turn_id: "t1",
            payload: { content: [{ type: "text", text: "hello locally" }] },
          } as SessionEvent,
        ],
        last_seq: 1,
      };
    });

    const { container, rerender } = render(<ChatsPage roomName={`${DEVICE_ID}~dana`} />);

    await waitFor(() => {
      expect(screen.getByText("hello from nixos")).toBeTruthy();
    });
    expect(container.querySelector(".room-timeline img")?.getAttribute("src")).toBe(
      `/v1/devices/${DEVICE_ID}/api/sessions/s_remote/attachments/demo.png`
    );
    expect(container.querySelector("aside.rooms-list")?.textContent).toContain("dana");

    const streamMock = vi.mocked(openStream);
    // The stream opens after the history shows; count it before going offline.
    await waitFor(() => expect(streamMock).toHaveBeenCalled());
    const segmentsBefore = vi.mocked(roomSegments).mock.calls.length;
    const streamCallsBefore = streamMock.mock.calls.length;

    act(() => {
      setOnlineDevices([]);
    });

    await waitFor(() => {
      expect(screen.getByText(`${DEVICE_NAME} is offline`)).toBeTruthy();
    });
    expect(container.querySelector("aside.rooms-list")?.textContent).not.toContain("Remote ops");
    expect(screen.getByText("hello from nixos")).toBeTruthy();
    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    expect(textarea.disabled).toBe(true);
    const sendButton = screen.getByLabelText("Send message") as HTMLButtonElement;
    expect(sendButton.disabled).toBe(true);
    expect(vi.mocked(roomSegments).mock.calls.length).toBe(segmentsBefore);
    expect(streamMock.mock.calls.length).toBe(streamCallsBefore);

    rerender(<ChatsPage roomName="lana" />);
    await waitFor(() => {
      expect(screen.queryByText(`${DEVICE_NAME} is offline`)).toBeNull();
      expect(screen.getByText("hello locally")).toBeTruthy();
    });
    expect(screen.queryByText("hello from nixos")).toBeNull();
  });

  it("routes approval, approval code, questions, stop, and child session events to the remote device", async () => {
    const remoteRoom = makeRoom({
      name: "dana",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
    });

    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_remote", status: "running" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (sessionId: string) => {
      if (sessionId === "s_remote") {
        return {
          events: [
            {
              seq: 1,
              kind: "assistant/message",
              created_at: 1000,
              turn_id: "t1",
              payload: {
                source: "agent",
                child_session_id: "s_child",
                content: [{ type: "text", text: "delegated" }],
              },
            } as SessionEvent,
          ],
          last_seq: 1,
        };
      }
      return { events: [], last_seq: 0 };
    });

    render(<RoomView room={remoteRoom} project="" />);

    await waitFor(() => {
      expect(listEvents).toHaveBeenCalledWith("s_child", 0, { view: "chat" }, DEVICE_ID);
    });
    expect(lastStreamHandlers).not.toBeNull();

    // Stop generation uses room.device
    act(() => {
      lastStreamHandlers?.onStatus?.({
        turn_running: true,
      } as never);
    });
    const stopBtn = await screen.findByLabelText("Stop the running turn");
    fireEvent.click(stopBtn);
    await waitFor(() => {
      expect(cancelTurn).toHaveBeenCalledWith("s_remote", DEVICE_ID);
    });

    // Approval answer uses room.device
    act(() => {
      lastStreamHandlers?.onApproval?.({
        request_id: "apr_1",
        tool: "shell_exec",
        argument: "echo hi",
        risk: "high",
        expires_at: Date.now() + 60_000,
      });
    });
    const denyBtn = await screen.findByRole("button", { name: /^Deny$/i });
    fireEvent.click(denyBtn);
    await waitFor(() => {
      expect(answerApproval).toHaveBeenCalledWith("apr_1", "rejected", undefined, undefined, DEVICE_ID);
    });

    // The end of a turn closes a card that nobody answered.
    act(() => {
      lastStreamHandlers?.onApproval?.({
        request_id: "apr_2",
        tool: "shell_exec",
        argument: "echo again",
        risk: "high",
        expires_at: Date.now() + 60_000,
      });
    });
    expect(await screen.findByRole("button", { name: /^Deny$/i })).toBeTruthy();
    act(() => {
      lastStreamHandlers?.onTurn?.({} as never);
    });
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /^Deny$/i })).toBeNull();
    });

    // Question skip uses room.device
    act(() => {
      lastStreamHandlers?.onQuestion?.({
        request_id: "q_1",
        expires_at: Date.now() + 60_000,
        questions: [
          {
            header: "Choice",
            question: "Pick one",
            multi_select: false,
            options: [{ label: "A" }],
          },
        ],
      });
    });
    const skipBtn = await screen.findByRole("button", { name: "Skip all questions" });
    fireEvent.click(skipBtn);
    await waitFor(() => {
      expect(skipAllQuestions).toHaveBeenCalledWith("q_1", DEVICE_ID);
    });

    // Question answer uses room.device
    act(() => {
      lastStreamHandlers?.onQuestion?.({
        request_id: "q_2",
        expires_at: Date.now() + 60_000,
        questions: [
          {
            header: "Choice",
            question: "Pick one",
            multi_select: false,
            options: [{ label: "Alpha" }],
          },
        ],
      });
    });
    const optBtn = await screen.findByText("Alpha");
    fireEvent.click(optBtn);
    await waitFor(() => {
      expect(answerQuestion).toHaveBeenCalledWith(
        "q_2",
        expect.anything(),
        DEVICE_ID
      );
    });

    // Approval verification code uses SessionDeviceContext
    render(
      <SessionDeviceContext.Provider value={DEVICE_ID}>
        <ApprovalCard
          approval={{
            request_id: "apr_block",
            tool: "shell_exec",
            argument: "rm -rf /tmp/demo",
            risk: "high",
            expires_at: Date.now() + 60_000,
            hardline: {
              rule: "destructive",
              tier: "block",
              reason: "Destructive command",
              step_up: "password_or_telegram",
            },
          }}
          onAnswer={vi.fn()}
          onExpire={vi.fn()}
        />
      </SessionDeviceContext.Provider>
    );
    const reviewBtn = await screen.findByRole("button", { name: "Review details" });
    fireEvent.click(reviewBtn);
    const sendCodeBtn = await screen.findByRole("button", { name: /Send code/i });
    fireEvent.click(sendCodeBtn);
    await waitFor(() => {
      expect(sendApprovalCode).toHaveBeenCalledWith("apr_block", DEVICE_ID);
    });
  });

  it("calls cancelTurn against the device proxy path only when device is passed", async () => {
    const actualTurns = await vi.importActual<typeof import("../api/turns")>("../api/turns");
    vi.mocked(request).mockResolvedValue({ turn: "t1" });

    await actualTurns.cancelTurn("s_local");
    expect(request).toHaveBeenLastCalledWith("POST", "/v1/sessions/s_local/cancel");

    await actualTurns.cancelTurn("s_remote", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith(
      "POST",
      `/v1/devices/${DEVICE_ID}/api/sessions/s_remote/cancel`
    );
  });

  it("blocks remote secret submission and instructs entering it on the target laptop", async () => {
    const onSave = vi.fn().mockResolvedValue({ ok: true });
    const onCancel = vi.fn().mockResolvedValue({ ok: true });

    const { container } = render(
      <SessionDeviceContext.Provider value={DEVICE_ID}>
        <SecretRequestCard
          request={{
            request_id: "sec_1",
            name: "OPENAI_API_KEY",
            description: "Needed by remote agent",
            replaces: false,
            expires_at: Date.now() + 60_000,
            outcome: "",
          }}
          agentLabel="Dana"
          remoteDeviceName={DEVICE_NAME}
          onSave={onSave}
          onCancel={onCancel}
        />
      </SessionDeviceContext.Provider>
    );

    expect(screen.getByRole("note").textContent).toContain(
      `Enter this secret directly on ${DEVICE_NAME}.`
    );
    expect((screen.getByLabelText("Value") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Save" }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Cancel" }) as HTMLButtonElement).disabled).toBe(true);

    const form = container.querySelector("form");
    expect(form).not.toBeNull();
    fireEvent.submit(form!);
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onSave).not.toHaveBeenCalled();
    expect(onCancel).not.toHaveBeenCalled();

    const { result } = renderHook(() => useSecretRequest([], undefined, undefined, DEVICE_ID));
    const saveRes = await result.current.save(
      {
        request_id: "sec_1",
        name: "OPENAI_API_KEY",
        description: "",
        replaces: false,
        expires_at: Date.now() + 60_000,
      },
      "sk-dummy"
    );
    const cancelRes = await result.current.cancel({
      request_id: "sec_1",
      name: "OPENAI_API_KEY",
      description: "",
      replaces: false,
      expires_at: Date.now() + 60_000,
    });
    expect(saveRes.ok).toBe(false);
    expect(cancelRes.ok).toBe(false);
    expect(saveSecretRequest).not.toHaveBeenCalled();
    expect(cancelSecretRequest).not.toHaveBeenCalled();
  });

  it("keeps a remote question open on 409 laptop_offline and closes it only on question_closed", async () => {
    const remoteRoom = makeRoom({
      name: "dana",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
    });
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_remote" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
    vi.mocked(skipAllQuestions)
      .mockRejectedValueOnce(new ApiError(409, "laptop_offline", `${DEVICE_NAME} is offline.`))
      .mockRejectedValueOnce(new ApiError(409, "question_closed", "question closed"));

    render(<RoomView room={remoteRoom} project="" />);
    await waitFor(() => {
      expect(lastStreamHandlers).not.toBeNull();
    });

    const questionPayload = {
      request_id: "q_offline",
      expires_at: Date.now() + 60_000,
      questions: [
        {
          header: "Confirm",
          question: "Continue deploy?",
          multi_select: false,
          options: [{ label: "Yes" }],
        },
      ],
    };

    act(() => {
      lastStreamHandlers?.onQuestion?.(questionPayload);
    });
    const skipBtn = await screen.findByRole("button", { name: "Skip all questions" });
    fireEvent.click(skipBtn);

    await waitFor(() => {
      expect(skipAllQuestions).toHaveBeenCalledTimes(1);
    });
    // Still open after laptop_offline 409
    expect(screen.getByText("Continue deploy?")).toBeTruthy();

    // Re-delivered after reconnect -> still visible
    act(() => {
      lastStreamHandlers?.onQuestion?.(questionPayload);
    });
    expect(screen.getByText("Continue deploy?")).toBeTruthy();

    // Closes only when backend reports question_closed
    fireEvent.click(screen.getByRole("button", { name: "Skip all questions" }));
    await waitFor(() => {
      expect(screen.queryByText("Continue deploy?")).toBeNull();
    });
  });

  it("isolates patchRoom and byName when local and remote agents share the same name", async () => {
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [makeRoom({ name: "dana", title: "Remote Dana", unread: 0 })];
      }
      return [makeRoom({ name: "dana", title: "Local Dana", unread: 0 })];
    });

    const { result } = renderHook(() => useRooms());
    await waitFor(() => {
      expect(result.current.rows.length).toBe(2);
    });

    expect(result.current.byName["dana"]?.device).toBeUndefined();
    expect(result.current.byName[`${DEVICE_ID}~dana`]?.device).toBe(DEVICE_ID);

    act(() => {
      patchRoom("dana", { archived_at: 12345 });
    });
    expect(result.current.byName["dana"]?.archived_at).toBe(12345);
    expect(result.current.byName[`${DEVICE_ID}~dana`]?.archived_at).toBeUndefined();

    act(() => {
      patchRoom("dana", { unread: 7 }, DEVICE_ID);
    });
    expect(result.current.byName["dana"]?.unread).toBe(0);
    expect(result.current.byName[`${DEVICE_ID}~dana`]?.unread).toBe(7);
  });
});
