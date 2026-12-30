import { useState } from "react";
import { Button, cn } from "../ui/gr8r";
import "../styles/pages/decision-text.css";

/* Folding for a failure or a reason: its words matter, but the start tells
   the owner enough to act. */
export const ERROR_FOLD = { chars: 300, lines: 6, visible: 5 } as const;

/* The words of a question, complete and with their lines. A long text starts
   folded and says so, because an approval counts for all of it. */
export function DecisionText({
  text,
  chars = 900,
  lines = 12,
  visible = 9,
}: {
  text: string;
  /* Fold when the text is longer than this many characters or lines. */
  chars?: number;
  lines?: number;
  /* How many lines stay visible while folded. */
  visible?: number;
}) {
  const [open, setOpen] = useState(false);
  const long = text.length > chars || text.split("\n").length > lines;
  if (!text) return null;
  const folded = long && !open;
  return (
    <div className="tk-decision-text">
      <p className={cn("tk-pre", folded && "is-folded")} style={folded ? { maxHeight: `calc(${visible} * 1.45em)` } : undefined}>
        {text}
      </p>
      {long ? (
        <Button size="sm" variant="ghost" icon={open ? "chevron-up" : "chevron-down"} aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Show less" : "Show all " + text.length.toLocaleString("en-US") + " characters"}
        </Button>
      ) : null}
    </div>
  );
}
