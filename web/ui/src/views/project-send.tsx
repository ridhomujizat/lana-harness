/* eslint-disable react-hooks/set-state-in-effect -- the dialog resets and loads when it opens. */
import { useEffect, useMemo, useState } from "react";
import { errorMessage } from "../api/client";
import { listProjectChats } from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { sendToRoom } from "../api/rooms";
import {
  Button,
  Field,
  Modal,
  Radio,
  Select,
  Textarea,
  useToast,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import "../styles/pages/project-flows.css";

/* Spec 94 wave 2 (PR · 6c): send a file card of an agent message to another
   agent of the same project. The file is attached through the room send, so
   nothing is downloaded or uploaded. */

export interface SendToAgentDialogProps {
  project: Project;
  file: { path: string; name: string };
  fromAgent: string;
  open: boolean;
  onClose: () => void;
}

type SendMode = "continue" | "new";

function projectAgents(project: Project): string[] {
  const seen = new Set<string>();
  const names: string[] = [];
  for (const name of [project.lead, ...(project.members || [])]) {
    if (name && !seen.has(name)) {
      seen.add(name);
      names.push(name);
    }
  }
  return names;
}

function newestChat(chats: ProjectChat[], agent: string): ProjectChat | null {
  let newest: ProjectChat | null = null;
  for (const chat of chats) {
    if (chat.agent !== agent) {
      continue;
    }
    if (!newest || chat.updated_at > newest.updated_at) {
      newest = chat;
    }
  }
  return newest;
}

export function SendToAgentDialog({
  project,
  file,
  fromAgent,
  open,
  onClose,
}: SendToAgentDialogProps) {
  const toast = useToast();
  const agents = useMemo(
    () => projectAgents(project).filter((name) => name !== fromAgent),
    [project, fromAgent]
  );
  const [agent, setAgent] = useState(agents[0] || "");
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [mode, setMode] = useState<SendMode>("new");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) {
      return undefined;
    }
    let alive = true;
    setAgent(agents[0] || "");
    setChats([]);
    setMode("new");
    setMessage("");
    setError("");
    setBusy(false);
    listProjectChats(project.id)
      .then((list) => {
        if (alive) {
          setChats(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [open, project.id, agents]);

  const latest = useMemo(() => newestChat(chats, agent), [chats, agent]);

  useEffect(() => {
    if (open) {
      setMode(latest ? "continue" : "new");
    }
  }, [open, agent, latest]);

  if (!open) {
    return null;
  }

  const agentOptions = agents.map((name) => ({ value: name, label: name }));
  const fileName = file.name || file.path.split("/").pop() || file.path;

  async function send() {
    if (!agent || busy) {
      return;
    }
    setBusy(true);
    setError("");
    try {
      await sendToRoom(agent, {
        text: message.trim() || "Here is " + fileName + ".",
        project: project.id,
        attachments: [file.path],
        ...(mode === "new" ? { new_topic: true } : {}),
      });
      toast.show({ title: "Sent to " + agent, tone: "ok" });
      onClose();
    } catch (failure) {
      setError(errorMessage(failure));
      setBusy(false);
    }
  }

  return (
    <Modal
      title="Send to agent"
      subtitle="Move this file into another agent's chat. The project stays the same."
      onClose={onClose}
      className="pf-modal pf-send"
      footer={
        <>
          <span className="pf-foot-note">No download or upload needed.</span>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            icon="send"
            disabled={!agent || busy}
            onClick={() => void send()}
          >
            {busy ? "Sending…" : "Send"}
          </Button>
        </>
      }
    >
      <div className="pf-dialog">
        <div className="pf-file">
          <span className="pf-file-icon">
            <Ic name="file" size={16} />
          </span>
          <span className="pf-file-text">
            <span className="pf-file-name">{fileName}</span>
            <span className="pf-file-from">From {fromAgent}</span>
          </span>
        </div>
        <Field label="Send to">
          <Select
            options={agentOptions}
            value={agent}
            onChange={setAgent}
            placeholder="Pick an agent"
          />
        </Field>
        <div className="pf-radio-group" role="radiogroup" aria-label="Where to send">
          {latest ? (
            <label className="pf-radio">
              <Radio
                name="pf-send-mode"
                checked={mode === "continue"}
                onChange={() => setMode("continue")}
              />
              <span>Continue in “{latest.title || agent}”</span>
            </label>
          ) : null}
          <label className="pf-radio">
            <Radio
              name="pf-send-mode"
              checked={mode === "new"}
              onChange={() => setMode("new")}
            />
            <span>Start a new chat</span>
          </label>
        </div>
        <Field label="Message" hint="Optional. The file is attached either way.">
          <Textarea
            rows={3}
            value={message}
            placeholder={"Here is " + fileName + "."}
            onChange={(event) => setMessage(event.target.value)}
          />
        </Field>
        {error ? (
          <p className="pf-error" role="alert">
            {error}
          </p>
        ) : null}
      </div>
    </Modal>
  );
}
