import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ToolResultCard } from "./tool-cards";

describe("ToolResultCard", () => {
  it("renders knowledge_search hits with an open page button", () => {
    window.location.hash = "";
    const { container, getByRole } = render(
      <ToolResultCard
        name="knowledge_search"
        meta={{
          kind: "knowledge_search",
          query: "design",
          results: [
            {
              title: "Design Guide",
              path: "wiki/Design Guide.md",
              scope: "shared",
              type: "topic",
              heading: "Tokens",
              snippet: "Use CSS variables for color tokens.",
            },
          ],
        }}
      />
    );
    expect(container.querySelector('[data-tool-card="knowledge_search"]')).not.toBeNull();
    expect(container.textContent).toContain("Design Guide");
    expect(container.textContent).toContain("wiki/Design Guide.md");
    expect(container.textContent).toContain("Use CSS variables for color tokens.");

    fireEvent.click(getByRole("button", { name: "Open page" }));
    expect(window.location.hash).toBe("#/knowledge?tab=pages&page=wiki%2FDesign+Guide.md");
  });

  it("renders session_search cards and opens the session route", () => {
    window.location.hash = "";
    const { container, getByRole } = render(
      <ToolResultCard
        name="session_search"
        meta={{
          kind: "session_search",
          mode: "search",
          query: "deploy",
          results: [
            {
              session_id: "sess-42",
              agent: "ops",
              channel: "web",
              title: "Release checklist",
              snippet: "Run make web before release.",
              created_at: 1762876682000,
            },
          ],
        }}
      />
    );
    expect(container.querySelector('[data-tool-card="session_search"]')).not.toBeNull();
    expect(container.textContent).toContain("Release checklist");
    expect(container.textContent).toContain("Run make web before release.");

    fireEvent.click(getByRole("button", { name: "Open session" }));
    expect(window.location.hash).toBe("#/sessions/sess-42");
  });

  it("renders workflow run status card with nodes", () => {
    window.location.hash = "";
    const { container, getByRole } = render(
      <ToolResultCard
        name="workflow"
        meta={{
          kind: "workflow_run",
          workflow_id: "wf-1",
          run_id: "run-9",
          number: 9,
          status: "succeeded",
          trigger: "agent",
          duration_ms: 2400,
          nodes: [{ id: "n1", node: "Fetch", status: "succeeded", duration_ms: 900 }],
        }}
      />
    );
    expect(container.querySelector('[data-tool-card="workflow"]')).not.toBeNull();
    expect(container.textContent).toContain("Workflow run #9");
    expect(container.textContent).toContain("succeeded");
    expect(container.textContent).toContain("Fetch");

    fireEvent.click(getByRole("button", { name: "Open run" }));
    expect(window.location.hash).toBe("#/workflows/wf-1/runs/9");
  });

  it("returns null for tools without a card or missing meta", () => {
    const unknown = render(<ToolResultCard name="bash" meta={{ foo: "bar" }} />);
    expect(unknown.container.firstChild).toBeNull();

    const missing = render(<ToolResultCard name="knowledge_search" meta={null} />);
    expect(missing.container.firstChild).toBeNull();
  });
});
