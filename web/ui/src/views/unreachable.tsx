import { useEffect, useRef } from "react";
import { ApiError } from "../api/client";
import { Button } from "../ui/gr8r";
import { RecoveryCard, RecoveryRow, RunCode } from "./recovery";

/* The shared "Lana isn't answering" door card. Used where the UI used to show
   a bare failure when the daemon did not answer: the auth shell (login, welcome,
   forgot) and the setup restart wait. It retries on its own every 10 s. */

export const UNREACHABLE_RETRY_MS = 10000;

export function isDaemonUnreachable(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    (error.status === 0 || error.code === "network_error")
  );
}

export interface UnreachableCardProps {
  onRetry: () => void | Promise<void>;
  busy?: boolean;
}

export function UnreachableCard({
  onRetry,
  busy = false,
}: UnreachableCardProps) {
  const retryRef = useRef(onRetry);
  useEffect(() => {
    retryRef.current = onRetry;
  });

  useEffect(() => {
    const timer = setInterval(() => {
      void retryRef.current();
    }, UNREACHABLE_RETRY_MS);
    return () => clearInterval(timer);
  }, []);

  return (
    <RecoveryCard
      icon="server-off"
      title="Lana isn't answering"
      body="This page can't reach Lana on this computer. If you typed a message, copy it before you reload the page."
      actions={
        <Button
          variant="primary"
          size="lg"
          block
          loading={busy}
          disabled={busy}
          onClick={() => {
            void onRetry();
          }}
        >
          Try again
        </Button>
      }
      note="Checking again in 10 s…"
    >
      <section className="recovery-rows" aria-label="Start Lana">
        <RecoveryRow label="Lana app">
          Open the Lana app. It starts Lana for you.
        </RecoveryRow>
        <RecoveryRow label="Terminal">
          <RunCode command="lana daemon" />
        </RecoveryRow>
      </section>
    </RecoveryCard>
  );
}
