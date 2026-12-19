/* eslint-disable react-hooks/set-state-in-effect -- the dialog loads its options when it opens. */
import { useEffect, useMemo, useState } from "react";
import { errorMessage } from "../api/client";
import { listProjects, updateProject } from "../api/projects";
import type { Project } from "../api/projects";
import { sendToRoom } from "../api/rooms";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { contentText } from "../lib/format";
import {
  Button,
  Checkbox,
  Field,
  Modal,
  Select,
  Textarea,
} from "../ui/gr8r";
import "../styles/pages/project-flows.css";

/* Spec 94 wave 2 (PR · 5b): carry the last messages of this chat to the same
   agent in another project. The summary is editable; the original chat stays
   where it is. */

export interface ContinueElsewhereDialogProps {
  fromProject: Project;
  agent: string;
  sessionId: string;
  open: boolean;
  onClose: () => void;
}

const SUMMARY_MAX = 1200;

function textOf(payload: SessionEvent["payload"]): string {
  if (!payload || typeof payload !== "object") {
    return "";
  }
  return contentText((payload as Record<string, unknown>).content);
}

/* The editable summary: the newest messages that fit in about 1200
   characters, one bullet each, oldest first. */
export function summaryFromEvents(events: SessionEvent[]): string {
  const lines: string[] = [];
  for (const event of events) {
    if (event.kind !== "user/message" && event.kind !== "assistant/message") {
      continue;
    }
    const text = textOf(event.payload).replace(/\s+/g, " ").trim();
    if (!text || text.startsWith("<context>") || text.startsWith("<system-update>")) {
      continue;
    }
    lines.push("• " + text);
  }
  const kept: string[] = [];
  let used = 0;
  for (let index = lines.length - 1; index >= 0; index--) {
    const line = lines[index];
    if (!line) {
      continue;
    }
    const add = (kept.length > 0 ? 1 : 0) + line.length;
    if (used + add > SUMMARY_MAX) {
      if (kept.length === 0) {
        kept.unshift(line.slice(0, SUMMARY_MAX - 1) + "…");
      }
      break;
    }
    kept.unshift(line);
    used += add;
  }
  return kept.join("\n");
}

function originalChatHref(project: Project, agent: string, sessionId: string): string {
  return (
    "#/projects/" +
    encodeURIComponent(project.id) +
    "/chats/" +
    encodeURIComponent(agent) +
    "?session=" +
    encodeURIComponent(sessionId)
  );
}

function projectChatHref(projectId: string, agent: string): string {
  return (
    "#/projects/" +
    encodeURIComponent(projectId) +
    "/chats/" +
    encodeURIComponent(agent)
  );
}

function hasAgent(project: Project, agent: string): boolean {
  return project.lead === agent || (project.members || []).includes(agent);
}

export function ContinueElsewhereDialog({
  fromProject,
  agent,
  sessionId,
  open,
  onClose,
}: ContinueElsewhereDialogProps) {
  const [projects, setProjects] = useState<Project[]>([]);
  const [destId, setDestId] = useState("");
  const [summary, setSummary] = useState("");
  const [link, setLink] = useState(true);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) {
      return undefined;
    }
    let alive = true;
    setProjects([]);
    setDestId("");
    setSummary("");
    setLink(true);
    setError("");
    setBusy(false);
    setLoading(true);
    listProjects()
      .then((list) => {
        if (!alive) {
          return;
        }
        const destinations = (Array.isArray(list) ? list : []).filter(
          (project) => project.id !== fromProject.id && !project.archived_at
        );
        setProjects(destinations);
        setDestId(destinations[0]?.id || "");
      })
      .catch((failure) => {
        if (alive) {
          setError(errorMessage(failure));
        }
      });
    listEvents(sessionId, 0, { view: "chat" })
      .then((page) => {
        if (!alive) {
          return;
        }
        const text = summaryFromEvents(page.events || []);
        setSummary((current) => (current === "" ? text : current));
      })
      .catch(() => undefined)
      .finally(() => {
        if (alive) {
          setLoading(false);
        }
      });
    return () => {
      alive = false;
    };
  }, [open, fromProject.id, sessionId]);

  const dest = useMemo(
    () => projects.find((project) => project.id === destId) || null,
    [projects, destId]
  );

  if (!open) {
    return null;
  }

  async function start() {
    if (!dest || busy) {
      return;
    }
    setBusy(true);
    setError("");
    try {
      const base = summary.trim() || "Continue this conversation.";
      const text = link
        ? base + "\n\nFrom: " + originalChatHref(fromProject, agent, sessionId)
        : base;
      if (!hasAgent(dest, agent)) {
        await updateProject(dest.id, {
          members: [...(dest.members || []), agent],
        });
      }
      await sendToRoom(agent, {
        text,
        project: dest.id,
        new_topic: true,
      });
      onClose();
      window.location.hash = projectChatHref(dest.id, agent);
    } catch (failure) {
      setError(errorMessage(failure));
      setBusy(false);
    }
  }

  const options = projects.map((project) => ({
    value: project.id,
    label: project.name,
  }));

  return (
    <Modal
      title="Continue in another project"
      subtitle="Send these messages to the same agent in a project you pick."
      onClose={onClose}
      className="pf-modal pf-continue"
      footer={
        <>
          <span className="pf-foot-note">
            The original chat stays in {fromProject.name}.
          </span>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            disabled={!dest || busy || loading}
            onClick={() => void start()}
          >
            {busy ? "Starting…" : "Start chat"}
          </Button>
        </>
      }
    >
      <div className="pf-dialog">
        {projects.length === 0 && !loading ? (
          <p className="pf-note">
            There is no other project yet. Create one first.
          </p>
        ) : (
          <>
            <Field label="Continue in">
              <Select
                options={options}
                value={destId}
                onChange={setDestId}
                placeholder={loading ? "Loading projects…" : "Pick a project"}
              />
            </Field>
            <Field
              label="Summary"
              hint="Sent as the first message. Edit it before you start."
            >
              <Textarea
                className="pf-summary"
                rows={8}
                value={summary}
                placeholder={
                  loading ? "Reading the last messages…" : "• …"
                }
                onChange={(event) => setSummary(event.target.value)}
              />
            </Field>
            <label className="pf-check">
              <Checkbox checked={link} onChange={setLink} />
              <span>Link back to the original chat</span>
            </label>
          </>
        )}
        {error ? (
          <p className="pf-error" role="alert">
            {error}
          </p>
        ) : null}
      </div>
    </Modal>
  );
}
