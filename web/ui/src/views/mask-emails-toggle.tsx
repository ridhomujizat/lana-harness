import { maskEmails, setMaskEmails, useMaskEmails } from "../lib/mask-email";
import { Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";

/* The switch for email masking (lib/mask-email): an icon button in the
   Workbench usage popover, a labelled button on the Router pages. */
export function MaskEmailsToggle({ compact = false, size = "sm" }: { compact?: boolean; size?: "sm" | "md" }) {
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
        <Ic name={on ? "eye-off" : "eye"} size={16} />
      </button>
    );
  }
  return (
    <Button
      variant="secondary"
      size={size}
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

/* A text with its emails masked while masking is on; hovering it shows the
   emails. Screen readers read the masked text. */
export function EmailText({ text }: { text: string }) {
  const on = useMaskEmails();
  const masked = on ? maskEmails(text) : text;
  if (masked === text) return <>{text}</>;
  return (
    <span className="email-mask">
      <span className="email-mask-hid">{masked}</span>
      <span className="email-mask-real" aria-hidden="true">
        {text}
      </span>
    </span>
  );
}
