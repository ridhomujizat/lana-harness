// STUB(pj-ui-tabs): replaced at merge by pj-ui-tabs.
import type { Project } from "../api/projects";

type ProjectTabProps = { project: Project; onChange: (p: Project) => void };

export function ProjectFilesTab(_p: ProjectTabProps) {
  return <div className="pj-stub pj-stub-files">Files</div>;
}

export function ProjectInstructionsTab(_p: ProjectTabProps) {
  return <div className="pj-stub pj-stub-instructions">Instructions</div>;
}

export function ProjectAgentsTab(_p: ProjectTabProps) {
  return <div className="pj-stub pj-stub-agents">Agents</div>;
}

export function ProjectSettingsTab(_p: ProjectTabProps) {
  return <div className="pj-stub pj-stub-settings">Settings</div>;
}
