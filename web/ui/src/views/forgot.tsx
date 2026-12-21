import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { errorMessage, isErrorCode, setCSRF } from "../api/client";
import { authState, resetTelegram, resetVerify } from "../api/auth";
import { useAnnounce } from "../ui/ui";
import { Ic } from "../ui/icons";
import { Button, Field, Input } from "../ui/gr8r";
import { SetupShell } from "./setup";
import { PasswordField } from "./login";
import { ResetPasswordRow } from "./recovery";
import { UnreachableCard, isDaemonUnreachable } from "./unreachable";

/* Forgot password (REQ-WLG-004, REQ-WLG-005, mockups 3 and 4). The owner picks
   a Telegram code or follows the Terminal command for a new password, then
   sets a new password. The Telegram row only appears while GET /v1/auth/state
   reports it is available. */

const MIN_PASSWORD = 8;
const SHORT_PASSWORD_TEXT = "Use at least 8 characters.";
const MISMATCH_TEXT = "The two passwords do not match.";
const INVALID_CODE_TEXT = "That code is not right.";
const CODE_EXPIRED_TEXT = "Ask for a new code.";
const TELEGRAM_UNAVAILABLE_TEXT = "Telegram reset is not available.";
const TOO_MANY_ATTEMPTS_TEXT =
  "Too many tries. Wait 5 minutes or reset your password.";

type ForgotMode = "options" | "code";

function telegramErrorText(error: unknown): string {
  if (isErrorCode(error, "too_many_attempts")) {
    return TOO_MANY_ATTEMPTS_TEXT;
  }
  if (isErrorCode(error, "telegram_unavailable")) {
    return TELEGRAM_UNAVAILABLE_TEXT;
  }
  return errorMessage(error);
}

export interface ForgotPageProps {
  onLoggedIn: (csrf: string) => void;
}

export function ForgotPage({ onLoggedIn }: ForgotPageProps) {
  const announce = useAnnounce();
  const [telegramReset, setTelegramReset] = useState(false);
  const [mode, setMode] = useState<ForgotMode>("options");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [code, setCode] = useState("");
  const [codeError, setCodeError] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [passwordError, setPasswordError] = useState("");
  const [confirmError, setConfirmError] = useState("");
  const [unreachable, setUnreachable] = useState(false);
  const [authCheck, setAuthCheck] = useState(0);

  useEffect(() => {
    let alive = true;
    authState()
      .then((state) => {
        if (alive) {
          setUnreachable(false);
          setTelegramReset(Boolean(state && state.telegram_reset));
        }
      })
      .catch((failure) => {
        if (alive && isDaemonUnreachable(failure)) {
          setUnreachable(true);
        }
        /* Keep the link rows; Telegram stays hidden. */
      });
    return () => {
      alive = false;
    };
  }, [authCheck]);

  async function sendCode() {
    if (busy) {
      return;
    }
    setBusy(true);
    setError("");
    try {
      await resetTelegram();
      setMode("code");
      announce("Code sent to Telegram.");
    } catch (failure) {
      if (isDaemonUnreachable(failure)) {
        setUnreachable(true);
        announce("Could not reach Lana.");
      } else {
        const message = telegramErrorText(failure);
        setError(message);
        announce("Could not send the code. " + message);
      }
    } finally {
      setBusy(false);
    }
  }

  async function submitCode(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) {
      return;
    }
    const trimmedCode = code.trim();
    const nextCodeError = trimmedCode ? "" : "Enter the code.";
    const nextPasswordError =
      password.length < MIN_PASSWORD ? SHORT_PASSWORD_TEXT : "";
    const nextConfirmError = password !== confirm ? MISMATCH_TEXT : "";
    setCodeError(nextCodeError);
    setPasswordError(nextPasswordError);
    setConfirmError(nextConfirmError);
    if (nextCodeError || nextPasswordError || nextConfirmError) {
      announce("Check the fields and try again.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const session = await resetVerify(trimmedCode, password);
      setCSRF(session.csrf);
      announce("New password set.");
      onLoggedIn(session.csrf);
    } catch (failure) {
      if (isDaemonUnreachable(failure)) {
        setUnreachable(true);
        announce("Could not reach Lana.");
        return;
      }
      if (isErrorCode(failure, "invalid_code")) {
        setCodeError(INVALID_CODE_TEXT);
      } else if (isErrorCode(failure, "code_expired")) {
        setError(CODE_EXPIRED_TEXT);
      } else {
        setError(errorMessage(failure));
      }
      announce("Could not set the password.");
    } finally {
      setBusy(false);
    }
  }

  if (unreachable) {
    return (
      <SetupShell step="unlock" variant="door">
        <UnreachableCard
          onRetry={() => setAuthCheck((value) => value + 1)}
        />
      </SetupShell>
    );
  }

  if (mode === "code") {
    return (
      <SetupShell step="unlock" variant="door">
        <h1>Enter the code</h1>
        <p className="sub">We sent it to Telegram. It works for 10 minutes.</p>

        <form className="auth-form" onSubmit={submitCode}>
          <Field label="Code" htmlFor="reset-code" error={codeError}>
            <Input
              id="reset-code"
              className="code-input"
              inputMode="numeric"
              autoComplete="one-time-code"
              spellCheck={false}
              value={code}
              disabled={busy}
              onChange={(event) => {
                setCode(event.target.value);
                setCodeError("");
              }}
            />
          </Field>
          <PasswordField
            id="reset-password"
            label="New password"
            value={password}
            autoComplete="new-password"
            hint="At least 8 characters."
            error={passwordError}
            disabled={busy}
            onChange={(value) => {
              setPassword(value);
              setPasswordError("");
            }}
          />
          <PasswordField
            id="reset-confirm"
            label="Type it again"
            value={confirm}
            autoComplete="new-password"
            error={confirmError}
            disabled={busy}
            onChange={(value) => {
              setConfirm(value);
              setConfirmError("");
            }}
          />
          {error ? (
            <div className="alert danger" role="alert">
              <Ic name="circle-alert" size={15} />
              <span>{error}</span>
            </div>
          ) : null}
          <Button type="submit" variant="primary" size="lg" block loading={busy} disabled={busy}>
            Set new password
          </Button>
        </form>

        <p className="auth-foot">
          No message?{" "}
          <button type="button" className="link" disabled={busy} onClick={sendCode}>
            Send a new code
          </button>
        </p>
      </SetupShell>
    );
  }

  return (
    <SetupShell step="unlock" variant="door">
      <h1>Reset your password</h1>
      <p className="sub">Choose how you want to prove it is you.</p>

      {telegramReset ? (
        <ul className="reset-list">
          <li>
            <div className="grow">
              <h2>Send a code to Telegram</h2>
              <p>We send a 6-digit code to your private chat on Telegram.</p>
            </div>
            <Button variant="primary" disabled={busy} onClick={sendCode}>
              Send code
            </Button>
          </li>
        </ul>
      ) : null}

      <ResetPasswordRow />

      {error ? (
        <div className="alert danger" role="alert">
          <Ic name="circle-alert" size={15} />
          <span>{error}</span>
        </div>
      ) : null}

      <p className="auth-foot">
        <a className="link" href="#/login">
          Back to log in
        </a>
      </p>
    </SetupShell>
  );
}
