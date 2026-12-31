import { describe, expect, it } from "vitest";
import { mergeItems, type ChatItem } from "../api/workbench-chat";
import { createBlockBuilder, PATH_LINKER, answerPairs, answerText, chatCodePath, chatPathMatches, dedupeTools, filterPending, pathLinkLabel, planTextFor, plainUserText, replyTexts, splitImagePaths, toBlocks, userParts } from "./workbench-chat";
import { modelLabel } from "./workbench-chat-composer";
import { tabKeys } from "./workbench-chat-cards";

const u = (id: string, text: string): ChatItem => ({ id, kind: "user", text });
const a = (id: string, text: string): ChatItem => ({ id, kind: "assistant", text, model: "claude-opus-5-5" });
const t = (id: string, name: string, status: ChatItem["status"] = "done"): ChatItem => ({ id, kind: "tool", name, status, summary: { verb: name, target: "x" } });

describe("mergeItems", () => {
  it("replaces on reset and upserts by id otherwise", () => {
    const first = mergeItems([], { available: true, reset: true, items: [u("1", "hi"), t("2", "Bash", "running")] });
    expect(first.map((i) => i.id)).toEqual(["1", "2"]);
    const next = mergeItems(first, { available: true, items: [t("2", "Bash", "done"), a("3", "ok")] });
    expect(next.map((i) => i.id)).toEqual(["1", "2", "3"]);
    expect(next[1]!.status).toBe("done");
    expect(mergeItems(next, { available: true, reset: true, items: [] })).toEqual([]);
  });
});

describe("toBlocks", () => {
  it("adds one head per turn and groups consecutive tools", () => {
    const blocks = toBlocks([
      u("1", "do it"),
      a("2", "sure"),
      t("3", "Read"),
      t("4", "Edit"),
      a("5", "done"),
      { id: "6", kind: "turn_end", duration_ms: 65000, output_tokens: 1200 },
      u("7", "next"),
      t("8", "Bash"),
    ]);
    expect(blocks.map((b) => b.type)).toEqual(["user", "head", "text", "tools", "text", "turn_end", "user", "head", "tools"]);
    const tools = blocks[3] as { items: ChatItem[] };
    expect(tools.items.map((i) => i.id)).toEqual(["3", "4"]);
    const end = blocks[5] as { text: string };
    expect(end.text).toBe("1m 5s · 1.2k tokens");
  });

  it("puts thinking before a tool into the step list", () => {
    const th = (id: string, text = "hmm"): ChatItem => ({ id, kind: "thinking", text });
    const blocks = toBlocks([u("1", "go"), th("0"), t("2", "Bash"), th("3"), t("4", "Bash"), a("5", ""), th("5b", ""), t("6", "Read"), a("7", "done"), th("7b"), t("8", "Bash")]);
    expect(blocks.map((b) => b.type)).toEqual(["user", "head", "tools", "text", "tools"]);
    expect((blocks[2] as { items: ChatItem[] }).items.map((i) => i.id)).toEqual(["0", "2", "3", "4", "6"]);
    expect((blocks[4] as { key: string; items: ChatItem[] }).items.map((i) => i.id)).toEqual(["7b", "8"]);
  });

  it("keeps thinking that is not between tools", () => {
    const blocks = toBlocks([u("1", "go"), t("2", "Bash"), { id: "3", kind: "thinking", text: "hmm" }]);
    expect(blocks.map((b) => b.type)).toEqual(["user", "head", "tools", "thinking"]);
  });

  it("ignores turn_start and renders Codex commentary without an empty pre-user head", () => {
    const blocks = toBlocks([
      { id: "o1", kind: "turn_start", at: "2026-12-14T15:25:04Z" },
      u("o11", "Create notes.md"),
      { id: "o14", kind: "commentary", text: "I'll create notes.md.", model: "gpt-6.2-astra", at: "2026-12-14T15:25:09Z" },
      { id: "o15", kind: "tool", name: "exec", status: "done", summary: { verb: "Bash", target: "ls" } },
      { id: "o27", kind: "assistant", text: "Created notes.md.", model: "gpt-6.2-astra", at: "2026-12-14T15:25:15Z" },
      { id: "o30", kind: "turn_end", duration_ms: 11000 },
    ]);
    expect(blocks.map((b) => b.type)).toEqual(["user", "head", "text", "tools", "text", "turn_end"]);
    expect((blocks[1] as { model: string }).model).toBe("gpt-6.2-astra");
    expect((blocks[2] as { item: ChatItem }).item.text).toBe("I'll create notes.md.");
  });
});

