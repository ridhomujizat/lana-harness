import { useState } from "react";
import { Button, cn } from "../ui/gr8r";
import "../styles/pages/decision-text.css";

/* The words of a question, complete and with their lines. A long text starts
   folded and says so, because an approval counts for all of it. */
export function DecisionText({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 900 || text.split("\n").length > 12;
  if (!text) return null;
  return (
    <div className="tk-decision-text">
      <p className={cn("tk-pre", long && !open && "is-folded")}>{text}</p>
      {long ? (
        <Button size="sm" variant="ghost" icon={open ? "chevron-up" : "chevron-down"} aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Show less" : "Show all " + text.length.toLocaleString("en-US") + " characters"}
        </Button>
      ) : null}
    </div>
  );
}
