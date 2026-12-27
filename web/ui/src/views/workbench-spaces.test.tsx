import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import type { WbLayout, WbSpace } from "./workbench-model";
import { ManageSpacesDialog, type ManageSpacesProps } from "./workbench-spaces";

function session(id: string, dir: string): WorkbenchSession {
  return {
    id,
    title: "",
    command: ["/bin/zsh"],
    dir,
    pid: 1,
    created: "2026-12-10T10:00:00Z",
    cols: 80,
    rows: 24,
    program: "zsh",
    state: "idle",
    exit_code: 0,
    needs_you: false,
    last_output: "2026-12-10T10:00:00Z",
    attached: 0,
  } as WorkbenchSession;
}

function space(id: string, name: string, ids: string[], auto = false): WbSpace {
  return {
    id,
    name,
    color: "#3E9C8F",
    dir: "",
    auto,
    activeTab: ids[0] ? "t_" + ids[0] : undefined,
    tabs: ids.map((sid) => ({ id: "t_" + sid, root: { type: "pane", session: sid }, focus: sid })),
  } as WbSpace;
}

const sessions = { a: session("a", "/Users/me/code/app"), b: session("b", "/Users/me"), c: session("c", "/Users/me") };
const layout = {
  version: 1,
  spaces: [space("sp_app", "app", ["a"]), space("sp_h1", "~", ["b", "c"], true), space("sp_e", "scratch", [])],
  activeSpace: "sp_app",
} as WbLayout;

function props(over: Partial<ManageSpacesProps> = {}): ManageSpacesProps {
  return {
    groups: [{ name: "This laptop", layout, sessions }],
    onClose: vi.fn(),
    onOpen: vi.fn(),
    onRename: vi.fn(),
    onColor: vi.fn(),
    onIcon: vi.fn(),
    onPin: vi.fn(),
    onCloseSpaces: vi.fn(),
    ...over,
  };
}

describe("ManageSpacesDialog", () => {
  it("picks an icon and pins a space to the sidebar (spec 100)", () => {
    const p = props();
    render(<ManageSpacesDialog {...p} />);
    fireEvent.click(screen.getByRole("button", { name: "Colour and icon of app" }));
    fireEvent.click(screen.getByRole("button", { name: "rocket" }));
    expect(p.onIcon).toHaveBeenCalledWith("sp_app", "rocket", undefined);
    fireEvent.click(screen.getByRole("button", { name: "Pin app" }));
    expect(p.onPin).toHaveBeenCalledWith("sp_app", true);
  });

  it("does not offer to pin a space of a linked laptop", () => {
    render(<ManageSpacesDialog {...props({ groups: [{ device: "nix", name: "NixOS", layout, sessions }] })} />);
    expect(screen.queryByRole("button", { name: "Pin app" })).toBeNull();
  });

  it("lists every space with its terminals and marks the current one", () => {
    render(<ManageSpacesDialog {...props()} />);
    expect(screen.getByText("3 spaces · 3 terminals")).toBeTruthy();
    expect(screen.getByText("Current")).toBeTruthy();
    expect(screen.getByText("2 terminals · ~")).toBeTruthy();
    expect(screen.getByText("0 terminals")).toBeTruthy();
  });

  it("renames in place on Enter", () => {
    const p = props();
    render(<ManageSpacesDialog {...p} />);
    const name = screen.getByRole("textbox", { name: "Name of ~" });
    fireEvent.change(name, { target: { value: "home" } });
    fireEvent.keyDown(name, { key: "Enter" });
    fireEvent.blur(name);
    expect(p.onRename).toHaveBeenCalledWith("sp_h1", "home", undefined);
  });

  it("closes empty spaces at once and asks before stopping terminals", () => {
    const p = props();
    render(<ManageSpacesDialog {...p} />);
    fireEvent.click(screen.getByRole("button", { name: "Select empty (1)" }));
    fireEvent.click(screen.getByRole("button", { name: "Close 1 space" }));
    expect(p.onCloseSpaces).toHaveBeenCalledWith(["sp_e"], undefined);

    fireEvent.click(screen.getByRole("checkbox", { name: "Select ~" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select app" }));
    expect(screen.getByText("2 spaces selected · 3 terminals")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Close 2 spaces" }));
    expect(screen.getByText(/Their 3 terminals are stopped/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Close 2 spaces" }));
    expect(p.onCloseSpaces).toHaveBeenLastCalledWith(["sp_app", "sp_h1"], undefined);
  });

  it("opens a space and changes its colour", () => {
    const p = props();
    render(<ManageSpacesDialog {...p} />);
    fireEvent.click(screen.getByRole("button", { name: "Open scratch" }));
    expect(p.onOpen).toHaveBeenCalledWith("sp_e", undefined);
    fireEvent.click(screen.getByRole("button", { name: "Colour and icon of app" }));
    fireEvent.click(screen.getByRole("button", { name: "Colour #5B7BE0" }));
    expect(p.onColor).toHaveBeenCalledWith("sp_app", "#5B7BE0", undefined);
  });

  it("lists every laptop, and acts on the one a space belongs to", () => {
    /* The same space ids on both laptops. */
    const p = props({ groups: [{ name: "This laptop", layout, sessions }, { device: "d_nix", name: "NixOS", layout, sessions }], currentDevice: "d_nix" });
    render(<ManageSpacesDialog {...p} />);
    expect(screen.getByText("2 laptops · 6 spaces · 6 terminals")).toBeTruthy();
    /* Only the laptop on screen has a current space. */
    expect(screen.getAllByText("Current")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Open app" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Open app on NixOS" })).toBeNull();

    fireEvent.click(screen.getByRole("checkbox", { name: "Select every space on NixOS" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Select scratch" }));
    fireEvent.click(screen.getByRole("button", { name: "Close 4 spaces" }));
    expect(screen.getByText(/Close scratch, app on NixOS, ~ on NixOS, scratch on NixOS\?/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Close 4 spaces" }));
    expect(vi.mocked(p.onCloseSpaces).mock.calls).toEqual([
      [["sp_e"], undefined],
      [["sp_app", "sp_h1", "sp_e"], "d_nix"],
    ]);

    fireEvent.click(screen.getByRole("button", { name: "Open scratch on NixOS" }));
    expect(p.onOpen).toHaveBeenCalledWith("sp_e", "d_nix");
  });
});
