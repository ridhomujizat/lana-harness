import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { AttachmentChips, useAttachmentDraft } from "./attachments";
import type { DraftAttachment } from "./attachments";

function pdf(name: string): File {
  return new File(["%PDF"], name, { type: "application/pdf" });
}

function draftItem(
  status: DraftAttachment["status"],
  overrides: Partial<DraftAttachment> = {}
): DraftAttachment {
  const file = pdf("report.pdf");
  return {
    id: "draft-1",
    file,
    url: "",
    isImage: false,
    status,
    ...overrides,
  };
}

describe("useAttachmentDraft upload states", () => {
  it("moves a file through ready, uploading, failed and uploaded", () => {
    const { result } = renderHook(() => useAttachmentDraft());
    act(() => {
      result.current.addFiles([pdf("report.pdf")]);
    });
    const id = result.current.items[0]?.id || "";
    expect(id).not.toBe("");
    expect(result.current.items[0]?.status).toBe("ready");

    act(() => {
      result.current.markUploading(id);
    });
    expect(result.current.items[0]?.status).toBe("uploading");

    act(() => {
      result.current.markFailed(id, "file too large");
    });
    expect(result.current.items[0]).toMatchObject({
      status: "failed",
      error: "file too large",
    });
    expect(result.current.getItems()[0]?.status).toBe("failed");

    act(() => {
      result.current.markUploading(id);
    });
    expect(result.current.items[0]?.error).toBeUndefined();

    act(() => {
      result.current.markUploaded(id, "attachments/report.pdf");
    });
    expect(result.current.items[0]).toMatchObject({
      status: "uploaded",
      path: "attachments/report.pdf",
    });
    expect(result.current.items[0]?.error).toBeUndefined();
  });

  it("restores a draft with its status intact", () => {
    const { result } = renderHook(() => useAttachmentDraft());
    const restored = draftItem("uploaded", {
      path: "attachments/report.pdf",
    });
    act(() => {
      result.current.restore([restored]);
    });
    expect(result.current.items[0]).toMatchObject({
      id: "draft-1",
      status: "uploaded",
      path: "attachments/report.pdf",
    });
  });
});

describe("AttachmentChips upload states", () => {
  it("shows Uploading… with Cancel upload and no remove button", () => {
    const onRemove = vi.fn();
    const onCancel = vi.fn();
    const onRetry = vi.fn();
    const { container } = render(
      <AttachmentChips
        items={[draftItem("uploading")]}
        onRemove={onRemove}
        onCancel={onCancel}
        onRetry={onRetry}
      />
    );

    expect(screen.getByText("Uploading…")).toBeTruthy();
    expect(container.querySelector(".attach-chip.is-uploading")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Remove report.pdf" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Cancel upload" }));
    expect(onCancel).toHaveBeenCalledWith("draft-1");
    expect(onRemove).not.toHaveBeenCalled();
    expect(onRetry).not.toHaveBeenCalled();
  });

  it("marks a failed chip red with Retry and Remove", () => {
    const onRemove = vi.fn();
    const onRetry = vi.fn();
    const { container } = render(
      <AttachmentChips
        items={[draftItem("failed", { error: "file too large" })]}
        onRemove={onRemove}
        onRetry={onRetry}
      />
    );

    expect(screen.getByText("Upload failed · file too large")).toBeTruthy();
    expect(container.querySelector(".attach-chip.is-failed")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Remove report.pdf" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledWith("draft-1");
    expect(onRemove).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    expect(onRemove).toHaveBeenCalledWith("draft-1");
  });

  it("shows an uploaded chip and keeps the normal remove button", () => {
    const onRemove = vi.fn();
    render(
      <AttachmentChips
        items={[draftItem("uploaded", { path: "attachments/report.pdf" })]}
        onRemove={onRemove}
      />
    );

    expect(screen.getByText("Uploaded")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove report.pdf" }));
    expect(onRemove).toHaveBeenCalledWith("draft-1");
  });
});
