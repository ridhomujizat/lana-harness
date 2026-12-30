import { useEffect, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import { MANIFEST_TEMPLATE, addPackage, openToolboxStream } from "../api/toolbox";
import type { PackageState, PackageView } from "../api/toolbox";
import { Ic } from "../ui/icons";
import { Badge, Button, Modal, Textarea } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";

/* Shared parts of the installable tools (spec 34): the Connect page lists them
   and tool-detail.tsx shows one. */

export const STATE_TONES: Record<PackageState, BadgeTone> = {
  installed: "green",
  installing: "accent",
  missing: "gray",
  too_old: "amber",
  broken: "red",
  failed: "red",
};

export const STATE_WORDS: Record<PackageState, string> = {
  installed: "Installed",
  installing: "Installing",
  missing: "Not installed",
  too_old: "Update needed",
  broken: "Broken",
  failed: "Install failed",
};

export function isInstalled(pkg: PackageView): boolean {
  return pkg.status === "installed" || pkg.status === "too_old";
}

export function StateBadge({ pkg }: { pkg: PackageView }) {
  const state = pkg.installing ? "installing" : pkg.status;
  return (
    <Badge tone={STATE_TONES[state] || "gray"} dot>
      {STATE_WORDS[state] || state}
      {state === "installed" && pkg.version ? " · " + pkg.version : ""}
    </Badge>
  );
}

export function AppIcon({ pkg, size = "md" }: { pkg: PackageView; size?: "md" | "lg" }) {
  return (
    <span className={"tl-app-ico " + size + (isInstalled(pkg) ? " on" : "")}>
      <Ic name={pkg.icon || "package"} size={20} />
    </span>
  );
}

export interface ManifestIssue {
  field: string;
  message: string;
}

export function manifestIssues(error: unknown): ManifestIssue[] {
  if (!(error instanceof ApiError)) {
    return [];
  }
  const first = error.details[0] as { issues?: ManifestIssue[] } | undefined;
  return first && Array.isArray(first.issues) ? first.issues : [];
}

export function useToolboxStream(onChange: (id: string) => void) {
  useEffect(() => {
    const stream = openToolboxStream(onChange);
    return () => stream.close();
  }, [onChange]);
}

export function AddToolModal({ onClose, onAdded }: { onClose: () => void; onAdded: (pkg: PackageView) => void }) {
  const [text, setText] = useState(MANIFEST_TEMPLATE.replace('id = "obscura"', 'id = "my-tool"'));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [issues, setIssues] = useState<ManifestIssue[]>([]);

  async function save() {
    setBusy(true);
    setError("");
    setIssues([]);
    try {
      onAdded(await addPackage(text));
    } catch (failure) {
      setIssues(manifestIssues(failure));
      setError(errorMessage(failure));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      title="Add a custom tool"
      subtitle="For a program that is not in the list: describe how to find it, how to install it, and the commands lana may run."
      size="lg"
      onClose={onClose}
      footer={
        <>
          <span className="sp" />
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={busy} onClick={() => void save()}>
            Add tool
          </Button>
        </>
      }
    >
      <Textarea
        className="mono tl-manifest"
        rows={20}
        value={text}
        spellCheck={false}
        onChange={(event) => setText(event.target.value)}
        aria-label="Manifest (TOML)"
      />
      {error ? (
        <div className="tl-issues" role="alert">
          <b>{issues.length > 0 ? "Fix the manifest" : error}</b>
          {issues.length > 0 ? (
            <ul>
              {issues.map((issue, index) => (
                <li key={index}>
                  {issue.field ? <code>{issue.field}</code> : null} {issue.message}
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}
    </Modal>
  );
}
