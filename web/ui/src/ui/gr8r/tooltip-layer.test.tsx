import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { placeTooltip, TooltipLayer } from "./tooltip-layer";

function domRect(left: number, top: number, width: number, height: number): DOMRect {
  return {
    left,
    top,
    right: left + width,
    bottom: top + height,
    width,
    height,
    x: left,
    y: top,
    toJSON: () => ({}),
  } as DOMRect;
}

function pointerEvent(
  type: string,
  init: { pointerType?: string; relatedTarget?: EventTarget | null } = {}
): Event {
  const event = new Event(type, { bubbles: true, cancelable: true });
  Object.defineProperty(event, "pointerType", {
    value: init.pointerType ?? "mouse",
  });
  Object.defineProperty(event, "relatedTarget", {
    value: init.relatedTarget ?? null,
  });
  return event;
}

function installGeometry(
  triggerRect: DOMRect,
  viewport: { width: number; height: number } = { width: 800, height: 600 }
): void {
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(viewport.width);
  vi.spyOn(window, "innerHeight", "get").mockReturnValue(viewport.height);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(
    function (this: HTMLElement) {
      if (this.getAttribute("role") === "tooltip") {
        return domRect(0, 0, 60, 20);
      }
      return triggerRect;
    }
  );
}

function renderLayer(trigger: HTMLElement) {
  if (!trigger.isConnected) {
    document.body.appendChild(trigger);
  }
  return render(<TooltipLayer />);
}

function hover(trigger: HTMLElement): void {
  fireEvent(trigger, pointerEvent("pointerover", { pointerType: "mouse" }));
}

function installPopoverStubs(): {
  showPopover: ReturnType<typeof vi.fn>;
  hidePopover: ReturnType<typeof vi.fn>;
  restore: () => void;
} {
  const showPopover = vi.fn();
  const hidePopover = vi.fn();
  const showDescriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "showPopover"
  );
  const hideDescriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "hidePopover"
  );
  Object.defineProperty(HTMLElement.prototype, "showPopover", {
    configurable: true,
    value: showPopover,
  });
  Object.defineProperty(HTMLElement.prototype, "hidePopover", {
    configurable: true,
    value: hidePopover,
  });
  const restore = () => {
    if (showDescriptor) {
      Object.defineProperty(
        HTMLElement.prototype,
        "showPopover",
        showDescriptor
      );
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, "showPopover");
    }
    if (hideDescriptor) {
      Object.defineProperty(
        HTMLElement.prototype,
        "hidePopover",
        hideDescriptor
      );
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, "hidePopover");
    }
  };
  return { showPopover, hidePopover, restore };
}

