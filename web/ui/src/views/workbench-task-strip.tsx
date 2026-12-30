import { useContext } from "react";
import { Ic } from "../ui/icons";
import { useTaskFolder } from "./workbench-task-folder";
import { WbTasksContext } from "./workbench-tasks";

/* Under a pane's header: the project and the task this folder belongs to,
   whether the owner took the work over, and the task's details beside it. */
export function TaskStrip({ dir, onFocus }: { dir: string; onFocus?: () => void }) {
  const folder = useTaskFolder(dir);
  const tasks = useContext(WbTasksContext);
  if (!folder) return null;
  const open = tasks?.folderTaskId === folder.task_id;
  return (
    <div className="wb-task-strip" role="note" aria-label={"Task " + folder.key + (folder.project ? " in " + folder.project : "")}>
      {folder.taken_over ? <span className="wb-task-held">You took over</span> : <Ic name="waypoints" size={14} />}
      {folder.project ? <span className="wb-task-project">{folder.project}</span> : null}
      <span className="wb-task-key">{folder.key}</span>
      <b data-tip-compact={folder.title}>{folder.title}</b>
      {folder.project_id && tasks ? (
        <button
          type="button"
          aria-pressed={open}
          onClick={() => {
            /* The panel follows the focused terminal. */
            onFocus?.();
            tasks.toggleFolder(folder.task_id);
          }}
        >
          {open ? "Hide details" : "Task details"}
        </button>
      ) : null}
    </div>
  );
}
