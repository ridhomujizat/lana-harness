import { describe, expect, it } from "vitest";
import type { RoomRow } from "../api/rooms";
import { projectChatLink } from "./project-chat-link";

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
      label: "Online",
      since: 0,
      session_id: "s1",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

describe("project chat link", () => {
  it("returns null without presence.project", () => {
    expect(projectChatLink(room())).toBeNull();
    expect(
      projectChatLink(
        room({
          presence: {
            state: "working",
            label: "Working",
            since: 1,
            session_id: "s1",
            project: "",
          },
        })
      )
    ).toBeNull();
  });

  it("builds the local project chat link with every part encoded", () => {
    const link = projectChatLink(
      room({
        name: "a b/c",
        presence: {
          state: "working",
          label: "Working",
          since: 1,
          session_id: "s 1+2",
          project: "p/1 x",
        },
      })
    );
    expect(link).toBe(
      "#/projects/p%2F1%20x/chats/a%20b%2Fc?session=s%201%2B2"
    );
  });

  it("builds the remote project chat link with the device prefix encoded", () => {
    const link = projectChatLink(
      room({
        name: "a b",
        device: "dev 1",
        presence: {
          state: "working",
          label: "Working",
          since: 1,
          session_id: "s 1",
          project: "p/1",
        },
      })
    );
    expect(link).toBe(
      "#/chats/dev%201~a%20b?project=p%2F1&session=s%201"
    );
  });

  it("opens the root chat for a local child session", () => {
    const link = projectChatLink(
      room({
        name: "coder",
        presence: {
          state: "working",
          label: "Working",
          since: 1,
          session_id: "child-1",
          project: "p1",
          project_agent: "lana",
          project_session_id: "root-1",
        },
      })
    );
    expect(link).toBe("#/projects/p1/chats/lana?session=root-1");
  });

  it("opens the root chat for a remote child session", () => {
    const link = projectChatLink(
      room({
        name: "coder",
        device: "laptop2",
        presence: {
          state: "working",
          label: "Working",
          since: 1,
          session_id: "child-1",
          project: "p1",
          project_agent: "lana",
          project_session_id: "root-1",
        },
      })
    );
    expect(link).toBe(
      "#/chats/" + encodeURIComponent("laptop2~lana") + "?project=p1&session=root-1"
    );
  });

  it("falls back to the row name and session id without root fields", () => {
    const link = projectChatLink(
      room({
        name: "dana",
        presence: {
          state: "working",
          label: "Working",
          since: 1,
          session_id: "s1",
          project: "p1",
        },
      })
    );
    expect(link).toBe("#/projects/p1/chats/dana?session=s1");
  });
});