describe("modelLabel", () => {
  it("shortens Claude model ids", () => {
    expect(modelLabel("claude-opus-5-5")).toBe("Opus 5.5");
    expect(modelLabel("claude-sonnet-5-5[1m]")).toBe("Sonnet 5.5 1M");
    expect(modelLabel("")).toBe("Model");
  });
});

describe("answerText", () => {
  it("pulls the answers out of the tool result", () => {
    expect(answerText('User has answered your questions: "What is your favorite color?"="Blue". You can now continue.')).toBe("Blue");
    expect(answerText("plain")).toBe("plain");
  });
});

describe("dedupeTools", () => {
  it("merges a repeated tool_use", () => {
    const out = dedupeTools([
      { id: "a:0", kind: "plan", tool_use_id: "t1", plan: "# Plan", state: "pending" },
      { id: "b:0", kind: "plan", tool_use_id: "t1", plan: "", state: "rejected" },
      { id: "c:0", kind: "tool", tool_use_id: "t2", name: "Bash", input: { command: "ls" }, status: "running" },
      { id: "d:0", kind: "tool", tool_use_id: "t2", name: "Bash", input: {}, status: "done" },
    ]);
    expect(out.map((i) => i.id)).toEqual(["a:0", "c:0"]);
    expect(out[0]!.plan).toBe("# Plan");
    expect(out[0]!.state).toBe("rejected");
    expect(out[1]!.input).toEqual({ command: "ls" });
    expect(out[1]!.status).toBe("done");
  });
});

describe("planTextFor", () => {
  it("prefers the plan file written just before ExitPlanMode", () => {
    const items: ChatItem[] = [
      { id: "p0", kind: "plan", tool_use_id: "a", plan: "# old" },
      { id: "w1", kind: "tool", name: "Write", input: { file_path: "/x/plans/cozy.md", content: "# new plan" } },
      { id: "p1", kind: "plan", tool_use_id: "b", plan: "# old" },
    ];
    expect(planTextFor(items, items[2]!)).toBe("# new plan");
    expect(planTextFor(items, items[0]!)).toBe("");
  });
});

describe("answerPairs", () => {
  it("splits a multi-question answer", () => {
    const item: ChatItem = { id: "q", kind: "question", answer: 'User has answered your questions: "Pick a color."="Blue", "Pick a size."="Large". You can now continue.' };
    expect(answerPairs(item)).toEqual([["Pick a color.", "Blue"], ["Pick a size.", "Large"]]);
  });
});

describe("tabKeys", () => {
  it("moves between question tabs with arrows", () => {
    expect(tabKeys(0, 2)).toEqual(["right", "right"]);
    expect(tabKeys(3, 1)).toEqual(["left", "left"]);
    expect(tabKeys(1, 1)).toEqual([]);
    expect(tabKeys(-1, 2)).toEqual([]);
  });
});

describe("userParts", () => {
  it("splits pasted text out of a user message", () => {
    const text = 'see this\n\n<pasted_content id="ad5d">\nline one\nline two\n</pasted_content id="ad5d">\nand fix it';
    expect(userParts(text)).toEqual([
      { kind: "text", text: "see this" },
      { kind: "pasted", text: "line one\nline two" },
      { kind: "text", text: "and fix it" },
    ]);
    expect(plainUserText(text)).toBe("see this\n\nline one\nline two\n\nand fix it");
  });

  it("reads a message that is one paste as plain text", () => {
    expect(userParts('\n\n<pasted_content id="2d1b">\nReply OK.\nline two\n</pasted_content id="2d1b">\n')).toEqual([{ kind: "text", text: "Reply OK.\nline two" }]);
  });

  it("keeps a message without pastes whole", () => {
    expect(userParts("hello")).toEqual([{ kind: "text", text: "hello" }]);
  });
});

