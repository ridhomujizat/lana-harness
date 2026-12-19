import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { listWorkbenchFolders, type WorkbenchFolderList } from "../api/workbench";
import { Button, Field, IconButton, Input } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { Dialog } from "../ui/ui";

interface AgentFolderProps {
  value: string;
  defaultFolder?: string;
  coding?: boolean;
  disabled: boolean;
  onChange: (path: string) => void;
}

/* The first-run wizard has a fixed default. Later agents leave workspace
   unset so Lana creates a separate folder when their first chat starts. */
export function AgentFolder({ value, defaultFolder = "", coding, disabled, onChange }: AgentFolderProps) {
  const [picking, setPicking] = useState(false);
  const custom = value.trim() !== "" && value !== defaultFolder;
  return (
    <div className="agent-folder field" role="group" aria-label="Working folder">
      <div className="agent-folder-heading">
        <span className="label">Working folder</span>
        {custom && (
          <Button size="sm" variant="ghost" disabled={disabled} onClick={() => onChange(defaultFolder)}>
            Use default
          </Button>
        )}
      </div>
      <div className="agent-folder-choice">
        <Ic name="folder" size={17} />
        <span>
          <span className="label">{custom ? value : defaultFolder || "Automatic"}</span>
          <span className="hint">
            {custom || defaultFolder
              ? "The agent looks for files and saves its work here."
              : "Lana creates a separate folder for this agent’s files."}
          </span>
        </span>
        <Button size="sm" disabled={disabled} onClick={() => setPicking(true)} aria-haspopup="dialog">
          {custom ? "Change folder" : "Choose folder"}
        </Button>
      </div>
      {coding && !custom && <span className="hint">For an existing project, choose the folder that contains your code.</span>}
      {picking && createPortal(
        <FolderPicker
          current={custom ? value : ""}
          onCancel={() => setPicking(false)}
          onChoose={(path) => {
            onChange(path);
            setPicking(false);
          }}
        />,
        document.body
      )}
    </div>
  );
}

export interface FolderPickerProps {
  current: string;
  title?: string;
  onCancel: () => void;
  onChoose: (path: string) => void;
}

export function FolderPicker({ current, title = "Choose a working folder", onCancel, onChoose }: FolderPickerProps) {
  const [path, setPath] = useState(current || "~");
  const [manual, setManual] = useState(false);
  const [typed, setTyped] = useState(current);
  const [result, setResult] = useState<{ path: string; list: WorkbenchFolderList | null }>();
  const list = result?.path === path ? result.list : undefined;
  const selection = manual ? typed.trim() : list?.display;

  useEffect(() => {
    let active = true;
    listWorkbenchFolders(path)
      .then((list) => {
        if (active) setResult({ path, list });
      })
      .catch(() => {
        if (active) setResult({ path, list: null });
      });
    return () => { active = false; };
  }, [path]);

  return (
    <Dialog title={title} className="agent-folder-picker" onClose={onCancel}>
      <p className="hint">Choose where the agent looks for files and saves its work on the computer running Lana.</p>
      {manual ? (
        <Field label="Folder path" hint="Use a full path or start with ~/ for your home folder.">
          <Input
            autoFocus
            autoComplete="off"
            spellCheck={false}
            placeholder="~/Documents/Reports"
            value={typed}
            onChange={(event) => setTyped(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                event.preventDefault();
                if (selection) onChoose(selection);
              }
            }}
          />
        </Field>
      ) : (
        <div className="agent-folder-browser">
          <div className="agent-folder-location" data-autofocus tabIndex={-1}>
            <IconButton
              icon="arrow-up"
              label="Go to parent folder"
              disabled={!list?.parent}
              onClick={() => list?.parent && setPath(list.parent)}
            />
            <span aria-live="polite">
              {list ? (list.parent ? list.display : "Home") : list === null ? "Folder unavailable" : "Loading folders…"}
            </span>
          </div>
          <div className="agent-folder-list" key={path}>
            {list === null && (
              <div role="alert">
                <p>Can’t open this folder. You can enter a path manually.</p>
                {path !== "~" && <Button size="sm" onClick={() => setPath("~")}>Go to home folder</Button>}
              </div>
            )}
            {list?.entries.map((entry) => (
              <button key={entry.path} className="agent-folder-entry" type="button" onClick={() => setPath(entry.path)}>
                <Ic name="folder" />
                <span>{entry.name}</span>
                <Ic name="chevron-right" size={14} />
              </button>
            ))}
            {list?.entries.length === 0 && <p className="hint">No subfolders here.</p>}
            {list?.truncated && <p className="hint">Some folders are hidden. Enter a path to use one.</p>}
          </div>
        </div>
      )}
      <div className="dialog-actions">
        <Button variant="ghost" onClick={() => setManual(!manual)}>
          {manual ? "Browse folders" : "Enter path"}
        </Button>
        <Button onClick={onCancel}>Cancel</Button>
        <Button variant="primary" disabled={!selection} onClick={() => selection && onChoose(selection)}>
          Use folder
        </Button>
      </div>
    </Dialog>
  );
}
