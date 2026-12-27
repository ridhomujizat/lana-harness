import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";

import { displayAgentName } from "./task-model";
import { AgentMark } from "./task-parts";

/* The marks for Command Code, DeepSeek Harness and OMP, and the OMP label. */

describe("AgentMark", () => {
  it.each(["command-code", "commandcode", "cmd"])("shows the Command Code logo for %s", (name) => {
    const { container } = render(<AgentMark name={name} />);
    expect(container.querySelector(".tk-agent.is-tool")).not.toBeNull();
    expect(container.querySelector('[data-logo="commandcode"]')).not.toBeNull();
  });

  it("shows the DeepSeek logo for dsh", () => {
    const { container } = render(<AgentMark name="dsh" />);
    expect(container.querySelector(".tk-agent.is-tool")).not.toBeNull();
    expect(container.querySelector('[data-logo="deepseek"]')).not.toBeNull();
  });

  it("shows the OMP tile for omp, not the Lana avatar", () => {
    const { container } = render(<AgentMark name="omp" />);
    expect(screen.getByText("π")).toBeTruthy();
    expect(container.querySelector(".tk-agent.is-tool")).not.toBeNull();
    expect(container.querySelector(".tk-agent.is-avatar")).toBeNull();
  });
});

describe("displayAgentName", () => {
  it("names omp as OMP", () => {
    expect(displayAgentName("omp")).toBe("OMP");
  });
});