describe("chat path links", () => {
  it("links paths with a slash in plain text only", () => {
    expect(chatPathMatches("see /tmp/a/c1.png and web/ui/x.tsx:12, not 0.6.0-beta.6 or e.g").map((m) => m.text)).toEqual(["/tmp/a/c1.png", "web/ui/x.tsx:12"]);
    expect(chatPathMatches("visit https://example.com/a/b now")).toEqual([]);
  });

  it("links a code span that is one path or file name", () => {
    expect(chatCodePath("internal/workbench/claudechat/parse.go:462")).toBe("internal/workbench/claudechat/parse.go:462");
    expect(chatCodePath("CHANGELOG.md")).toBe("CHANGELOG.md");
    expect(chatCodePath("0.6.0-beta.6")).toBeNull();
    expect(chatCodePath("git push origin")).toBeNull();
  });
});

describe("PATH_LINKER", () => {
  it("accepts file:// hrefs and rejects the rest", () => {
    expect(PATH_LINKER.url?.("file:///tmp/a%20b.go#L5")).toBe("file:///tmp/a%20b.go#L5");
    expect(PATH_LINKER.url?.("FILE:///tmp/a.go")).toBe("FILE:///tmp/a.go");
    expect(PATH_LINKER.url?.("https://example.com/a")).toBeNull();
    expect(PATH_LINKER.url?.("/tmp/a.go")).toBeNull();
    expect(PATH_LINKER.url?.("javascript:void(0)")).toBeNull();
  });

  it("shows a readable path in the title for file:// links", () => {
    expect(pathLinkLabel("file:///tmp/a%20b.go#L5")).toBe("/tmp/a b.go#L5");
    expect(pathLinkLabel("FILE:///tmp/a%23b.go")).toBe("/tmp/a#b.go");
    expect(pathLinkLabel("file:///tmp/a%ZZ.go")).toBe("/tmp/a%ZZ.go");
    expect(pathLinkLabel("/tmp/a%20b.go")).toBe("/tmp/a%20b.go");
  });
});

describe("replyTexts", () => {
  it("offers a whole-reply copy only when a turn has two or more text blocks", () => {
    const blocks = toBlocks([
      u("1", "one"),
      a("2", "only reply"),
      { id: "e1", kind: "turn_end" },
      u("3", "two"),
      a("4", "first"),
      t("5", "Read"),
      a("6", "second"),
      { id: "e2", kind: "turn_end" },
    ]);
    const map = replyTexts(blocks);
    expect(map.has("e1")).toBe(false);
    expect(map.get("e2")).toBe("first\n\nsecond");
    expect(map.size).toBe(1);
  });

  it("ignores Codex commentary blocks so a single final answer gets no whole-reply copy", () => {
    const commentary = (id: string, text: string): ChatItem => ({ id, kind: "commentary", text });
    const blocks = toBlocks([
      u("1", "make notes"),
      commentary("2", "I'll check the files."),
      t("3", "exec"),
      commentary("4", "Now I'll write notes.md."),
      a("5", "Created notes.md."),
      { id: "e1", kind: "turn_end", duration_ms: 11000 },
    ]);
    const map = replyTexts(blocks);
    expect(map.has("e1")).toBe(false);
    expect(map.size).toBe(0);
  });
});

describe("splitImagePaths", () => {
  it("pulls image paths out of a message", () => {
    const out = splitImagePaths("rapihin ini '/Users/r/.lana/workbench/drops/x/IMG_0740.png' '/Users/r/.lana/workbench/drops/x/IMG_0739.png'\nheader berantakan");
    expect(out.images).toEqual(["/Users/r/.lana/workbench/drops/x/IMG_0740.png", "/Users/r/.lana/workbench/drops/x/IMG_0739.png"]);
    expect(out.text).toBe("rapihin ini\nheader berantakan");
  });

  it("leaves text without images alone", () => {
    expect(splitImagePaths("open web/ui/x.tsx")).toEqual({ text: "open web/ui/x.tsx", images: [] });
  });
});

