import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, errorMessage, isErrorCode } from "../../api/client";
import { getAgentFile, saveAgentFile } from "../../api/agents";
import type { AgentFileResponse } from "../../api/agents";
import { Markdown } from "../../lib/markdown";
import { ErrorNotice, Loading } from "../../ui/ui";
import { Button, Textarea } from "../../ui/gr8r";

type SectionId = "job" | "memory" | "user" | "agent";

const sections = {
  job: {
    title: "What should this agent do?",
    help: "Give it a standing task or leave this blank and start in chat.",
  },
  memory: {
    title: "This agent’s memory",
    help: "Feedback and working preferences for this agent only.",
  },
  user: {
    title: "Shared across all agents",
    help: "Every agent can use these personal details and preferences.",
  },
  agent: {
    title: "Working style",
    help: "These instructions guide how this agent works. Changes apply to this agent only.",
  },
};

// Match agenthome.Parse and Join. A note can span several lines.
function entries(content: string): string[] {
  return content.split(/^[^\S\n]*§[^\S\n]*$/m).map((entry) => entry.trim()).filter(Boolean);
}

function AgentSection({ name, id }: { name: string; id: SectionId }) {
  const { title, help } = sections[id];
  const notes = id === "memory";
  const markdownUser = id === "user";
  const [file, setFile] = useState<AgentFileResponse | null>(null);
  const [draft, setDraft] = useState<string[] | null>(null);
  const [reload, setReload] = useState(0);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [notice, setNotice] = useState("");
  const stale = isErrorCode(failure, "stale_version");

  useEffect(() => {
    let alive = true;
    getAgentFile(name, id).then(
      (data) => { if (alive) setFile(data); },
      (error) => { if (alive) setFailure(error); }
    );
    return () => { alive = false; };
  }, [name, id, reload]);

  function refresh() {
    setDraft(null);
    setFile(null);
    setFailure(null);
    setNotice("");
    setReload((previous) => previous + 1);
  }

  function edit(next: string[] | null) {
    setDraft(next);
    setNotice("");
    if (!stale) setFailure(null);
  }

  const saved = file?.content ?? "";
  const hasLegacySep = /^[^\S\n]*§[^\S\n]*$/m.test(saved);
  const userDisplay = markdownUser && hasLegacySep ? entries(saved).join("\n\n") : saved;
  const values = notes ? entries(saved) : [markdownUser ? userDisplay : saved];
  const content = !draft
    ? saved
    : notes
      ? draft.map((value) => value.trim()).join("\n§\n")
      : draft[0] ?? "";
  const characters = Array.from(content).length;
  const limit = file?.limit;
  const over = limit != null && characters > limit && !(id === "memory" && characters <= (file?.characters ?? 0));
  const invalid = notes && draft?.some((value) => !value.trim() || /^[^\S\n]*§[^\S\n]*$/m.test(value));
  const dirty = notes ? content !== values.join("\n§\n") : content !== (markdownUser ? userDisplay : saved);
  const canSave = file?.version && !saving && !stale && !invalid && !over && dirty;

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!file || !canSave) return;
    setSaving(true);
    setFailure(null);
    try {
      const result = await saveAgentFile(name, id, content, file.version);
      setFile({ ...file, ...result, content });
      setDraft(null);
      setNotice(id === "user" ? "Saved for all agents." : "Saved for the next message.");
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
    }
  }

  return (
    <form className="agent-learning-section" onSubmit={save} aria-label={title}>
      <div className="agent-learning-head">
        <h2>{title}</h2>
        {file && !draft ? (
          <Button
            size="sm"
            variant="secondary"
            aria-label={(saved.trim() ? "Edit " : "Add ") + title}
            onClick={() => edit(values.length ? values : [""])}
          >
            {saved.trim() ? "Edit" : "Add"}
          </Button>
        ) : null}
      </div>
      <p className="hint">{help}</p>
      {!file && !failure ? <Loading label="Loading…" /> : null}
      {file && !draft && saved.trim() ? (
        notes ? (
          <ul>
            {values.map((value, index) => <li key={index}>{value}</li>)}
          </ul>
        ) : markdownUser ? (
          <Markdown text={userDisplay} />
        ) : <p className="agent-instructions">{saved}</p>
      ) : null}
      {draft ? (
        <>
          {draft.map((value, index) => (
            <div className="agent-learning-row" key={index}>
              <Textarea
                aria-label={notes ? title + " " + (index + 1) : title}
                value={value}
                rows={notes ? 2 : id === "user" ? 6 : id === "job" ? 4 : 12}
                disabled={saving}
                onChange={(event) => edit(draft.map((item, i) => i === index ? event.target.value : item))}
              />
              {notes ? (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={saving}
                  aria-label={"Remove note " + (index + 1)}
                  onClick={() => edit(draft.filter((_, i) => i !== index))}
                >
                  Remove
                </Button>
              ) : null}
            </div>
          ))}
          {notes && draft.length === 0 ? <p className="hint">Save to remove all notes in this section.</p> : null}
          {invalid && draft.some((value) => value.trim()) ? (
            <p className="hint">Fill in or remove empty notes. Keep each note in its own box.</p>
          ) : null}
          {over ? <p className="err" role="alert">Shorten the text by {characters - limit} characters.</p> : null}
          <div className="agent-learning-actions">
            {notes ? (
              <Button variant="ghost" size="sm" disabled={saving} onClick={() => edit([...draft, ""])}>
                Add note
              </Button>
            ) : null}
            <span className="hint">{characters.toLocaleString()}{limit ? " / " + limit.toLocaleString() : ""}</span>
            <Button variant="ghost" size="sm" disabled={saving} onClick={() => edit(null)}>Cancel</Button>
            <Button type="submit" size="sm" variant="primary" disabled={!canSave} loading={saving}>Save</Button>
          </div>
        </>
      ) : null}
      {failure ? (
        <div className="agent-tabs-error" role="alert">
          <ErrorNotice
            message={stale ? "This section changed while you were editing. Reload to see the latest version." : errorMessage(failure)}
            details={!stale && failure instanceof ApiError ? failure.details : []}
          />
          {!file || stale ? (
            <Button variant="secondary" size="sm" onClick={refresh}>
              {stale ? "Reload section" : "Try again"}
            </Button>
          ) : null}
        </div>
      ) : null}
      {notice ? <p role="status" className="hint">{notice}</p> : null}
    </form>
  );
}

export function PersonaTab({ name }: { name: string }) {
  return (
    <div className="agent-learning" key={name}>
      <AgentSection name={name} id="job" />
      <AgentSection name={name} id="memory" />
      <AgentSection name={name} id="user" />
      <AgentSection name={name} id="agent" />
    </div>
  );
}
