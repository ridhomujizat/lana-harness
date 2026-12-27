import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ProofChanges, parsePatch } from "./task-proof-changes";

afterEach(cleanup);

const PATCH = `src/a.ts  | 3 ++-
 2 files changed, 3 insertions(+), 1 deletion(-)

diff --git a/src/a.ts b/src/a.ts
index 111..222 100644
--- a/src/a.ts
+++ b/src/a.ts
@@ -4,3 +4,4 @@ function a() {
 same
--- old
+++ new
+more
 end
\\ No newline at end of file
diff --git a/new file.txt b/new file.txt
new file mode 100644
index 000..333
--- /dev/null
+++ b/new file.txt
@@ -0,0 +1 @@
+hello
diff --git a/old.md b/docs/new.md
similarity index 100%
rename from old.md
rename to docs/new.md
diff --git a/logo.png b/logo.png
deleted file mode 100644
index 444..000
Binary files a/logo.png and /dev/null differ
diff --git "a/caf\\303\\251.txt" "b/caf\\303\\251.txt"
index 555..666 100644
--- "a/caf\\303\\251.txt"
+++ "b/caf\\303\\251.txt"
@@ -1 +1,2 @@
-x
+y
... (diff truncated)`;

describe("parsePatch", () => {
  const files = parsePatch(PATCH);

  it("reads every file with its state and counts", () => {
    expect(files.map(({ change }) => [change.path, change.status, change.add, change.del])).toEqual([
      ["src/a.ts", "M", 2, 1],
      ["new file.txt", "A", 1, 0],
      ["docs/new.md", "R", 0, 0],
      ["logo.png", "D", 0, 0],
      ["café.txt", "M", 1, 1],
    ]);
    expect(files[2]!.change.old_path).toBe("old.md");
    expect(files[3]!.diff.binary).toBe(true);
    expect(files.map((f) => f.diff.truncated)).toEqual([false, false, false, false, true]);
  });

  it("keeps changed lines that look like file headers, with line numbers", () => {
    expect(files[0]!.diff.hunks[0]!.lines).toEqual([
      { kind: "ctx", text: "same", old: 4, new: 4 },
      { kind: "del", text: "-- old", old: 5 },
      { kind: "add", text: "++ new", new: 5 },
      { kind: "add", text: "more", new: 6 },
      { kind: "ctx", text: "end", old: 6, new: 7 },
    ]);
  });
});

describe("ProofChanges", () => {
  it("shows one file at a time and steps with the keys", () => {
    const { container } = render(<ProofChanges text={PATCH} />);
    const list = within(screen.getByRole("group", { name: "Changed files" }));
    expect(list.getAllByRole("button")).toHaveLength(5);
    expect(container.querySelector(".wbg-viewer-name")?.textContent).toBe("a.ts");
    expect(screen.queryByText(/diff --git/)).toBeNull();
    fireEvent.click(list.getByTitle("new file.txt"));
    expect(container.querySelector(".wbg-viewer-name")?.textContent).toBe("new file.txt");
    fireEvent.keyDown(container.querySelector(".wbg-viewer")!, { key: "]" });
    expect(container.querySelector(".wbg-viewer-name")?.textContent).toBe("new.md");
  });

  it("shows no list for one file and falls back to the text", () => {
    const { rerender } = render(<ProofChanges text={"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b"} />);
    expect(screen.queryByRole("group", { name: "Changed files" })).toBeNull();
    rerender(<ProofChanges text="No patch" />);
    expect(screen.getByText("No patch")).toBeTruthy();
  });
});
