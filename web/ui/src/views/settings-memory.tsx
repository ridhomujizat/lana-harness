import { useCallback, useEffect, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, errorMessage, isErrorCode } from "../api/client";
import * as memoryApi from "../api/memory";
import type {
  AgentMemoryDetailResponse,
  AgentMemoryEntry,
  AgentMemorySummary,
  CleanupPreviewResponse,
  MemoryBackupInfo,
  MemoryOverviewResponse,
  MemoryReviewResponse,
  ReviewAction,
  ReviewCategory,
  ReviewDecision,
  ReviewItem,
} from "../api/memory";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import type { BadgeTone } from "../ui/gr8r";
import {
  Badge,
  Button,
  EmptyState,
  Modal,
  Seg,
  Select,
  Skeleton,
  Textarea,
} from "../ui/gr8r";
import { Alert, SettingsPanel, SettingsTabs, StatusLine } from "./settings-pages";

const ABOUT_PLACEHOLDER = `# About me

My name is ...

## Communication

- Prefer concise, practical answers.
- Use a friendly tone.`;

function runeCount(text: string): number {
  return Array.from(text).length;
}

function memoryCountLabel(count: number): string {
  if (count === 0) {
    return "No memories yet";
  }
  return count === 1 ? "1 memory" : `${count} memories`;
}

function categoryMeta(category: ReviewCategory): {
  label: string;
  tone: BadgeTone;
} {
  switch (category) {
    case "global_profile":
      return { label: "Personal profile", tone: "green" };
    case "operational_instruction":
      return { label: "Operational", tone: "amber" };
    case "agent_specific":
      return { label: "Agent-specific", tone: "accent" };
    case "scheduled_task":
      return { label: "Scheduled task", tone: "amber" };
    case "temporary":
      return { label: "Temporary", tone: "gray" };
    case "sensitive":
      return { label: "Sensitive", tone: "red" };
    default:
      return { label: "Needs review", tone: "gray" };
  }
}

function formatBackupTime(ms: number): string {
  if (!ms) return "";
  try {
    return new Date(ms).toLocaleString();
  } catch {
    return "";
  }
}

function defaultDecisionFor(item: ReviewItem): ReviewDecision {
  if (item.proposed_action === "move") {
    return { id: item.id, action: "move", target_agent: "" };
  }
  if (item.proposed_action === "remove") {
    return { id: item.id, action: "remove" };
  }
  return { id: item.id, action: "keep" };
}

interface ReviewModalProps {
  agents: AgentMemorySummary[];
  onClose: () => void;
  onApplied: (message: string) => void;
}

