/* eslint-disable react-hooks/set-state-in-effect -- the dialog resets its state when it opens. */
import { useEffect, useState } from "react";
import { errorMessage } from "../api/client";
import {
  createProjectGroup,
  listProjectGroups,
  updateProject,
} from "../api/projects";
import type { Project, ProjectGroup } from "../api/projects";
import { Button, Modal } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatarStack } from "./agent-avatar";
import "../styles/pages/project-flows.css";

/* Spec 94 wave 2 (PR · 5e): invite another agent into a 1:1 project chat. The
   pair becomes a project group with exactly the two agents; an agent outside
   the project joins it first. The caller sends the original message into the
   returned group room, prefixed with buildContextBlock. */

export interface InviteDialogProps {
  project: Project;
  fromAgent: string;
  invitee: string;
  inProject: boolean;
  open: boolean;
  onClose: () => void;
  onInvited: (room: string) => void;
}

export interface ContextMessage {
  role: "owner" | "agent";
  name?: string;
  text: string;
}

const CONTEXT_MESSAGES = 6;
const CONTEXT_MAX = 1500;

/* The quoted excerpt of the current chat, for the caller to prepend to the
   message that opens the group room. The last six messages, one quote line
   each, about 1500 characters at most. */
export function buildContextBlock(
  agent: string,
  messages: ContextMessage[]
): string {
  const header = "Context from your chat with " + agent + ":";
  const lines = messages
    .slice(-CONTEXT_MESSAGES)
    .map((message) => String(message.text || "").replace(/\s+/g, " ").trim())
    .filter((text) => text !== "")
    .map((text) => "> " + text);
  let block = [header, ...lines].join("\n");
  while (block.length > CONTEXT_MAX && lines.length > 1) {
    lines.shift();
    block = [header, ...lines].join("\n");
  }
  if (block.length > CONTEXT_MAX) {
    block = block.slice(0, CONTEXT_MAX - 1).trimEnd() + "…";
  }
  return block;
}

function inMembers(project: Project, agent: string): boolean {
  return project.lead === agent || (project.members || []).includes(agent);
}

function pairGroup(
  groups: ProjectGroup[],
  fromAgent: string,
  invitee: string
): ProjectGroup | undefined {
  return groups.find((group) => {
    const members = Array.from(new Set(group.members || []));
    return (
      members.length === 2 &&
      members.includes(fromAgent) &&
      members.includes(invitee)
    );
  });
}

export function InviteDialog({
  project,
  fromAgent,
  invitee,
  inProject,
  open,
  onClose,
  onInvited,
}: InviteDialogProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) {
      setBusy(false);
      setError("");
    }
  }, [open]);

  if (!open) {
    return null;
  }

  async function invite() {
    if (busy) {
      return;
    }
    setBusy(true);
    setError("");
    try {
      if (!inProject && !inMembers(project, invitee)) {
        await updateProject(project.id, {
          members: [...(project.members || []), invitee],
        });
      }
      const groups = await listProjectGroups(project.id);
      const existing = pairGroup(groups, fromAgent, invitee);
      const group = existing
        ? existing
        : (await createProjectGroup(project.id, {
            members: [fromAgent, invitee],
          })).group;
      onInvited(group.name);
      onClose();
    } catch (failure) {
      setError(errorMessage(failure));
      setBusy(false);
    }
  }

  return (
    <Modal
      title={
        inProject
          ? "Invite " + invitee + " to this chat?"
          : "Add " + invitee + " to " + project.name + " and invite?"
      }
      onClose={onClose}
      className="pf-modal pf-invite"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            disabled={busy}
            onClick={() => void invite()}
          >
            {busy ? "Working…" : inProject ? "Invite" : "Add & invite"}
          </Button>
        </>
      }
    >
      <div className="pf-dialog">
        {inProject ? (
          <p className="pf-text">
            {invitee} will see this conversation and the project's shared
            context (folder and instructions). The chat becomes a group chat.
          </p>
        ) : (
          <p className="pf-text">
            {invitee} isn't in this project yet. It joins as a member, gets the
            shared context and joins this chat.
          </p>
        )}
        <div className="pf-avatar-row">
          <AgentAvatarStack
            items={[{ name: fromAgent }, { name: invitee }]}
            size="md"
          />
          <span className="pf-avatar-names">
            {fromAgent} + {invitee}
          </span>
        </div>
        {inProject ? null : (
          <p className="pf-note">
            <Ic name="lock" size={12} />
            Its personal memory and Desk stay its own.
          </p>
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
