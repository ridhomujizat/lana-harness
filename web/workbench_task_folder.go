package web

import "net/http"

// taskFolderLimit caps the folders of one lookup.
const taskFolderLimit = 100

// taskFolder names the task that a worktree folder belongs to.
type taskFolder struct {
	Dir       string `json:"dir"`
	ProjectID string `json:"project_id,omitempty"`
	Project   string `json:"project,omitempty"`
	TaskID    string `json:"task_id"`
	Key       string `json:"key"`
	Title     string `json:"title"`
	TakenOver bool   `json:"taken_over"`
}

// handleWorkbenchTaskFolders answers GET /v1/workbench/task-folders?dir=...
// with the project and task of each given folder that is a task worktree.
func (s *Server) handleWorkbenchTaskFolders(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	port := s.projectBackend
	if port == nil {
		port, _ = s.backend.(ProjectBackend)
	}
	dirs := r.URL.Query()["dir"]
	folders := make([]taskFolder, 0, len(dirs))
	for _, dir := range dirs[:min(len(dirs), taskFolderLimit)] {
		task, held, err := svc.WorktreeTask(r.Context(), dir)
		if err != nil {
			continue
		}
		f := taskFolder{Dir: dir, ProjectID: task.Scope.ProjectID, TaskID: task.ID, Key: task.Key, Title: task.Title, TakenOver: held}
		if f.ProjectID != "" && port != nil {
			if store := port.ProjectStore(); store != nil {
				if p, err := store.Get(f.ProjectID); err == nil {
					f.Project = p.Name
				}
			}
		}
		folders = append(folders, f)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}