function ReviewMemoriesModal({ agents, onClose, onApplied }: ReviewModalProps) {
  const [review, setReview] = useState<MemoryReviewResponse | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState<unknown>(null);
  const [decisions, setDecisions] = useState<Record<string, ReviewDecision>>({});
  const [preview, setPreview] = useState<CleanupPreviewResponse | null>(null);
  const [previewing, setPreviewing] = useState(false);
  const [applying, setApplying] = useState(false);
  const [restoring, setRestoring] = useState("");
  const [confirmRestore, setConfirmRestore] = useState<MemoryBackupInfo | null>(null);

  const reloadReview = useCallback(() => {
    setLoading(true);
    setFailure(null);
    setPreview(null);
    setReloadTick((n) => n + 1);
  }, []);

  useEffect(() => {
    let alive = true;
    memoryApi
      .getMemoryReview()
      .then(
        (data) => {
          if (!alive) return;
          setReview(data);
          const next: Record<string, ReviewDecision> = {};
          for (const item of data.items) {
            next[item.id] = defaultDecisionFor(item);
          }
          setDecisions(next);
        },
        (error) => {
          if (alive) setFailure(error);
        }
      )
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [reloadTick]);

  const agentOptions = useMemo(
    () =>
      agents.map((a) => ({
        value: a.name,
        label: a.display_name || a.name,
      })),
    [agents]
  );

  const agentLabelByName = useMemo(() => {
    const map: Record<string, string> = {};
    for (const a of agents) {
      map[a.name] = a.display_name || a.name;
    }
    return map;
  }, [agents]);

  function setItemAction(item: ReviewItem, action: ReviewAction) {
    setDecisions((prev) => ({
      ...prev,
      [item.id]: {
        id: item.id,
        action,
        target_agent: action === "move" ? prev[item.id]?.target_agent || "" : "",
      },
    }));
  }

  function setItemTargetAgent(id: string, targetAgent: string) {
    setDecisions((prev) => ({
      ...prev,
      [id]: {
        id,
        action: "move",
        target_agent: targetAgent,
      },
    }));
  }

  const orderedDecisions = useMemo(() => {
    if (!review) return [];
    return review.items.map(
      (item) => decisions[item.id] || { id: item.id, action: "keep" as ReviewAction }
    );
  }, [review, decisions]);

  const missingMoveTargets = useMemo(() => {
    return orderedDecisions.filter(
      (d) => d.action === "move" && !d.target_agent
    );
  }, [orderedDecisions]);

  async function handlePreview() {
    if (!review || missingMoveTargets.length > 0) return;
    setPreviewing(true);
    setFailure(null);
    try {
      const data = await memoryApi.previewMemoryCleanup(orderedDecisions);
      setPreview(data);
    } catch (error) {
      setFailure(error);
    } finally {
      setPreviewing(false);
    }
  }

  async function handleApply() {
    if (!review || !preview) return;
    setApplying(true);
    setFailure(null);
    try {
      const res = await memoryApi.applyMemoryCleanup(
        review.version,
        true,
        orderedDecisions
      );
      onApplied(
        `Cleanup applied: kept ${res.kept}, moved ${res.moved}, removed ${res.removed}. A recoverable backup was saved.`
      );
    } catch (error) {
      setFailure(error);
    } finally {
      setApplying(false);
    }
  }

  async function handleRestore(backup: MemoryBackupInfo) {
    if (!review) return;
    setRestoring(backup.name);
    setFailure(null);
    try {
      await memoryApi.restoreMemoryBackup(backup.name, review.version);
      setConfirmRestore(null);
      onApplied("Restored About you from the selected backup.");
    } catch (error) {
      setFailure(error);
    } finally {
      setRestoring("");
    }
  }

  const stale = isErrorCode(failure, "stale_version");

  const footer = preview ? (
    <>
      <Button
        variant="ghost"
        onClick={() => setPreview(null)}
        disabled={applying}
      >
        Back to choices
      </Button>
      <Button
        variant="primary"
        onClick={() => void handleApply()}
        disabled={applying || (preview.errors && preview.errors.length > 0)}
        loading={applying}
      >
        Confirm and apply cleanup
      </Button>
    </>
  ) : (
    <>
      <Button variant="ghost" onClick={onClose} disabled={previewing}>
        Close
      </Button>
      {review && review.items.length > 0 ? (
        <Button
          variant="primary"
          onClick={() => void handlePreview()}
          disabled={previewing || missingMoveTargets.length > 0}
          loading={previewing}
        >
          Preview changes
        </Button>
      ) : null}
    </>
  );

  return (
    <Modal
      title={preview ? "Preview cleanup changes" : "Review shared memories"}
      subtitle={
        preview
          ? "Check what will stay shared, what will move to specific agents, and what will be removed."
          : "Keep only personal details shared with all agents. Move agent-specific instructions to a chosen agent."
      }
      size="lg"
      onClose={onClose}
      footer={footer}
      className="settings-memory-modal"
    >
      {loading ? (
        <div className="settings-loading-inline" aria-busy="true">
          <Skeleton width="60%" height={14} />
          <Skeleton width="100%" height={56} />
          <Skeleton width="100%" height={56} />
        </div>
      ) : null}

      {failure ? (
        <div className="settings-memory-alert-wrap">
          <Alert
            tone="danger"
            message={
              stale
                ? "About you changed while you were reviewing. Reload to review the latest version."
                : errorMessage(failure)
            }
            details={failure instanceof ApiError ? failure.details : []}
          />
          {stale ? (
            <Button size="sm" variant="secondary" onClick={reloadReview}>
              Reload review
            </Button>
          ) : null}
        </div>
      ) : null}

      {!loading && review && !preview ? (
        <div className="settings-memory-review">
          {review.items.length === 0 ? (
            <EmptyState
              icon="sparkles"
              title="Nothing to review"
              text="About you is currently empty."
            />
          ) : (
            <>
              <div className="settings-memory-review-stats">
                <span>{review.items.length} items found</span>
                <span>
                  {review.characters_before.toLocaleString()} characters (~
                  {review.estimated_tokens_before.toLocaleString()} tokens)
                </span>
              </div>
              {missingMoveTargets.length > 0 ? (
                <Alert
                  tone="info"
                  icon="info"
                  message={`Select a destination agent for ${missingMoveTargets.length} item${missingMoveTargets.length === 1 ? "" : "s"} marked to move, or choose Keep / Remove instead.`}
                />
              ) : null}
              <div className="settings-memory-review-list">
                {review.items.map((item) => {
                  const decision = decisions[item.id] || {
                    id: item.id,
                    action: "keep" as ReviewAction,
                  };
                  const meta = categoryMeta(item.category);
                  const actionOptions = item.sensitive
                    ? [
                        { value: "keep", label: "Keep in About you" },
                        { value: "remove", label: "Remove from About you" },
                      ]
                    : [
                        { value: "keep", label: "Keep in About you" },
                        { value: "move", label: "Move to agent" },
                        { value: "remove", label: "Remove from About you" },
                      ];
                  return (
                    <div key={item.id} className="settings-memory-review-item">
                      <div className="settings-memory-review-head">
                        <Badge tone={meta.tone}>{meta.label}</Badge>
                        {item.section ? (
                          <span className="settings-memory-review-section">
                            {item.section}
                          </span>
                        ) : null}
                      </div>
                      <p className="settings-memory-review-text">{item.text}</p>
                      <p className="settings-memory-review-reason">
                        {item.reason}
                      </p>
                      <div className="settings-memory-review-controls">
                        <Select
                          aria-label={`Action for item ${item.id}`}
                          value={decision.action}
                          options={actionOptions}
                          onChange={(value) =>
                            setItemAction(item, value as ReviewAction)
                          }
                        />
                        {decision.action === "move" ? (
                          <Select
                            aria-label={`Destination agent for item ${item.id}`}
                            value={decision.target_agent || ""}
                            placeholder="Select an agent…"
                            options={agentOptions}
                            onChange={(value) =>
                              setItemTargetAgent(item.id, value)
                            }
                          />
                        ) : null}
                      </div>
                    </div>
                  );
                })}
              </div>
            </>
          )}

          {review.backups.length > 0 ? (
            <div className="settings-memory-backups">
              <h3>Recent backups</h3>
              <p className="d">
                Restore a previous version of About you if needed.
              </p>
              <div className="settings-memory-backup-list">
                {review.backups.slice(0, 5).map((b) => (
                  <div key={b.name} className="settings-memory-backup-row">
                    <div>
                      <div className="t">{formatBackupTime(b.created_at) || b.name}</div>
                      <div className="d">{b.size.toLocaleString()} bytes</div>
                    </div>
                    {confirmRestore?.name === b.name ? (
                      <div className="settings-memory-inline-actions">
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => setConfirmRestore(null)}
                          disabled={restoring === b.name}
                        >
                          Cancel
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleRestore(b)}
                          loading={restoring === b.name}
                        >
                          Confirm restore
                        </Button>
                      </div>
                    ) : (
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => setConfirmRestore(b)}
                      >
                        Restore
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            </div>
          ) : null}
        </div>
      ) : null}

      {!loading && preview ? (
        <div className="settings-memory-preview">
          <Alert
            tone="info"
            icon="shield-check"
            message="A recoverable backup of your current About you content will be saved automatically before any change is written."
          />
          {preview.errors && preview.errors.length > 0 ? (
            <Alert tone="danger" message={preview.errors.join(". ")} />
          ) : null}
          <div className="settings-memory-preview-stats">
            <div>
              <span className="settings-memory-stat-label">Kept shared</span>
              <strong>{preview.kept}</strong>
            </div>
            <div>
              <span className="settings-memory-stat-label">Moved to agents</span>
              <strong>
                {Object.values(preview.moved).reduce(
                  (acc, list) => acc + list.length,
                  0
                )}
              </strong>
            </div>
            <div>
              <span className="settings-memory-stat-label">Removed</span>
              <strong>{preview.removed}</strong>
            </div>
            <div>
              <span className="settings-memory-stat-label">Estimated tokens</span>
              <strong>
                {preview.estimated_tokens_before} → {preview.estimated_tokens_after}
              </strong>
            </div>
          </div>

          <div className="settings-memory-preview-block">
            <h3>About you after cleanup</h3>
            {preview.about_you_after.trim() ? (
              <div className="settings-memory-md-box">
                <Markdown text={preview.about_you_after} />
              </div>
            ) : (
              <p className="d">About you will be empty.</p>
            )}
          </div>

          {Object.keys(preview.moved).length > 0 ? (
            <div className="settings-memory-preview-block">
              <h3>Moving to agent memories</h3>
              {Object.entries(preview.moved).map(([agentName, entries]) => (
                <div key={agentName} className="settings-memory-move-group">
                  <div className="settings-memory-move-agent">
                    <Badge tone="accent">
                      {agentLabelByName[agentName] || agentName}
                    </Badge>
                    <span>+{entries.length}</span>
                  </div>
                  <ul>
                    {entries.map((entry, idx) => (
                      <li key={idx}>{entry}</li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          ) : null}
        </div>
      ) : null}
    </Modal>
  );
}

interface AgentMemoryDrawerProps {
  agent: AgentMemorySummary;
  aboutVersion: string;
  onBack: () => void;
  onAboutUpdated: (content: string, version: string, characters: number) => void;
  onAgentCountUpdated: (name: string, count: number, characters: number) => void;
}

function AgentMemoryDetail({
  agent,
  aboutVersion,
  onBack,
  onAboutUpdated,
  onAgentCountUpdated,
}: AgentMemoryDrawerProps) {
  const [detail, setDetail] = useState<AgentMemoryDetailResponse | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState<unknown>(null);
  const [status, setStatus] = useState("");
  const [editingId, setEditingId] = useState<number | null>(null);
  const [editDraft, setEditDraft] = useState("");
  const [adding, setAdding] = useState(false);
  const [newDraft, setNewDraft] = useState("");
  const [saving, setSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState<AgentMemoryEntry | null>(
    null
  );
  const [promoteEntry, setPromoteEntry] = useState<AgentMemoryEntry | null>(
    null
  );
  const [removeAfterPromote, setRemoveAfterPromote] = useState(true);
  const [promoting, setPromoting] = useState(false);

  const reload = useCallback(() => {
    setLoading(true);
    setFailure(null);
    setReloadTick((n) => n + 1);
  }, []);

  useEffect(() => {
    let alive = true;
    memoryApi
      .getAgentMemory(agent.name)
      .then(
        (data) => {
          if (!alive) return;
          setDetail(data);
          onAgentCountUpdated(agent.name, data.entries.length, data.characters);
        },
        (error) => {
          if (alive) setFailure(error);
        }
      )
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [agent.name, onAgentCountUpdated, reloadTick]);

  const label = detail?.display_name || agent.display_name || agent.name;
  const stale = isErrorCode(failure, "stale_version");

  async function saveEntries(nextEntries: string[], successMessage: string) {
    if (!detail) return;
    setSaving(true);
    setFailure(null);
    setStatus("");
    try {
      const updated = await memoryApi.saveAgentMemory(
        agent.name,
        nextEntries,
        detail.version
      );
      setDetail(updated);
      onAgentCountUpdated(
        agent.name,
        updated.entries.length,
        updated.characters
      );
      setEditingId(null);
      setAdding(false);
      setNewDraft("");
      setConfirmDelete(null);
      setStatus(successMessage);
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
    }
  }

  async function handleSaveEdit(entryId: number) {
    if (!detail || !editDraft.trim()) return;
    const next = detail.entries.map((entry) =>
      entry.id === entryId ? editDraft.trim() : entry.content
    );
    await saveEntries(next, `Saved privately for ${label}.`);
  }

  async function handleAdd(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!detail || !newDraft.trim()) return;
    const next = [...detail.entries.map((e) => e.content), newDraft.trim()];
    await saveEntries(next, `Added a private memory for ${label}.`);
  }

  async function handleDelete(entry: AgentMemoryEntry) {
    if (!detail) return;
    const next = detail.entries
      .filter((item) => item.id !== entry.id)
      .map((item) => item.content);
    await saveEntries(next, `Deleted memory from ${label}.`);
  }

  async function handlePromote() {
    if (!detail || !promoteEntry) return;
    setPromoting(true);
    setFailure(null);
    setStatus("");
    try {
      const res = await memoryApi.promoteAgentMemory({
        agent: agent.name,
        entry_id: promoteEntry.id,
        expected_agent_version: detail.version,
        expected_about_version: aboutVersion,
        remove_from_agent: removeAfterPromote,
      });
      setDetail({
        ...detail,
        version: res.agent_version,
        characters: res.agent_characters,
        entries: res.agent_entries,
      });
      onAgentCountUpdated(
        agent.name,
        res.agent_entries.length,
        res.agent_characters
      );
      onAboutUpdated(res.about_content, res.about_version, res.about_characters);
      setPromoteEntry(null);
      setStatus(
        res.already_in_about
          ? "Already present in About you."
          : removeAfterPromote
            ? "Moved to About you (shared with all agents)."
            : "Copied to About you (shared with all agents)."
      );
    } catch (error) {
      setFailure(error);
    } finally {
      setPromoting(false);
    }
  }

  return (
    <div className="settings-memory-agent-detail">
      <div className="settings-memory-agent-top">
        <Button size="sm" variant="ghost" onClick={onBack}>
          <Ic name="arrow-left" size={14} />
          <span>All agents</span>
        </Button>
        <div className="settings-memory-agent-heading">
          <h3>{label}</h3>
          <Badge tone="gray">
            <Ic name="lock" size={12} />
            <span>Private to {label}</span>
          </Badge>
        </div>
        {detail ? (
          <Button
            size="sm"
            variant="secondary"
            onClick={() => {
              setAdding(true);
              setEditingId(null);
            }}
            disabled={saving || adding}
          >
            Add memory
          </Button>
        ) : null}
      </div>

      {status ? <StatusLine text={status} /> : null}

      {failure ? (
        <div className="settings-memory-alert-wrap">
          <Alert
            tone="danger"
            message={
              stale
                ? `${label}'s memories changed while you were editing. Reload to see the latest version.`
                : errorMessage(failure)
            }
            details={failure instanceof ApiError ? failure.details : []}
          />
          {stale || !detail ? (
            <Button size="sm" variant="secondary" onClick={reload}>
              Reload
            </Button>
          ) : null}
        </div>
      ) : null}

      {loading ? (
        <div className="settings-loading-inline" aria-busy="true">
          <Skeleton width="100%" height={48} />
          <Skeleton width="100%" height={48} />
        </div>
      ) : null}

      {!loading && detail ? (
        <>
          <div className="settings-memory-agent-meta">
            <span>{memoryCountLabel(detail.entries.length)}</span>
            <span>
              {detail.characters.toLocaleString()} /{" "}
              {detail.limit.toLocaleString()} characters
            </span>
          </div>

          {adding ? (
            <form className="settings-memory-entry-form" onSubmit={handleAdd}>
              <div className="settings-memory-scope-line">
                Scope: <strong>Private to {label}</strong> (not shared with
                other agents)
              </div>
              <Textarea
                aria-label={`New memory for ${label}`}
                value={newDraft}
                rows={3}
                disabled={saving}
                placeholder="Write a working preference, project detail, or lesson for this agent…"
                onChange={(e) => setNewDraft(e.target.value)}
              />
              <div className="settings-memory-inline-actions">
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={saving}
                  onClick={() => {
                    setAdding(false);
                    setNewDraft("");
                  }}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  size="sm"
                  variant="primary"
                  disabled={saving || !newDraft.trim()}
                  loading={saving}
                >
                  Save to {label}
                </Button>
              </div>
            </form>
          ) : null}

          {detail.entries.length === 0 ? (
            <EmptyState
              icon="brain"
              title={`No memories for ${label} yet`}
              text="Lessons, corrections, and working preferences from your conversations with this agent will appear here."
            />
          ) : (
            <div className="settings-memory-entries">
              {detail.entries.map((entry) => {
                const isEditing = editingId === entry.id;
                return (
                  <div key={entry.id} className="settings-memory-entry">
                    {isEditing ? (
                      <div className="settings-memory-entry-form">
                        <div className="settings-memory-scope-line">
                          Scope: <strong>Private to {label}</strong>
                        </div>
                        <Textarea
                          aria-label={`Edit memory ${entry.id}`}
                          value={editDraft}
                          rows={3}
                          disabled={saving}
                          onChange={(e) => setEditDraft(e.target.value)}
                        />
                        <div className="settings-memory-inline-actions">
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={saving}
                            onClick={() => setEditingId(null)}
                          >
                            Cancel
                          </Button>
                          <Button
                            size="sm"
                            variant="primary"
                            disabled={
                              saving ||
                              !editDraft.trim() ||
                              editDraft.trim() === entry.content
                            }
                            loading={saving}
                            onClick={() => void handleSaveEdit(entry.id)}
                          >
                            Save changes
                          </Button>
                        </div>
                      </div>
                    ) : (
                      <>
                        <p className="settings-memory-entry-text">
                          {entry.content}
                        </p>
                        <div className="settings-memory-entry-actions">
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => {
                              setEditingId(entry.id);
                              setEditDraft(entry.content);
                              setAdding(false);
                            }}
                          >
                            Edit
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => {
                              setPromoteEntry(entry);
                              setRemoveAfterPromote(true);
                            }}
                          >
                            Share with all agents
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => setConfirmDelete(entry)}
                          >
                            Delete
                          </Button>
                        </div>
                      </>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </>
      ) : null}

      {confirmDelete ? (
        <Modal
          title="Delete memory?"
          subtitle={`This removes the memory from ${label}.`}
          size="sm"
          onClose={() => setConfirmDelete(null)}
          footer={
            <>
              <span className="sp" />
              <Button
                variant="ghost"
                onClick={() => setConfirmDelete(null)}
                disabled={saving}
              >
                Cancel
              </Button>
              <Button
                variant="danger"
                onClick={() => void handleDelete(confirmDelete)}
                loading={saving}
              >
                Delete memory
              </Button>
            </>
          }
        >
          <p className="settings-memory-confirm-quote">
            {confirmDelete.content}
          </p>
        </Modal>
      ) : null}

      {promoteEntry ? (
        <Modal
          title="Share with all agents?"
          subtitle="This adds the memory to About you so every agent can see it."
          size="sm"
          onClose={() => setPromoteEntry(null)}
          footer={
            <>
              <span className="sp" />
              <Button
                variant="ghost"
                onClick={() => setPromoteEntry(null)}
                disabled={promoting}
              >
                Cancel
              </Button>
              <Button
                variant="primary"
                onClick={() => void handlePromote()}
                loading={promoting}
              >
                Share in About you
              </Button>
            </>
          }
        >
          <p className="settings-memory-confirm-quote">
            {promoteEntry.content}
          </p>
          <label className="settings-memory-checkbox">
            <input
              type="checkbox"
              checked={removeAfterPromote}
              onChange={(e) => setRemoveAfterPromote(e.target.checked)}
            />
            <span>Remove from {label} after adding to About you</span>
          </label>
        </Modal>
      ) : null}
    </div>
  );
}

export function SettingsMemoryPage() {
  const [overview, setOverview] = useState<MemoryOverviewResponse | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [draft, setDraft] = useState("");
  const [mode, setMode] = useState<"edit" | "preview">("edit");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [status, setStatus] = useState("");
  const [reviewOpen, setReviewOpen] = useState(false);
  const [confirmDiscardForReview, setConfirmDiscardForReview] = useState(false);
  const [selectedAgent, setSelectedAgent] = useState<string | null>(null);

  const reloadOverview = useCallback(() => {
    setLoading(true);
    setFailure(null);
    setReloadTick((n) => n + 1);
  }, []);

  useEffect(() => {
    let alive = true;
    memoryApi
      .getMemoryOverview()
      .then(
        (data) => {
          if (!alive) return;
          setOverview(data);
          setDraft(data.about_you.content);
        },
        (error) => {
          if (alive) setFailure(error);
        }
      )
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [reloadTick]);

  const savedContent = overview?.about_you.content ?? "";
  const limit = overview?.about_you.limit ?? 2000;
  const characters = runeCount(draft);
  const overLimit = characters > limit;
  const dirty = overview !== null && draft !== savedContent;
  const stale = isErrorCode(failure, "stale_version");
  const canSave = Boolean(overview && dirty && !overLimit && !saving && !stale);

  // Unsaved changes protection on browser refresh / navigation away.
  useEffect(() => {
    if (!dirty) return undefined;
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => window.removeEventListener("beforeunload", onBeforeUnload);
  }, [dirty]);

  async function handleSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!overview || !canSave) return;
    setSaving(true);
    setFailure(null);
    setStatus("");
    try {
      const res = await memoryApi.saveAboutYou(
        draft,
        overview.about_you.version
      );
      setOverview({
        ...overview,
        about_you: {
          ...overview.about_you,
          content: draft,
          characters: res.characters,
          limit: res.limit,
          version: res.version,
          legacy_delimiters: false,
        },
      });
      setStatus("Saved for all agents.");
    } catch (error) {
      setFailure(error);
    } finally {
      setSaving(false);
    }
  }

  function handleCancel() {
    setDraft(savedContent);
    setFailure(null);
    setStatus("");
  }

  function openReview() {
    if (dirty) {
      setConfirmDiscardForReview(true);
      return;
    }
    setReviewOpen(true);
  }

  const handleAboutUpdated = useCallback(
    (content: string, version: string, chars: number) => {
      setOverview((prev) =>
        prev
          ? {
              ...prev,
              about_you: {
                ...prev.about_you,
                content,
                version,
                characters: chars,
                legacy_delimiters: false,
              },
            }
          : prev
      );
      setDraft(content);
    },
    []
  );

  const handleAgentCountUpdated = useCallback(
    (name: string, count: number, chars: number) => {
      setOverview((prev) =>
        prev
          ? {
              ...prev,
              agents: prev.agents.map((a) =>
                a.name === name
                  ? { ...a, memory_count: count, characters: chars }
                  : a
              ),
            }
          : prev
      );
    },
    []
  );

  const activeAgent = useMemo(
    () => overview?.agents.find((a) => a.name === selectedAgent) || null,
    [overview, selectedAgent]
  );

  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="memory" />
      <SettingsPanel
        active="memory"
        title="Memory"
        description="Manage what every agent knows about you and what each agent has learned individually."
      >
        {status ? <StatusLine text={status} /> : null}

        {failure ? (
          <div className="settings-memory-alert-wrap">
            <Alert
              tone="danger"
              message={
                stale
                  ? "About you changed while you were editing. Reload to see the latest version."
                  : errorMessage(failure)
              }
              details={!stale && failure instanceof ApiError ? failure.details : []}
            />
            {stale || !overview ? (
              <Button
                size="sm"
                variant="secondary"
                onClick={reloadOverview}
              >
                Reload
              </Button>
            ) : null}
          </div>
        ) : null}

        <section
          className="sblock settings-memory-block"
          aria-labelledby="settings-memory-about-title"
        >
          <div className="settings-card-head">
            <div>
              <h2 id="settings-memory-about-title">About you</h2>
              <p>Information shared with all your agents.</p>
            </div>
            <div className="settings-card-head-meta">
              <Badge tone="accent">
                <Ic name="globe" size={12} />
                <span>Shared across all agents</span>
              </Badge>
              {dirty ? <Badge tone="amber">Unsaved changes</Badge> : null}
            </div>
          </div>

          {loading ? (
            <div className="panel settings-memory-editor" aria-busy="true">
              <div className="settings-memory-skeleton">
                <Skeleton width="100%" height={180} />
              </div>
            </div>
          ) : (
            <form
              className="panel settings-memory-editor"
              onSubmit={handleSave}
              aria-label="About you"
            >
              <div className="settings-memory-editor-head">
                <Seg
                  aria-label="Editor view"
                  value={mode}
                  options={[
                    { value: "edit", label: "Edit" },
                    { value: "preview", label: "Preview" },
                  ]}
                  onChange={(value) => setMode(value as "edit" | "preview")}
                />
                <div className="settings-memory-editor-meta">
                  <span className="settings-memory-hint">Markdown supported</span>
                  <span className="settings-memory-dot" aria-hidden="true">·</span>
                  <span
                    className={
                      "settings-memory-counter" +
                      (overLimit
                        ? " over"
                        : characters >= Math.floor(limit * 0.85)
                          ? " near"
                          : "")
                    }
                  >
                    {characters.toLocaleString()} / {limit.toLocaleString()}
                  </span>
                </div>
              </div>

              <div className="settings-memory-editor-body">
                {mode === "edit" ? (
                  <Textarea
                    aria-label="About you Markdown"
                    className="settings-memory-textarea"
                    value={draft}
                    rows={11}
                    disabled={saving}
                    placeholder={ABOUT_PLACEHOLDER}
                    onChange={(event) => {
                      setDraft(event.target.value);
                      setStatus("");
                      if (!stale) setFailure(null);
                    }}
                  />
                ) : (
                  <div
                    className="settings-memory-md-box"
                    aria-label="About you preview"
                  >
                    {draft.trim() ? (
                      <Markdown text={draft} />
                    ) : (
                      <p className="d">
                        Nothing written yet. Switch to Edit to add details about
                        yourself.
                      </p>
                    )}
                  </div>
                )}
              </div>

              {overLimit ? (
                <div className="settings-memory-inline-banner danger" role="alert">
                  <Ic name="circle-alert" size={14} />
                  <span>
                    Shorten About you by {(characters - limit).toLocaleString()}{" "}
                    characters before saving.
                  </span>
                </div>
              ) : null}

              <div className="settings-memory-editor-foot">
                <div className="settings-memory-foot-left">
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={saving}
                    onClick={openReview}
                  >
                    <Ic name="sparkles" size={14} />
                    <span>Review memories</span>
                  </Button>
                  {overview?.about_you.legacy_delimiters ? (
                    <span className="settings-memory-legacy-note">
                      Formatted as Markdown on save
                    </span>
                  ) : null}
                </div>
                <div className="settings-memory-inline-actions">
                  {dirty ? (
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={saving}
                      onClick={handleCancel}
                    >
                      Cancel
                    </Button>
                  ) : null}
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    disabled={!canSave}
                    loading={saving}
                  >
                    Save changes
                  </Button>
                </div>
              </div>
            </form>
          )}
        </section>

        <section
          className="sblock settings-memory-block"
          aria-labelledby="settings-memory-agents-title"
        >
          <div className="settings-card-head">
            <div>
              <h2 id="settings-memory-agents-title">Agent memories</h2>
              <p>
                What each agent has learned from your conversations.
              </p>
            </div>
          </div>

          {loading ? (
            <div className="panel settings-loading" aria-busy="true">
              <Skeleton width="100%" height={44} />
              <Skeleton width="100%" height={44} />
            </div>
          ) : activeAgent && overview ? (
            <div className="panel settings-memory-card">
              <AgentMemoryDetail
                agent={activeAgent}
                aboutVersion={overview.about_you.version}
                onBack={() => setSelectedAgent(null)}
                onAboutUpdated={handleAboutUpdated}
                onAgentCountUpdated={handleAgentCountUpdated}
              />
            </div>
          ) : overview && overview.agents.length > 0 ? (
            <div className="panel settings-memory-agents">
              {overview.agents.map((agent) => (
                <button
                  key={agent.name}
                  type="button"
                  className="settings-memory-agent-row"
                  onClick={() => setSelectedAgent(agent.name)}
                >
                  <span className="settings-memory-agent-name">
                    {agent.display_name || agent.name}
                  </span>
                  <span
                    className={
                      "settings-memory-agent-count" +
                      (agent.memory_count === 0 ? " empty" : "")
                    }
                  >
                    {memoryCountLabel(agent.memory_count)}
                  </span>
                  <Ic
                    name="chevron-right"
                    size={16}
                    className="settings-memory-agent-chevron"
                  />
                </button>
              ))}
            </div>
          ) : (
            <div className="panel settings-memory-card">
              <EmptyState
                icon="brain"
                title="No agents yet"
                text="Create an agent to start building agent-specific memories."
              />
            </div>
          )}
        </section>
      </SettingsPanel>

      {reviewOpen && overview ? (
        <ReviewMemoriesModal
          agents={overview.agents}
          onClose={() => setReviewOpen(false)}
          onApplied={(msg) => {
            setReviewOpen(false);
            setStatus(msg);
            reloadOverview();
          }}
        />
      ) : null}

      {confirmDiscardForReview ? (
        <Modal
          title="Unsaved changes in About you"
          subtitle="Save or discard your edits before running a memory review."
          size="sm"
          onClose={() => setConfirmDiscardForReview(false)}
          footer={
            <>
              <span className="sp" />
              <Button
                variant="ghost"
                onClick={() => setConfirmDiscardForReview(false)}
              >
                Keep editing
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  setDraft(savedContent);
                  setConfirmDiscardForReview(false);
                  setReviewOpen(true);
                }}
              >
                Discard edits and review
              </Button>
            </>
          }
        >
          <p className="d">
            Reviewing shared memories works on the saved version of About you.
          </p>
        </Modal>
      ) : null}
    </main>
  );
}
