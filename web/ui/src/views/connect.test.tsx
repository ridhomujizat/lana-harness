import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../api/mcp", () => ({
  listMcpServers: vi.fn(),
  saveMcpServer: vi.fn(),
  deleteMcpServer: vi.fn(),
  testMcpServer: vi.fn(),
  restartMcpServer: vi.fn(),
  listAgents: vi.fn(),
  saveAgentMcp: vi.fn(),
}));
vi.mock("../api/google", () => ({ listGoogleAccounts: vi.fn() }));
vi.mock("../api/skills", () => ({ listSkills: vi.fn() }));
vi.mock("../api/toolbox", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/toolbox")>()),
  listPackages: vi.fn(),
  installPackage: vi.fn(),
  openToolboxStream: vi.fn(() => ({ close: () => {} })),
}));

import { ApiError } from "../api/client";
import { listGoogleAccounts } from "../api/google";
import type { GoogleAccount } from "../api/google";
import { listMcpServers, saveMcpServer, testMcpServer } from "../api/mcp";
import type { McpServerRow } from "../api/mcp";
import { listSkills } from "../api/skills";
import type { SkillRow } from "../api/skills";
import { installPackage, listPackages } from "../api/toolbox";
import type { PackageView, ToolJob } from "../api/toolbox";
import { ToastProvider } from "../ui/gr8r";
import { ConnectPage } from "./connect";

const server = (extra: Partial<McpServerRow>): McpServerRow => ({
  name: "docs", type: "command", command: "npx", args: ["-y", "docs-server"], url: "", env_keys: [], header_keys: [],
  tools_count: 2, agents: ["scout"], state: "running", status: "connected", error: "", running_for_ms: 1, ...extra,
});
const pkg = (extra: Partial<PackageView>): PackageView => ({
  id: "ffmpeg", name: "FFmpeg", description: "Convert video", homepage: "", status: "missing", version: "", binary_path: "",
  error: "", installing: false, commands: [], install: [{ label: "brew", kind: "command", detail: "" }], updated_at: 0,
  auto_method: 0, ...extra,
});
const skill = (extra: Partial<SkillRow>): SkillRow => ({
  name: "report", scope: "global", description: "Write reports", valid: true, error: "", size: 1, updated_at: 0, ...extra,
});

const names = (group: string) =>
  [...screen.getByRole("region", { name: group }).querySelectorAll(".connect-name")].map((n) => n.textContent);
const show = () => render(<ToastProvider><ConnectPage /></ToastProvider>);

beforeEach(() => {
  vi.clearAllMocks();
  window.location.hash = "";
  vi.mocked(listGoogleAccounts).mockResolvedValue({ accounts: [] });
  vi.mocked(listMcpServers).mockResolvedValue({ version: "v1", servers: [] });
  vi.mocked(listPackages).mockResolvedValue({ packages: [] });
  vi.mocked(listSkills).mockResolvedValue({ skills: [], invalid: [] });
});

