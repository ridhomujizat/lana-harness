/* The "drop here" state of a drop target. A dragenter/dragleave counter gets
   out of step (a child removed mid-drag, a drag cancelled with Esc or ended
   outside the window, WebKit skipping dragleave), and the highlight then sticks
   after the drag is over. Instead:
   - dragover turns the state on; browsers repeat it while the pointer is over
     the target, even when it does not move;
   - dragleave turns it off unless the pointer went to a child of the target;
   - when no dragover comes for IDLE_MS, the drag is gone: the state goes off. */

export const DRAG_IDLE_MS = 1000;

export interface DragHover {
  /* Call on dragenter and dragover. */
  over: () => void;
  /* Call on dragleave with the event's currentTarget and relatedTarget. */
  leave: (target: EventTarget | null, related: EventTarget | null) => void;
  /* Call on drop, and when the target goes away. */
  end: () => void;
}

export function createDragHover(set: (active: boolean) => void, idleMs = DRAG_IDLE_MS): DragHover {
  let active = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const put = (value: boolean) => {
    if (active === value) return;
    active = value;
    set(value);
  };
  const end = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
    put(false);
  };
  return {
    over: () => {
      put(true);
      if (timer !== undefined) clearTimeout(timer);
      timer = setTimeout(end, idleMs);
    },
    leave: (target, related) => {
      if (related instanceof Node && target instanceof Node && target.contains(related)) return;
      end();
    },
    end,
  };
}
