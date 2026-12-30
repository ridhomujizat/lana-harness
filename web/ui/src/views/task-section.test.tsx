import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { ExpandAllSections, SECTION_STORE_KEY, Section, SectionGroup, firstTextLine } from "./task-section";

const tasksCss = readFileSync(join(process.cwd(), "src/styles/pages/tasks.css"), "utf8");

function cssRule(selector: string): string {
  const pattern = new RegExp(selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\s*\\{([^}]*)\\}");
  return pattern.exec(tasksCss)?.[1] ?? "";
}

beforeEach(() => window.localStorage.clear());
afterEach(() => vi.restoreAllMocks());

describe("Section", () => {
  it("toggles from the head, keeps the summary visible and renders nothing inside when closed", () => {
    render(
      <Section id="overview.alpha" title="Alpha" summary="3 things" defaultOpen={false}>
        <p>Inside alpha</p>
      </Section>
    );
    expect(screen.getByText("3 things")).toBeTruthy();
    const head = screen.getByRole("button", { name: /^Alpha/ });
    expect(head.getAttribute("aria-expanded")).toBe("false");
    expect(head.getAttribute("aria-controls")).toBeTruthy();
    expect(screen.queryByText("Inside alpha")).toBeNull();

    fireEvent.click(head);
    expect(head.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Inside alpha")).toBeTruthy();
    expect(document.getElementById(head.getAttribute("aria-controls")!)?.textContent).toContain("Inside alpha");
    expect(JSON.parse(window.localStorage.getItem(SECTION_STORE_KEY) || "{}")).toEqual({ "overview.alpha": true });

    fireEvent.click(head);
    expect(head.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Inside alpha")).toBeNull();
    expect(JSON.parse(window.localStorage.getItem(SECTION_STORE_KEY) || "{}")).toEqual({ "overview.alpha": false });
  });

  it("uses a stored choice over the default", () => {
    window.localStorage.setItem(SECTION_STORE_KEY, JSON.stringify({ "k.open": false, "k.closed": true }));
    render(
      <>
        <Section id="k.open" title="Open one" defaultOpen>
          <p>Open body</p>
        </Section>
        <Section id="k.closed" title="Closed one" defaultOpen={false}>
          <p>Closed body</p>
        </Section>
      </>
    );
    expect(screen.getByRole("button", { name: /^Open one/ }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Open body")).toBeNull();
    expect(screen.getByRole("button", { name: /^Closed one/ }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Closed body")).toBeTruthy();
  });

  it("lets attention win over a stored close", () => {
    window.localStorage.setItem(SECTION_STORE_KEY, JSON.stringify({ "k.attention": false }));
    render(
      <Section id="k.attention" title="Needs you" attention defaultOpen={false}>
        <p>Attention body</p>
      </Section>
    );
    expect(screen.getByRole("button", { name: /^Needs you/ }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Attention body")).toBeTruthy();
  });

  it("lets the owner close an attention section and keeps that choice", () => {
    const section = (
      <Section id="k.close_attention" title="Needs you" attention defaultOpen={false}>
        <p>Attention body</p>
      </Section>
    );
    const view = render(section);
    const head = () => screen.getByRole("button", { name: /^Needs you/ });
    expect(head().getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(head());
    expect(head().getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Attention body")).toBeNull();
    expect(JSON.parse(window.localStorage.getItem(SECTION_STORE_KEY) || "{}")).toEqual({ "k.close_attention": false });
    view.rerender(section);
    expect(head().getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Attention body")).toBeNull();
  });

  it("renders and toggles when localStorage throws", () => {
    const get = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    render(
      <Section id="k.blocked" title="Blocked storage" defaultOpen={false}>
        <p>Still here</p>
      </Section>
    );
    expect(screen.queryByText("Still here")).toBeNull();
    const head = screen.getByRole("button", { name: /^Blocked storage/ });
    fireEvent.click(head);
    expect(head.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Still here")).toBeTruthy();
    expect(get).toHaveBeenCalled();
    expect(set).toHaveBeenCalled();
  });

  it("folds every rendered section with expand all and stores nothing", () => {
    render(
      <SectionGroup>
        <ExpandAllSections />
        <Section id="g.a" title="A" defaultOpen>
          <p>A body</p>
        </Section>
        <Section id="g.b" title="B" defaultOpen={false}>
          <p>B body</p>
        </Section>
      </SectionGroup>
    );
    const toggle = () => screen.getByRole("button", { name: /^(Expand all|Collapse all)$/ });
    expect(toggle().textContent).toBe("Expand all");
    fireEvent.click(toggle());
    expect(screen.getByRole("button", { name: /^B/ }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("B body")).toBeTruthy();
    expect(toggle().textContent).toBe("Collapse all");
    fireEvent.click(toggle());
    expect(screen.getByRole("button", { name: /^A/ }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByRole("button", { name: /^B/ }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("A body")).toBeNull();
    expect(toggle().textContent).toBe("Expand all");
    expect(window.localStorage.getItem(SECTION_STORE_KEY)).toBeNull();
  });

  it("keeps extra head actions outside the toggle button", () => {
    render(
      <Section id="k.actions" title="With actions" defaultOpen={false} actions={<button type="button">View all</button>}>
        <p>Body</p>
      </Section>
    );
    const head = screen.getByRole("button", { name: /^With actions/ });
    const action = screen.getByRole("button", { name: "View all" });
    expect(head.contains(action)).toBe(false);
    expect(head.textContent).not.toContain("View all");
  });

  it("renders a static section with only its title, summary and actions", () => {
    render(
      <Section id="k.static" title="Changes" summary="Changes ready" static actions={<button type="button">View changes</button>}>
        <p>Static body</p>
      </Section>
    );
    const region = screen.getByRole("region", { name: "Changes" });
    expect(within(region).getByText("Changes")).toBeTruthy();
    expect(within(region).getByText("Changes ready")).toBeTruthy();
    expect(within(region).getByRole("button", { name: "View changes" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Changes/ })).toBeNull();
    expect(screen.queryByText("Static body")).toBeNull();
    expect(region.querySelector(".tk-sec-body")).toBeNull();
  });
});

describe("Section layout", () => {
  it("aligns every section head left", () => {
    const toggle = cssRule(".tk-sec-toggle");
    expect(toggle).toMatch(/text-align:\s*left/);
    expect(toggle).toMatch(/justify-content:\s*flex-start/);
    expect(cssRule(".tk-sec-title")).toMatch(/text-align:\s*left/);
    expect(cssRule(".tk-sec-static-head")).toMatch(/align-items:\s*center/);
  });

  it("keeps the title whole and ellipsizes only the summary", () => {
    const title = cssRule(".tk-sec-title");
    expect(title).toMatch(/flex-shrink:\s*0/);
    expect(title).toMatch(/white-space:\s*nowrap/);
    const summary = cssRule(".tk-sec-sum");
    expect(summary).toMatch(/flex:\s*1\s+1\s+auto/);
    expect(summary).toMatch(/min-width:\s*0/);
    expect(summary).toMatch(/overflow:\s*hidden/);
    expect(summary).toMatch(/white-space:\s*nowrap/);
    expect(summary).toMatch(/text-overflow:\s*ellipsis/);
  });
});

describe("firstTextLine", () => {
  it("skips headings and blank lines", () => {
    expect(firstTextLine("GOAL\nBuild the login page")).toBe("Build the login page");
    expect(firstTextLine("# Request\n\nFix the bug")).toBe("Fix the bug");
    expect(firstTextLine("Scope:\nAdd a button")).toBe("Add a button");
    expect(firstTextLine("Plain one line")).toBe("Plain one line");
  });
});
