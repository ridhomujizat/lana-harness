import type { ReactNode } from "react";
import { Ic } from "../ui/icons";

/* Shared recovery door card: the 36 px warm icon tile, title, body, tinted
   rows, actions, and an optional note. The expired sign-in link and the
   unreachable daemon screens share this chrome so they read as one flow. */

export interface RecoveryCardProps {
  icon: string;
  title: string;
  body: ReactNode;
  children?: ReactNode;
  actions?: ReactNode;
  note?: ReactNode;
}

export function RecoveryCard({
  icon,
  title,
  body,
  children,
  actions,
  note,
}: RecoveryCardProps) {
  return (
    <div className="recovery">
      <span className="recovery-ic" aria-hidden="true">
        <Ic name={icon} size={18} />
      </span>
      <h1>{title}</h1>
      <p className="recovery-sub">{body}</p>
      {children}
      {actions ? <div className="recovery-actions">{actions}</div> : null}
      {note ? (
        <p className="recovery-note" role="status" aria-live="polite">
          {note}
        </p>
      ) : null}
    </div>
  );
}

export interface RecoveryRowProps {
  label: string;
  children: ReactNode;
}

export function RecoveryRow({ label, children }: RecoveryRowProps) {
  return (
    <div className="recovery-row">
      <span className="recovery-row-label">{label}</span>
      <span className="recovery-row-value">{children}</span>
    </div>
  );
}

export function RunCode({
  verb = "Run",
  command,
}: {
  verb?: string;
  command: string;
}) {
  return (
    <>
      {verb} <code className="recovery-code mono">{command}</code>
    </>
  );
}

/* The first-run expired setup link: there is no password yet, so the owner
   needs a new setup link. Neither public page offers a restart action. */
export function SetupLinkRows() {
  return (
    <section className="recovery-rows" aria-label="GET A NEW SETUP LINK">
      <div className="recovery-label">GET A NEW SETUP LINK</div>
      <RecoveryRow label="Lana app on this Mac">
        Quit Lana from the menu bar and open it again. It opens a new setup
        link.
      </RecoveryRow>
      <RecoveryRow label="Started from Terminal">
        <RunCode command="lana web reset-login" />
      </RecoveryRow>
    </section>
  );
}

/* Forgot password: the Terminal command opens a page that sets a new password,
   so say plainly that the old one stops working. */
export function ResetPasswordRow() {
  return (
    <section className="recovery-rows" aria-label="Reset from Terminal">
      <RecoveryRow label="Terminal">
        <RunCode command="lana web reset-login" />
      </RecoveryRow>
      <div className="recovery-row-value">
        It opens a page where you choose a new password. Your old password
        stops working once you save the new one.
      </div>
    </section>
  );
}
