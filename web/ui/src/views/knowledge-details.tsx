import type { KnowledgeStatus } from "../api/knowledge";
import { Badge, Panel } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { detailText } from "../ui/ui";
import { AgentName } from "./agent-avatar";

function count(value: number | null | undefined): string {
  return Number(value || 0).toLocaleString("en-US");
}

/* Times are Unix ms with 0 meaning "never" (API-KNU-003). */
function formatTime(ms: number | null | undefined): string {
  const value = Number(ms) || 0;
  if (value <= 0) {
    return "";
  }
  return new Date(value).toLocaleString();
}

function embeddingText(status: KnowledgeStatus): string {
  const embedding = status.embedding;
  if (!embedding || !embedding.provider) {
    return "keyword search only";
  }
  return (
    embedding.provider +
    " " +
    embedding.model +
    " · " +
    count(embedding.vectors) +
    "/" +
    count(embedding.chunks)
  );
}

export function DetailsList({ details }: { details: unknown[] }) {
  if (!details || details.length === 0) {
    return null;
  }
  return (
    <ul className="knowledge-details">
      {details.map((detail, index) => (
        <li key={index}>{detailText(detail)}</li>
      ))}
    </ul>
  );
}

/* One vault source row: an icon tile, the path, and the error when it failed. */
function SourceRow({
  icon,
  path,
  error,
}: {
  icon: string;
  path: string;
  error?: string;
}) {
  return (
    <div className="mini knowledge-source">
      <span
        className={"knowledge-tile" + (error ? " is-error" : "")}
        aria-hidden="true"
      >
        <Ic name={icon} size={15} />
      </span>
      <span className="knowledge-source-main">
        <code className="mono knowledge-path">{path}</code>
        {error ? <span className="knowledge-source-error">{error}</span> : null}
      </span>
    </div>
  );
}

/* Vault, consolidation and sources: the spec 31 panels, now under Activity →
   Details (REQ-KGR-055). */
export function KnowledgeDetails({
  data,
  label,
}: {
  data: KnowledgeStatus;
  label: (name: string) => string;
}) {
  const consolidation = data.consolidation;
  const pending = data.sources_pending || [];
  const failed = data.sources_failed || [];
  const unsupported = data.inbox_unsupported || [];
  const lastAt = formatTime(consolidation.last_at);
  const nextAt = formatTime(consolidation.next_at);
  return (
    <div className="knowledge-details-grid">
      <Panel
        title="Knowledge storage"
        actions={
          data.exists ? (
            <Badge tone="green" dot>
              Ready
            </Badge>
          ) : (
            <Badge tone="amber" dot>
              Not created
            </Badge>
          )
        }
      >
        <div>
          <p className="knowledge-note">
            <code className="mono knowledge-path">{data.path}</code>
          </p>
          {data.exists ? null : (
            <p className="knowledge-note">
              Lana creates this folder when you save your first source.
            </p>
          )}
          <dl className="knowledge-facts">
            <dt>Pages</dt>
            <dd>{count(data.counts.pages)}</dd>
            <dt>Sources</dt>
            <dd>{count(data.counts.sources)}</dd>
            <dt>Journal days</dt>
            <dd>{count(data.counts.journal_days)}</dd>
            <dt>Embedding</dt>
            <dd>{embeddingText(data)}</dd>
          </dl>
          <p className="knowledge-note">
            Knowledge agent:{" "}
            {data.agent ? <AgentName name={data.agent} label={label(data.agent)} /> : "none configured"}
          </p>
          {data.agent_error ? (
            <div className="alert danger" role="alert">
              <Ic name="circle-alert" size={15} />
              <span className="grow">{data.agent_error}</span>
            </div>
          ) : null}
        </div>
      </Panel>

      <Panel title="Consolidation">
        <dl className="knowledge-facts">
          <dt>Last run</dt>
          <dd>{lastAt || "never"}</dd>
          <dt>Next run</dt>
          <dd>{nextAt || "not scheduled"}</dd>
          <dt>Report</dt>
          <dd>{consolidation.report || "—"}</dd>
        </dl>
        {consolidation.last_error ? (
          <div className="alert danger knowledge-inline-alert" role="alert">
            <Ic name="circle-alert" size={15} />
            <span className="grow">
              {"Last consolidation error: " + consolidation.last_error}
            </span>
          </div>
        ) : null}
        <p className="knowledge-note">
          Upload takes Markdown, text, PDF, or HTML files (up to 30 MB each). They land in
          inbox/ and are compiled into wiki pages.
        </p>
      </Panel>

      <Panel title="Sources">
        <h3 className="knowledge-subtitle">
          Pending <span className="cnt">{pending.length}</span>
        </h3>
        {pending.length === 0 ? (
          <p className="knowledge-empty">None</p>
        ) : (
          <div className="knowledge-rows">
            {pending.map((path) => (
              <SourceRow key={path} icon="hourglass" path={path} />
            ))}
          </div>
        )}
        <h3 className="knowledge-subtitle">
          Failed <span className="cnt">{failed.length}</span>
        </h3>
        {failed.length === 0 ? (
          <p className="knowledge-empty">None</p>
        ) : (
          <div className="knowledge-rows">
            {failed.map((item) => (
              <SourceRow key={item.path} icon="file-x" path={item.path} error={item.error} />
            ))}
          </div>
        )}
        <h3 className="knowledge-subtitle">
          Unsupported inbox files <span className="cnt">{unsupported.length}</span>
        </h3>
        {unsupported.length === 0 ? (
          <p className="knowledge-empty">None</p>
        ) : (
          <div className="knowledge-rows">
            {unsupported.map((path) => (
              <SourceRow key={path} icon="file-warning" path={path} />
            ))}
          </div>
        )}
      </Panel>
    </div>
  );
}