describe("connect page", () => {
  it("offers Google first and hides empty groups when nothing is installed", async () => {
    show();
    const google = await screen.findByRole("link", { name: "Google" });
    expect(google.getAttribute("href")).toBe("#/connect/app/google");
    expect(names("Available")[0]).toBe("Google");
    expect(screen.queryByRole("region", { name: "Installed" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Skills" })).toBeNull();
  });

  it("lists accounts, servers and tools together, problems first", async () => {
    vi.mocked(listGoogleAccounts).mockResolvedValue({ accounts: [{ alias: "a", state: "linked" } as GoogleAccount] });
    vi.mocked(listMcpServers).mockResolvedValue({
      version: "v1",
      servers: [server({}), server({ name: "github", status: "unreachable", agents: [] })],
    });
    vi.mocked(listPackages).mockResolvedValue({
      packages: [pkg({}), pkg({ id: "obscura", name: "Obscura", status: "installed" })],
    });
    show();
    await screen.findByText("docs");
    expect(names("Installed")).toEqual(["GitHub", "Google", "docs", "Obscura"]);
    expect(names("Available")).toContain("FFmpeg");
    expect(names("Available")).not.toContain("GitHub");
    expect(screen.getByText("MCP server · 2 tools · used by 1 agent")).toBeTruthy();
    expect(screen.getByText("Unreachable")).toBeTruthy();
    expect(screen.getByRole("link", { name: "docs" }).getAttribute("href")).toBe("#/connect/docs");
    expect(screen.getByRole("link", { name: "Obscura" }).getAttribute("href")).toBe("#/tools/obscura");
  });

  it("installs a tool from its row", async () => {
    vi.mocked(listPackages).mockResolvedValue({
      packages: [pkg({}), pkg({ id: "own", name: "Own", install: [], auto_method: -1 })],
    });
    vi.mocked(installPackage).mockResolvedValue({} as ToolJob);
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Install FFmpeg" }));
    await waitFor(() => expect(listPackages).toHaveBeenCalledTimes(2));
    expect(installPackage).toHaveBeenCalledWith("ffmpeg");
    expect(screen.queryByRole("button", { name: "Install Own" })).toBeNull();
    expect(screen.getByText("Install it yourself")).toBeTruthy();
  });

  it("shows the skills, broken ones first, and the rest on demand", async () => {
    vi.mocked(listSkills).mockResolvedValue({
      skills: [..."abcdefg"].map((name) => skill({ name, scope: name === "a" ? "agent:scout" : "global" })),
      invalid: [skill({ name: "bad", valid: false, description: "", error: "no name" })],
    });
    show();
    await screen.findByText("bad");
    expect(names("Skills")).toEqual(["bad", "a", "b", "c", "d", "e"]);
    expect(screen.getByText("Only scout · Write reports")).toBeTruthy();
    expect(screen.getByText("Needs a fix")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show all 8 skills" }));
    expect(names("Skills")).toHaveLength(8);
  });

  it("keeps the other parts when one fails to load", async () => {
    vi.mocked(listPackages).mockRejectedValue(new ApiError(500, "internal_error", "toolbox is down"));
    show();
    expect(await screen.findByText("toolbox is down")).toBeTruthy();
    expect(names("Available")).toContain("Playwright");
  });

  it("tests a ready-made server before it saves it, then opens its page", async () => {
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Connect GitHub" }));
    const dialog = within(screen.getByRole("dialog"));
    const connect = dialog.getByRole("button", { name: "Connect" }) as HTMLButtonElement;
    expect(connect.disabled).toBe(true);
    fireEvent.change(dialog.getByLabelText("Personal access token"), { target: { value: " tok " } });
    vi.mocked(testMcpServer).mockResolvedValueOnce({ ok: false, message: "401 Unauthorized" });
    fireEvent.click(connect);
    expect(await dialog.findByText("401 Unauthorized")).toBeTruthy();
    expect(saveMcpServer).not.toHaveBeenCalled();

    vi.mocked(testMcpServer).mockResolvedValueOnce({ ok: true, tool_count: 3 });
    vi.mocked(saveMcpServer).mockResolvedValue({ name: "github", version: "v2", restart_required: false });
    fireEvent.click(connect);
    await waitFor(() => expect(window.location.hash).toBe("#/connect/github"));
    expect(saveMcpServer).toHaveBeenCalledWith(
      "github",
      { type: "url", url: "https://api.githubcopilot.com/mcp/", headers: { Authorization: "Bearer tok" } },
      "v1"
    );
  });

  it("adds a server or a custom tool from the Add menu, also after an empty search", async () => {
    show();
    await screen.findByText("Playwright");
    fireEvent.change(screen.getByLabelText("Search connections"), { target: { value: "zzz" } });
    expect(screen.getByText(/Nothing matches the search/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByText("Custom tool"));
    expect(screen.getByRole("dialog", { name: "Add a custom tool" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    fireEvent.click(screen.getByText("MCP server"));
    expect(screen.getByRole("dialog", { name: "Add MCP server" })).toBeTruthy();
  });
});
