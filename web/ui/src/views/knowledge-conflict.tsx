import { useEffect, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import { getMemoryConflict, getMemorySync, resolveMemoryConflict } from "../api/memory-sync";
import type { MemoryVersion } from "../api/memory-sync";
import { Badge, Button } from "../ui/gr8r";

/* Spec 97 REQ-MSY-013 and 023: a note that two laptops changed without knowing
   of each other keeps both versions until the owner picks one. A daemon that
   cannot answer means no notice; the note itself always shows. */

const NONE: MemoryVersion[] = [];

export function useNoteVersions(project: string, id: string, version: number): MemoryVersion[] {
  const key = version + " " + project + "/" + id;
  const [result, setResult] = useState<{ key: string; versions: MemoryVersion[] }>();
  useEffect(() => {
    const controller = new AbortController();
    getMemoryConflict(project, id, controller.signal)
      .then((answer) => {
        const versions = Array.isArray(answer?.versions) ? answer.versions : NONE;
        if (!controller.signal.aborted) setResult({ key, versions });
      })
      .catch(() => {});
    return () => controller.abort();
  }, [key, project, id]);
  return result?.key === key && result.versions.length > 1 ? result.versions : NONE;
}

/* The ids of the notes with a conflict. A new seen value asks again. */
export function useProjectConflicts(project: string, seen: unknown): Set<string> {
  const [ids, setIds] = useState<Set<string>>(() => new Set());
  useEffect(() => {
    const controller = new AbortController();
    getMemorySync(controller.signal)
      .then((status) => {
        const found = status?.projects?.find((item) => item.id === project);
        if (!controller.signal.aborted) setIds(new Set((found?.conflicts || []).map((note) => note.id)));
      })
      .catch(() => {});
    return () => controller.abort();
  }, [project, seen]);
  return ids;
}

function changedAt(time: string): string {
  const date = new Date(time);
  return Number.isNaN(date.getTime())
    ? ""
    : date.toLocaleString("en-GB", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });
}

/* A line that another version lacks is marked. */
function VersionText({ text, others }: { text: string; others: string[] }) {
  const known = others.map((other) => new Set(other.split("\n")));
  return text.split("\n").map((line, index) => (
    <span key={index}>
      {index > 0 ? "\n" : ""}
      {line.trim() && known.some((lines) => !lines.has(line)) ? <mark>{line}</mark> : line}
    </span>
  ));
}

export function ConflictNotice({ project, id, versions, onKept, onChanged }: {
  project: string;
  id: string;
  versions: MemoryVersion[];
  onKept: (version: MemoryVersion) => void;
  /* The versions are no longer the ones on the screen. */
  onChanged: () => void;
}) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const laptops = Array.from(new Set(versions.map((version) => version.device_name).filter(Boolean)));
  const live = versions.filter((version) => !version.deleted);
  const sameText = live.length === versions.length && new Set(live.map((v) => v.description + "\n" + v.body)).size === 1;

  async function keep(version: MemoryVersion) {
    setBusy(version.revision);
    setError("");
    try {
      await resolveMemoryConflict({
        project, id, keep: version.revision, seen: versions.map((item) => item.revision),
      });
      onKept(version);
    } catch (failure) {
      if (failure instanceof ApiError && failure.status === 409) onChanged();
      else setError(errorMessage(failure));
    } finally {
      setBusy("");
    }
  }

  return (
    <section className="kn-notice kn-conflict" aria-label="Conflict">
      <strong>
        {laptops.length > 1
          ? laptops.slice(0, -1).join(", ") + " and " + laptops.at(-1) + " changed this note"
          : "This note has " + versions.length + " versions"}
      </strong>
      <p>
        The changes were made before the laptops could sync. Pick the version to keep on every laptop. Text that you do not
        keep is saved in the project&apos;s <code>.conflicts</code> folder on this laptop.
        {sameText ? " The text is the same; only the other names or the expiry date differ." : null}
      </p>
      {error ? <p role="alert" className="kn-conflict-error">{error}</p> : null}
      <div className="kn-versions">
        {versions.map((version) => {
          const others = live.filter((item) => item !== version);
          const from = version.device_name || "an unknown laptop";
          return (
            <section key={version.revision} className="kn-version" aria-label={"Version from " + from}>
              <header>
                <strong>{version.deleted ? "Deleted on " + from : from}</strong>
                {version.current ? <Badge tone="gray">Shown below</Badge> : null}
                <span className="kn-quiet">{changedAt(version.time)}</span>
              </header>
              {version.deleted ? (
                <p>Keeping this version archives the note on every laptop.</p>
              ) : (
                <div className="kn-code" tabIndex={0} role="group" aria-label={"Text from " + from}>
                  <VersionText text={version.description} others={others.map((item) => item.description)} />
                  {"\n\n"}
                  <VersionText text={version.body} others={others.map((item) => item.body)} />
                </div>
              )}
              <Button
                variant="secondary"
                size="sm"
                loading={busy === version.revision}
                disabled={Boolean(busy)}
                onClick={() => void keep(version)}
              >
                Keep this version
              </Button>
            </section>
          );
        })}
      </div>
    </section>
  );
}
