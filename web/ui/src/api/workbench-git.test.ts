import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readTextFile } from "./workbench-git";

function jsonResponse(status: number, body: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => JSON.stringify(body),
  } as Response;
}

function textResponse(body: string): Response {
  return {
    ok: true,
    status: 200,
    text: async () => body,
  } as Response;
}

const fetchMock = vi.fn();

describe("api/workbench-git readTextFile", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it("returns the text field without fetching again", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        path: "/Users/me/Postmen/AGENTS.md",
        kind: "text",
        size: 9,
        lines: 1,
        language: "markdown",
        text: "# Guide\n",
      })
    );
    await expect(readTextFile("/Users/me/Postmen/AGENTS.md")).resolves.toBe("# Guide\n");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("follows raw_url when the answer is a preview descriptor", async () => {
    const raw = "/v1/workbench/preview/tok/AGENTS.md?raw=1";
    fetchMock
      .mockResolvedValueOnce(
        jsonResponse(200, {
          path: "/Users/me/Postmen/AGENTS.md",
          name: "AGENTS.md",
          dir: "/Users/me/Postmen",
          kind: "markdown",
          size: 28,
          line: 0,
          col: 0,
          url: "/v1/workbench/preview/tok/AGENTS.md?view=1",
          raw_url: raw,
        })
      )
      .mockResolvedValueOnce(textResponse("# Raw guide\n"));
    await expect(readTextFile("/Users/me/Postmen/AGENTS.md")).resolves.toBe("# Raw guide\n");
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[1]).toEqual([raw, { credentials: "same-origin" }]);
  });

  it("rejects files larger than 256 KB before fetching raw_url", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(200, {
        path: "/Users/me/Postmen/AGENTS.md",
        name: "AGENTS.md",
        dir: "/Users/me/Postmen",
        kind: "markdown",
        size: 262145,
        line: 0,
        col: 0,
        url: "/v1/workbench/preview/tok/AGENTS.md?view=1",
        raw_url: "/v1/workbench/preview/tok/AGENTS.md?raw=1",
      })
    );
    await expect(readTextFile("/Users/me/Postmen/AGENTS.md")).rejects.toThrow("too large");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