async function flushMutations(): Promise<void> {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

describe("TooltipLayer", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("shows below the element after 350 ms, not before", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Save");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(349);
    });
    expect(screen.queryByRole("tooltip")).toBeNull();

    act(() => {
      vi.advanceTimersByTime(1);
    });
    const tip = screen.getByRole("tooltip");
    expect(tip.textContent).toBe("Save");
    expect(tip.className).toContain("tooltip-layer");
    expect(tip.style.position).toBe("fixed");
    expect(tip.style.left).toBe("110px");
    expect(tip.style.top).toBe("126px");
    trigger.remove();
  });

  it("shows above with data-tip-pos=top", () => {
    installGeometry(domRect(100, 300, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Settings");
    trigger.setAttribute("data-tip-pos", "top");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    const tip = screen.getByRole("tooltip");
    expect(tip.style.top).toBe("274px");
    expect(tip.style.left).toBe("110px");
    trigger.remove();
  });

  it("flips above when there is no room below", () => {
    installGeometry(domRect(100, 360, 80, 20), { width: 800, height: 400 });
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Status");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    const tip = screen.getByRole("tooltip");
    expect(tip.style.top).toBe("334px");
    trigger.remove();
  });

  it("clamps at the left and right viewport edges", () => {
    installGeometry(domRect(0, 100, 40, 20));
    const leftTrigger = document.createElement("button");
    leftTrigger.type = "button";
    leftTrigger.setAttribute("data-tip", "Left");
    document.body.appendChild(leftTrigger);
    const view = renderLayer(leftTrigger);

    hover(leftTrigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").style.left).toBe("8px");

    view.unmount();
    leftTrigger.remove();

    installGeometry(domRect(760, 100, 40, 20));
    const rightTrigger = document.createElement("button");
    rightTrigger.type = "button";
    rightTrigger.setAttribute("data-tip", "Right");
    document.body.appendChild(rightTrigger);
    renderLayer(rightTrigger);

    hover(rightTrigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").style.left).toBe("732px");
    rightTrigger.remove();
  });

  it("positions data-tip-pos=right and flips left at the right edge", () => {
    installGeometry(domRect(100, 100, 60, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "More");
    trigger.setAttribute("data-tip-pos", "right");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").style.left).toBe("168px");
    expect(screen.getByRole("tooltip").style.top).toBe("100px");

    fireEvent(trigger, pointerEvent("pointerout"));
    trigger.remove();
  });

  it("hides on pointerout and on scroll", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Close");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();

    fireEvent(
      trigger,
      pointerEvent("pointerout", {
        pointerType: "mouse",
        relatedTarget: document.body,
      })
    );
    expect(screen.queryByRole("tooltip")).toBeNull();

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();

    fireEvent.scroll(window);
    expect(screen.queryByRole("tooltip")).toBeNull();
    trigger.remove();
  });

  it("updates the text while shown and hides when data-tip empties", async () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Close");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    const tip = screen.getByRole("tooltip");
    expect(tip.textContent).toBe("Close");

    trigger.setAttribute("data-tip", "Click again to close");
    await flushMutations();
    expect(screen.getByRole("tooltip").textContent).toBe("Click again to close");

    trigger.setAttribute("data-tip", "");
    await flushMutations();
    expect(screen.queryByRole("tooltip")).toBeNull();
    trigger.remove();
  });

  it("shows nothing for pointerType touch", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Touch");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    fireEvent(trigger, pointerEvent("pointerover", { pointerType: "touch" }));
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).toBeNull();
    trigger.remove();
  });

  it("shows nothing for an element with an empty data-tip", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).toBeNull();
    trigger.remove();
  });

  it("shows data-tip-compact when the element has no visible text", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("span");
    trigger.setAttribute("data-tip-compact", "Idle");
    Object.defineProperty(trigger, "innerText", {
      configurable: true,
      get: () => "",
    });
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").textContent).toBe("Idle");
    trigger.remove();
  });

  it("shows data-tip-compact when the element has font-size 0", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("span");
    trigger.setAttribute("data-tip-compact", "Working");
    trigger.textContent = "Working";
    trigger.style.fontSize = "0px";
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").textContent).toBe("Working");
    trigger.remove();
  });

  it("does not show data-tip-compact when its text fits", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("span");
    trigger.setAttribute("data-tip-compact", "Idle");
    Object.defineProperty(trigger, "innerText", {
      configurable: true,
      get: () => "Idle",
    });
    Object.defineProperty(trigger, "scrollWidth", {
      configurable: true,
      get: () => 20,
    });
    Object.defineProperty(trigger, "clientWidth", {
      configurable: true,
      get: () => 20,
    });
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).toBeNull();
    trigger.remove();
  });

  it("keeps a newline in the rendered tooltip text", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "main · worktree\nReported by claude");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.getByRole("tooltip").textContent).toBe(
      "main · worktree\nReported by claude"
    );
    trigger.remove();
  });

  it("shows and hides the tooltip with the popover API", () => {
    const stubs = installPopoverStubs();
    try {
      installGeometry(domRect(100, 100, 80, 20));
      const trigger = document.createElement("button");
      trigger.type = "button";
      trigger.setAttribute("data-tip", "Save");
      document.body.appendChild(trigger);
      renderLayer(trigger);

      hover(trigger);
      act(() => {
        vi.advanceTimersByTime(350);
      });
      const tip = document.querySelector<HTMLElement>('[role="tooltip"]');
      expect(tip).not.toBeNull();
      expect(tip?.getAttribute("popover")).toBe("manual");
      expect(stubs.showPopover).toHaveBeenCalledTimes(1);
      expect(stubs.showPopover.mock.contexts[0]).toBe(tip);

      fireEvent(trigger, pointerEvent("pointerout"));
      expect(document.querySelector('[role="tooltip"]')).toBeNull();
      expect(stubs.hidePopover).toHaveBeenCalledTimes(1);
      expect(stubs.hidePopover.mock.contexts[0]).toBe(tip);
      trigger.remove();
    } finally {
      stubs.restore();
    }
  });

  it("hides when a dialog opens", async () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Save");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();

    const dialog = document.createElement("dialog");
    document.body.appendChild(dialog);
    dialog.setAttribute("open", "");
    await flushMutations();
    expect(screen.queryByRole("tooltip")).toBeNull();
    dialog.remove();
    trigger.remove();
  });

  it("stays visible when an unrelated element scrolls", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Save");
    document.body.appendChild(trigger);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();

    const unrelated = document.createElement("div");
    document.body.appendChild(unrelated);
    act(() => {
      unrelated.dispatchEvent(new Event("scroll"));
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();
    unrelated.remove();
    trigger.remove();
  });

  it("hides when an ancestor of the trigger scrolls", () => {
    installGeometry(domRect(100, 100, 80, 20));
    const wrapper = document.createElement("div");
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.setAttribute("data-tip", "Save");
    wrapper.appendChild(trigger);
    document.body.appendChild(wrapper);
    renderLayer(trigger);

    hover(trigger);
    act(() => {
      vi.advanceTimersByTime(350);
    });
    expect(screen.queryByRole("tooltip")).not.toBeNull();

    act(() => {
      wrapper.dispatchEvent(new Event("scroll"));
    });
    expect(screen.queryByRole("tooltip")).toBeNull();
    wrapper.remove();
  });
});

describe("placeTooltip", () => {
  it("places right, and clamps", () => {
    const viewport = { width: 400, height: 300 };
    const tip = { width: 60, height: 20 };

    expect(
      placeTooltip(domRect(100, 100, 40, 20), tip, "right", viewport)
    ).toEqual({ left: 148, top: 100 });

    expect(
      placeTooltip(domRect(350, 100, 40, 20), tip, "right", viewport)
    ).toEqual({ left: 282, top: 100 });

    expect(
      placeTooltip(domRect(0, 0, 40, 20), tip, "top", viewport)
    ).toEqual({ left: 8, top: 26 });
  });
});
