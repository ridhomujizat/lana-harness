import { useEffect } from "react";
import { getSetup } from "../api/setup";
import { go } from "./setup-shell";
import { ConnectStep } from "./setup-models";
import { ReviewStep } from "./setup-review";

export { SetupShell } from "./setup-shell";
export type { SetupShellProps } from "./setup-shell";

/* Setup wizard (REQ-WEB-032, REQ-WEB-033, REQ-WEB-034): unlock → connect →
   review. The shell and the progress are shared with the Unlock step in
   views/login.tsx; the connect step lives in views/setup-models.tsx and the
   review step in views/setup-review.tsx. The old model, agent, persona, and
   ready routes redirect to Review so old links still work. */

/* Returns the boolean `needed` flag of API-WEB-018. Errors are rethrown, not
   turned into `false`: the caller decides whether to show the wizard, a retry,
   or an error. A silent `false` would hide first-run setup when the daemon
   cannot answer. */
export async function setupNeeded(): Promise<boolean> {
  const status = await getSetup();
  return Boolean(status && status.needed);
}

function ReviewRedirect() {
  useEffect(() => {
    go("review");
  }, []);
  /* Show Review while the hash catches up, so an old link never flashes blank. */
  return <ReviewStep />;
}

export interface SetupWizardProps {
  step?: string;
}

export function SetupWizard({ step }: SetupWizardProps) {
  switch (step) {
    case "review":
      return <ReviewStep />;
    case "model":
    case "agent":
    case "persona":
    case "ready":
      /* The old model, agent, and persona steps left the flow. */
      return <ReviewRedirect />;
    case "connect":
    case "provider":
    default:
      return <ConnectStep />;
  }
}
