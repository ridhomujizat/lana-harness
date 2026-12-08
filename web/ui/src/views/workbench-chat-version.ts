/* The chat reads Claude Code's screen to show its dialogs (spec 71), and
   Claude Code changes how those dialogs look between versions. This is the
   newest version the screen parser was checked against: the fixtures in
   internal/workbench/claudechat/testdata/screens/v339-*.txt. Bump it after a
   live retest of a newer Claude Code. */
export const CLAUDE_TESTED_VERSION = "2.1.339";

const ACK_KEY = "lana.wbc.version-ack";

function parts(v: string): number[] | null {
  const m = /^(\d+)\.(\d+)\.(\d+)/.exec(v.trim());
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : null;
}

/* Whether version is newer than the tested one; false when either does
   not parse. */
export function isUntestedClaude(version: string, tested = CLAUDE_TESTED_VERSION): boolean {
  const a = parts(version);
  const b = parts(tested);
  if (!a || !b) return false;
  for (let i = 0; i < 3; i++) {
    if (a[i]! !== b[i]!) return a[i]! > b[i]!;
  }
  return false;
}

/* The version whose notice was dismissed ("Got it"), so it is shown once
   per new version. */
export function ackedVersion(): string {
  try {
    return localStorage.getItem(ACK_KEY) || "";
  } catch {
    return "";
  }
}

export function ackVersion(version: string): void {
  try {
    localStorage.setItem(ACK_KEY, version);
  } catch {
    /* private mode: the notice comes back next load */
  }
}
