import { Ic } from "../ui/icons";
import { useTaskFolder } from "./workbench-task-folder";

/* Under a pane's header: the project and the task this folder belongs to, and
   whether the owner took the work over. */
export function TaskStrip({ dir, device }: { dir: string; device?: string }) {
  const folder = useTaskFolder(dir);
  if (!folder) return null;
  return (
    <div className="wb-task-strip" role="note" aria-label={"Task " + folder.key + (folder.project ? " in " + folder.project : "")}>
      {folder.taken_over ? <span className="wb-task-held">You took over</span> : <Ic name="waypoints" size={13} />}
      {folder.project ? <span className="wb-task-project">{folder.project}</span> : null}
      <span className="wb-task-key">{folder.key}</span>
      <b data-tip-compact={folder.title}>{folder.title}</b>
      {folder.project_id && !device ? (
        <a href={"#/projects/" + encodeURIComponent(folder.project_id) + "/tasks?task=" + encodeURIComponent(folder.task_id)}>Open task</a>
      ) : null}
    </div>
  );
}
