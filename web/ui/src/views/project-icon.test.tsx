import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { PROJECT_COLORS } from "../api/projects";
import { ProjectIcon } from "./project-icon";

function cssValue(property: "background" | "color", value: string): string {
  const probe = document.createElement("span");
  probe.style[property] = value;
  return probe.style[property];
}

describe("ProjectIcon", () => {
  it("renders a tinted rounded tile with the Lucide icon", () => {
    const { container } = render(
      <ProjectIcon icon="rocket" color="violet" />
    );
    const tile = container.querySelector<HTMLElement>(".project-icon");
    expect(tile).toBeTruthy();
    expect(tile?.getAttribute("data-icon")).toBe("rocket");
    expect(tile?.getAttribute("aria-hidden")).toBe("true");
    expect(tile?.style.width).toBe("32px");
    expect(tile?.style.height).toBe("32px");
    expect(parseFloat(tile?.style.borderRadius || "")).toBeCloseTo(
      32 / 4.5,
      3
    );
    expect(tile?.style.background).toBe(
      cssValue("background", PROJECT_COLORS.violet.bg)
    );
    expect(tile?.style.color).toBe(cssValue("color", PROJECT_COLORS.violet.fg));
    const svg = tile?.querySelector("svg");
    expect(svg).toBeTruthy();
    expect(svg?.getAttribute("width")).toBe("16");
    expect(svg?.getAttribute("height")).toBe("16");
    expect(svg?.getAttribute("viewBox")).toBe("0 0 24 24");
    expect(svg?.innerHTML).toContain("path");
  });

  it("uses the gray token pair and scales with size", () => {
    const { container } = render(
      <ProjectIcon icon="folder" color="gray" size={40} />
    );
    const tile = container.querySelector<HTMLElement>(".project-icon");
    expect(tile?.style.width).toBe("40px");
    expect(tile?.style.height).toBe("40px");
    expect(parseFloat(tile?.style.borderRadius || "")).toBeCloseTo(
      40 / 4.5,
      2
    );
    expect(tile?.style.background).toBe(
      cssValue("background", PROJECT_COLORS.gray.bg)
    );
    expect(tile?.style.color).toBe(cssValue("color", PROJECT_COLORS.gray.fg));
    expect(tile?.querySelector("svg")?.getAttribute("width")).toBe("20");
  });

  it("falls back to the folder icon for an unknown name", () => {
    const view = render(
      <>
        <ProjectIcon icon="not-an-icon" color="blue" />
        <ProjectIcon icon="folder" color="blue" />
      </>
    );
    const [fallback, folder] = Array.from(
      view.container.querySelectorAll<HTMLElement>(".project-icon")
    );
    expect(fallback?.getAttribute("data-icon")).toBe("folder");
    expect(fallback?.innerHTML).toBe(folder?.innerHTML);
  });

  it("applies a caller class name", () => {
    const { container } = render(
      <ProjectIcon icon="star" color="amber" className="sm" />
    );
    expect(container.querySelector(".project-icon")?.className).toBe(
      "project-icon sm"
    );
  });
});