describe("filterPending", () => {
  it("keeps short repeated and image-only queued messages until new items arrive", () => {
    const oldItems = [u("u1", "ok"), u("u2", "yesterday")];
    const pending = [
      { key: "p1", text: "ok", images: [], queued: true, baseUserIds: ["u1", "u2"] },
      { key: "p2", text: "ok", images: [], queued: true, baseUserIds: ["u1", "u2"] },
      { key: "p3", text: "yes", images: [], queued: true, baseUserIds: ["u1", "u2"] },
      { key: "p4", text: "", images: ["blob:1"], queued: true, baseUserIds: ["u1", "u2"] },
    ];
    expect(filterPending(pending, oldItems).map((p) => p.key)).toEqual(["p1", "p2", "p3", "p4"]);

    const afterOne = [...oldItems, u("u3", "ok")];
    expect(filterPending(pending, afterOne).map((p) => p.key)).toEqual(["p2", "p3", "p4"]);

    const afterAll = [
      ...afterOne,
      u("u4", "ok"),
      u("u5", "yes"),
      { id: "u6", kind: "user", text: "", images: [{ ref: "u6:0", media_type: "image/png" }] } as ChatItem,
    ];
    expect(filterPending(pending, afterAll)).toEqual([]);
  });

  it("finds a message in the transcript whatever was typed around its text", () => {
    const shot = "/Users/me/Screenshot at 17.17.13.png";
    const sent = (text: string, paths: string[] = [], images: string[] = []) => [{ key: "p", text, images, paths, queued: false, baseUserIds: ["u1"] }];
    const old = u("u1", "agent T is who?");
    const left = (p: ReturnType<typeof sent>, text: string) => filterPending(p, [old, u("u2", text)]).length;
    /* The owner's report of 2026-12-30: a short text with a picture stayed twice. */
    expect(left(sent("agent T is who?", [shot], ["blob:1"]), "agent T is who? '" + shot + "'")).toBe(0);
    expect(left(sent("agent T is who?", [shot], ["blob:1"]), "agent T is who? [Image #1]")).toBe(0);
    expect(left(sent("two\nlines", ["/tmp/a.go"]), "two\nlines /tmp/a.go")).toBe(0);
    expect(left(sent("it's", ["/tmp/it's.md"]), "it's '/tmp/it'\\''s.md'")).toBe(0);
    expect(left(sent("", ["/tmp/a.go"]), "/tmp/a.go")).toBe(0);
    expect(left(sent("", ["/tmp/a.go"]), "something else")).toBe(1);
    expect(left(sent("agent T is who?", [shot]), "agent Lana is who?")).toBe(1);
  });
});

describe("incremental transcript", () => {
  it("keeps history stable while grouping the live tail and accepts late tool corrections", () => {
    const build = createBlockBuilder();
    const items = [u("1", "hi"), t("2", "Read", "running"), a("3", "ok"), u("4", "next")];
    const previous = build(items);
    const live = [...items, t("5", "Edit"), t("6", "Read")];
    const next = build(live);
    expect(next).toEqual(toBlocks(live));
    previous.forEach((block, i) => expect(next[i]).toBe(block));
    const corrected = live.slice();
    corrected[1] = t("2", "Read", "done");
    expect(build(corrected)).toEqual(toBlocks(corrected));
    expect(build(corrected.slice(0, 3))).toEqual(toBlocks(corrected.slice(0, 3)));
    expect(build([])).toEqual([]);
  });
});

it("replaces the streamed tail without mutating history or duplicating the item", () => {
  const before = [u("1", "hi"), a("2", "he")];
  const reply = a("2", "hello");
  const next = mergeItems(before, { available: true, items: [reply] });
  expect(next).toEqual([before[0], reply]);
  expect(next[0]).toBe(before[0]);
  expect(before[1]?.text).toBe("he");
});
