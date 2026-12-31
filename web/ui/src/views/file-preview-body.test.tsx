import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { WorkbenchPreview } from "../api/workbench";
import { indexToColLetters } from "../lib/xlsx-preview";
import { FilePreviewBody, previewModeOf } from "./file-preview-body";

function preview(name: string, kind: WorkbenchPreview["kind"] = "binary"): WorkbenchPreview {
  return {
    name,
    kind,
    path: "/tmp/" + name,
    dir: "/tmp",
    size: 2048,
    line: 0,
    col: 0,
    url: "/v1/workbench/preview/tok/" + name,
    raw_url: "/v1/workbench/preview/tok/" + name,
  };
}

describe("previewModeOf", () => {
  it("classifies images, pdf, word, audio, video, fonts, iframes, and fallback", () => {
    expect(previewModeOf({ name: "design.figcraft", kind: "binary" })).toBe("figcraft");
    expect(previewModeOf({ name: "icon.png", kind: "image" })).toBe("image");
    expect(previewModeOf({ name: "favicon.ico", kind: "binary" })).toBe("image");
    expect(previewModeOf({ name: "report.pdf", kind: "pdf" })).toBe("pdf");
    expect(previewModeOf({ name: "proposal.docx", kind: "binary" })).toBe("docx");
    expect(previewModeOf({ name: "legacy.doc", kind: "binary" })).toBe("legacy-doc");
    expect(previewModeOf({ name: "budget.xlsx", kind: "binary" })).toBe("xlsx");
    expect(previewModeOf({ name: "old.xls", kind: "binary" })).toBe("legacy-xls");
    expect(previewModeOf({ name: "deck.pptx", kind: "binary" })).toBe("pptx");
    expect(previewModeOf({ name: "old.ppt", kind: "binary" })).toBe("legacy-ppt");
    expect(indexToColLetters(0)).toBe("A");
    expect(indexToColLetters(25)).toBe("Z");
    expect(indexToColLetters(26)).toBe("AA");
    expect(previewModeOf({ name: "voice.mp3", kind: "binary" })).toBe("audio");
    expect(previewModeOf({ name: "clip.mp4", kind: "binary" })).toBe("video");
    expect(previewModeOf({ name: "demo.mov", kind: "binary" })).toBe("video");
    expect(previewModeOf({ name: "capture.avi", kind: "binary" })).toBe("video");
    expect(previewModeOf({ name: "Geist.woff2", kind: "binary" })).toBe("font");
    expect(previewModeOf({ name: "index.html", kind: "html" })).toBe("iframe");
    expect(previewModeOf({ name: "README.md", kind: "markdown" })).toBe("iframe");
    expect(previewModeOf({ name: "archive.zip", kind: "binary" })).toBe("binary");
  });
});

describe("FilePreviewBody", () => {
  it("renders transparent images with a checkerboard stage", () => {
    const { container } = render(<FilePreviewBody data={preview("icon.png", "image")} />);
    expect(container.querySelector(".fp-image.is-checker")).toBeTruthy();
    expect(screen.getByAltText("icon.png")).toBeTruthy();
  });

  it("loads a PDF from its own URL, not from a blob", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("%PDF")));
    render(<FilePreviewBody data={preview("report.pdf", "pdf")} />);
    const url = "/v1/workbench/preview/tok/report.pdf";
    expect((await screen.findByTitle("report.pdf")).getAttribute("src")).toBe(url);
    expect(screen.getByRole("link", { name: "Open" }).getAttribute("href")).toBe(url);
    vi.unstubAllGlobals();
  });

  it("renders audio player with download link", () => {
    const { container } = render(<FilePreviewBody data={preview("voice.mp3")} />);
    const audio = container.querySelector("audio");
    expect(audio?.getAttribute("src")).toBe("/v1/workbench/preview/tok/voice.mp3");
    expect(screen.getByRole("link", { name: /Download/ })).toBeTruthy();
  });

  it("renders video player with controls", () => {
    const { container } = render(<FilePreviewBody data={preview("clip.mp4")} />);
    const video = container.querySelector("video");
    expect(video?.getAttribute("src")).toBe("/v1/workbench/preview/tok/clip.mp4");
  });

  it("shows a helpful message for legacy .doc files", () => {
    render(<FilePreviewBody data={preview("old.doc")} />);
    expect(screen.getByText(/Legacy binary Word format/)).toBeTruthy();
    expect(screen.getByRole("link", { name: /Download/ })).toBeTruthy();
  });

  it("keeps HTML and Markdown inside a sandboxed iframe without allow-same-origin", () => {
    render(<FilePreviewBody data={preview("index.html", "html")} />);
    const frame = screen.getByTitle("index.html");
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts allow-forms allow-popups");
  });
});
