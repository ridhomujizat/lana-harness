import { afterEach, describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import type { RoomRow } from "../api/rooms";
import { rememberAvatars, resetAvatarStore } from "../lib/avatar-store";
import { sampleAvatar } from "../test/pixel-sample";
import { RoomListRow } from "./room-list-row";

/* The chats list rows render outside RoomView's SessionDeviceContext, so each
   row passes its own device to the avatar. */

function row(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "default",
    kind: "agent",
    title: "Chat",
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

afterEach(() => {
  resetAvatarStore();
});

describe("RoomListRow device avatars", () => {
  it("renders the remote sprite for a remote default and the local one for local default", () => {
    rememberAvatars([
      { name: "default", avatar: sampleAvatar("#111111"), color: "#111111" },
    ]);
    rememberAvatars(
      [{ name: "default", avatar: sampleAvatar("#222222"), color: "#222222" }],
      "laptop-b"
    );

    const local = render(<RoomListRow row={row()} colors={{}} />);
    const localSprite = local.container.querySelector(".av svg.px-sprite");
    expect(localSprite).not.toBeNull();
    expect(localSprite?.innerHTML).toContain("#111111");
    expect(localSprite?.innerHTML).not.toContain("#222222");

    const remote = render(
      <RoomListRow row={row({ device: "laptop-b", deviceName: "Laptop B" })} colors={{}} />
    );
    const remoteSprite = remote.container.querySelector(".av svg.px-sprite");
    expect(remoteSprite).not.toBeNull();
    expect(remoteSprite?.innerHTML).toContain("#222222");
    expect(remoteSprite?.innerHTML).not.toContain("#111111");
  });
});
