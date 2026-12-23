import { afterEach, describe, expect, it } from "vitest";
import {
  getAgentAvatar,
  rememberAvatar,
  rememberAvatars,
  resetAvatarStore,
  setAgentAvatar,
} from "./avatar-store";
import { sampleAvatar } from "../test/pixel-sample";

/* Spec 62 / spec 95: the shared avatar store keeps local and linked-laptop
   entries apart, so an agent on a remote laptop never shadows a local agent of
   the same name. */

afterEach(() => {
  resetAvatarStore();
});

describe("avatar store device isolation", () => {
  it("keeps the same name stored locally and on a linked laptop apart", () => {
    rememberAvatars([
      { name: "dana", avatar: sampleAvatar("#111111"), color: "#0000ff", avatar_source: "saved" },
    ]);
    rememberAvatars(
      [
        { name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000", avatar_source: "saved" },
      ],
      "laptop-b"
    );

    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#ff0000");
  });

  it("never lets a remote write change the local entry and the reverse", () => {
    rememberAvatars([{ name: "dana", avatar: sampleAvatar("#111111"), color: "#0000ff" }]);
    rememberAvatars(
      [{ name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000" }],
      "laptop-b"
    );

    rememberAvatars(
      [{ name: "dana", avatar: sampleAvatar("#333333"), color: "#00ff00" }],
      "laptop-b"
    );
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#00ff00");

    rememberAvatars([{ name: "dana", avatar: sampleAvatar("#444444"), color: "#000000" }]);
    expect(getAgentAvatar("dana")?.color).toBe("#000000");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#00ff00");
  });

  it("does not read remote entries as local or local entries as remote", () => {
    rememberAvatar(
      { name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000" },
      "laptop-b"
    );
    expect(getAgentAvatar("dana")).toBeUndefined();
    expect(getAgentAvatar("dana", "laptop-c")).toBeUndefined();

    rememberAvatar({ name: "lana", avatar: sampleAvatar("#111111"), color: "#0000ff" });
    expect(getAgentAvatar("lana", "laptop-b")).toBeUndefined();
  });

  it("treats an explicit empty device as local", () => {
    rememberAvatar(
      { name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000" },
      "laptop-b"
    );
    rememberAvatar(
      { name: "dana", avatar: sampleAvatar("#111111"), color: "#0000ff" },
      ""
    );
    expect(getAgentAvatar("dana", "")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#ff0000");
  });

  it("keeps setAgentAvatar local-only", () => {
    rememberAvatars(
      [{ name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000" }],
      "laptop-b"
    );
    setAgentAvatar("dana", sampleAvatar("#111111"), "#0000ff");
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", "laptop-b")?.color).toBe("#ff0000");
  });

  it("clears local and remote entries on reset", () => {
    rememberAvatars([{ name: "dana", avatar: sampleAvatar("#111111"), color: "#0000ff" }]);
    rememberAvatars(
      [{ name: "dana", avatar: sampleAvatar("#222222"), color: "#ff0000" }],
      "laptop-b"
    );
    resetAvatarStore();
    expect(getAgentAvatar("dana")).toBeUndefined();
    expect(getAgentAvatar("dana", "laptop-b")).toBeUndefined();
  });
});
