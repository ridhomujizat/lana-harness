import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../api/icons", async (orig) => ({
  ...(await orig<typeof import("../api/icons")>()),
  uploadIcon: vi.fn(),
}));

import { iconImageUrl, uploadIcon } from "../api/icons";
import { IconPicker } from "./icon-picker";
import { ProjectIcon } from "./project-icon";
import { SpaceTile } from "./space-tile";
import { parseLayout, setSpaceIcon, setSpacePinned } from "./workbench-model";

const PICTURE = "img:" + "a".repeat(32);

beforeEach(() => {
  vi.mocked(uploadIcon).mockReset();
});

describe("icon picker (spec 100)", () => {
  it("picks a built-in icon or uploads a picture", async () => {
    vi.mocked(uploadIcon).mockResolvedValue(PICTURE);
    const onPick = vi.fn();
    render(<IconPicker value="folder" onPick={onPick} device="nix" />);
    fireEvent.click(screen.getByRole("button", { name: "rocket" }));
    expect(onPick).toHaveBeenCalledWith("rocket");
    const file = new File(["x"], "logo.png", { type: "image/png" });
    fireEvent.change(screen.getByLabelText("Picture file"), { target: { files: [file] } });
    await waitFor(() => expect(onPick).toHaveBeenLastCalledWith(PICTURE));
    expect(uploadIcon).toHaveBeenCalledWith(file, "contain", "nix");
  });

  it("says why an upload failed", async () => {
    vi.mocked(uploadIcon).mockRejectedValue(new Error("This file is not a picture the browser can open."));
    render(<IconPicker value="folder" onPick={vi.fn()} />);
    fireEvent.change(screen.getByLabelText("Picture file"), { target: { files: [new File(["x"], "a.txt")] } });
    expect((await screen.findByRole("alert")).textContent).toContain("not a picture");
  });

  it("draws the picture, and the built-in look when it is gone", () => {
    const { container } = render(
      <>
        <ProjectIcon icon={PICTURE} color="blue" />
        <SpaceTile space={{ color: "#3E9C8F", icon: PICTURE }} label="api" device="nix" />
      </>
    );
    const images = [...container.querySelectorAll("img")];
    expect(images.map((img) => img.getAttribute("src"))).toEqual([iconImageUrl(PICTURE), iconImageUrl(PICTURE, "nix")]);
    images.forEach((img) => fireEvent.error(img));
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector('[data-icon="folder"]')).toBeTruthy();
    expect(container.querySelector(".wb-tile")?.textContent).toBe("A");
  });

  it("refuses an icon value that is not an uploaded picture", () => {
    expect(iconImageUrl("img:../../secret")).toBe("");
    expect(iconImageUrl("rocket")).toBe("");
  });

  it("keeps the icon and the pin of a space in the layout", () => {
    const layout = parseLayout({ version: 1, spaces: [{ id: "s", name: "api", tabs: [] }] });
    const saved = parseLayout(JSON.parse(JSON.stringify(setSpacePinned(setSpaceIcon(layout, "s", PICTURE), "s", true))));
    expect(saved.spaces[0]).toMatchObject({ icon: PICTURE, pinned: true });
    const back = parseLayout(JSON.parse(JSON.stringify(setSpacePinned(setSpaceIcon(saved, "s", ""), "s", false))));
    expect(back.spaces[0]).not.toHaveProperty("icon");
    expect(back.spaces[0]).not.toHaveProperty("pinned");
  });
});
