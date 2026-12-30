import { render } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { useActiveInView } from "./use-active-in-view";

function Row({ active }: { active: string }) {
  const ref = useActiveInView<HTMLDivElement>(".on", active);
  return (
    <div ref={ref} data-testid="row">
      {["a", "b"].map((k) => (
        <span key={k} data-k={k} className={k === active ? "on" : undefined} />
      ))}
    </div>
  );
}

test("scrolls the row only when the active item is outside it", () => {
  vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(300);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    const [left, width] = this.dataset.k === "b" ? [500, 100] : this.dataset.k === "a" ? [0, 100] : [0, 300];
    return { left, width, right: left + width } as DOMRect;
  });
  const { getByTestId, rerender } = render(<Row active="a" />);
  expect(getByTestId("row").scrollLeft).toBe(0);
  rerender(<Row active="b" />);
  expect(getByTestId("row").scrollLeft).toBe(400);
});
