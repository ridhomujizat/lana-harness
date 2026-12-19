// STUB(pj-ui-api): replaced at merge by pj-ui-page.

export function ProjectPage({
  id,
  tab,
  agent,
}: {
  id: string;
  tab: string;
  agent?: string;
}) {
  return (
    <main id="main" className="page">
      <div className="page-head">
        <div>
          <h1>Project</h1>
          <p className="muted">
            {id} / {tab}
            {agent ? " / " + agent : ""}
          </p>
        </div>
      </div>
    </main>
  );
}
