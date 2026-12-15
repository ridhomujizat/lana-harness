import { setMaskEmails, useMaskEmails } from "../lib/mask-email";
import { Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";

/* The switch for email masking (lib/mask-email): an icon button in the
   Workbench usage popover, a labelled button on the Router pages. */
export function MaskEmailsToggle({ compact = false }: { compact?: boolean }) {
  const on = useMaskEmails();
  const tip = on ? "Show emails" : "Hide emails";
  if (compact) {
    return (
      <button
        type="button"
        className={"wb-icon-btn" + (on ? " is-on" : "")}
        aria-label="Hide emails"
        aria-pressed={on}
        data-tip={tip}
        onClick={() => setMaskEmails(!on)}
      >
        <Ic name={on ? "eye-off" : "eye"} size={15} />
      </button>
    );
  }
  return (
    <Button
      variant="secondary"
      size="sm"
      className="rt-mask-btn"
      icon={on ? "eye" : "eye-off"}
      aria-label={tip}
      aria-pressed={on}
      onClick={() => setMaskEmails(!on)}
    >
      <span className="rt-mask-label">{tip}</span>
    </Button>
  );
}
