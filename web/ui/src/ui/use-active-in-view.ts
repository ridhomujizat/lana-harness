import { useEffect, useRef } from "react";

/* On a narrow screen a row of tabs scrolls sideways: bring the active one into
   view, so the owner sees where they are. */
export function useActiveInView<T extends HTMLElement>(selector: string, active: string) {
  const ref = useRef<T>(null);
  useEffect(() => {
    const row = ref.current;
    const item = row?.querySelector<HTMLElement>(selector);
    if (!row || !item || row.scrollWidth <= row.clientWidth) {
      return;
    }
    const r = row.getBoundingClientRect();
    const i = item.getBoundingClientRect();
    if (i.left < r.left || i.right > r.right) {
      row.scrollLeft += i.left - r.left - (r.width - i.width) / 2;
    }
  }, [selector, active]);
  return ref;
}
