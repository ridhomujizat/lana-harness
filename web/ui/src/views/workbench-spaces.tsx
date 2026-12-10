import { useMemo, useState } from "react";

import type { WorkbenchSession } from "../api/workbench";
import { Button, Checkbox, Modal } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { SPACE_COLORS, activeSpace, spaceCwd, spaceLabel, spaceSessions, type WbLayout, type WbSpace } from "./workbench-model";

/* Workbench UX r2 (owner, 2026-12-10): one place to manage every space —
   rename in place, change the colour, open one, and close several at once
   (e.g. the "~" spaces New space leaves behind). Closing stops the spaces'
   terminals, so it asks once with the totals. */

export interface ManageSpacesProps {
  layout: WbLayout;
  sessions: Record<string, WorkbenchSession>;
  onClose: () => void;
  onOpen: (spaceId: string) => void;
  onRename: (spaceId: string, name: string) => void;
  onColor: (spaceId: string, color: string) => void;
  onCloseSpaces: (spaceIds: string[]) => void;
}

function shortPath(path: string): string {
  const home = path.replace(/^\/(Users|home)\/[^/]+/, "~");
  const parts = home.split("/");
  return home.length > 40 && parts.length > 3 ? parts[0] + "/…/" + parts.slice(-2).join("/") : home;
}

function plural(n: number, word: string): string {
  return n + " " + word + (n === 1 ? "" : "s");
}

function Tile({ space, label }: { space: WbSpace; label: string }) {
  const letter = label === "~" ? "~" : label.replace(/^[^\p{L}\p{N}]+/u, "")[0]?.toUpperCase() || "?";
  return (
    <span className="wb-tile wbs-tile" style={{ background: space.color }}>
      {letter}
    </span>
  );
}

function NameField({ space, label, onRename }: { space: WbSpace; label: string; onRename: (name: string) => void }) {
  const named = space.auto === false ? space.name : "";
  const [value, setValue] = useState(named);
  const commit = () => {
    if (value.trim() !== named.trim()) onRename(value);
  };
  return (
    <input
      className="wbs-name"
      value={value}
      placeholder={label}
      aria-label={"Name of " + label}
      title="Leave it empty to name the space after its folder"
      onChange={(e) => setValue(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") {
          e.stopPropagation();
          setValue(named);
          e.currentTarget.blur();
        }
      }}
    />
  );
}

export function ManageSpacesDialog(props: ManageSpacesProps) {
  const { layout, sessions } = props;
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [confirm, setConfirm] = useState(false);
  const [colorFor, setColorFor] = useState<string | null>(null);
  const current = activeSpace(layout)?.id;

  const rows = useMemo(
    () =>
      layout.spaces.map((sp) => ({
        sp,
        label: spaceLabel(sp, sessions),
        cwd: spaceCwd(sp, sessions),
        n: spaceSessions(sp).filter((id) => sessions[id]).length,
      })),
    [layout, sessions],
  );
  const picked = rows.filter((r) => selected.has(r.sp.id));
  const pickedTerminals = picked.reduce((t, r) => t + r.n, 0);
  const emptyIds = rows.filter((r) => r.n === 0).map((r) => r.sp.id);
  const allOn = rows.length > 0 && picked.length === rows.length;

  const toggle = (id: string, on: boolean) =>
    setSelected((cur) => {
      const next = new Set(cur);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });

  const closeNow = (ids: string[]) => {
    props.onCloseSpaces(ids);
    setSelected(new Set());
    setConfirm(false);
  };
  const askClose = (ids: string[]) => {
    const terminals = rows.filter((r) => ids.includes(r.sp.id)).reduce((t, r) => t + r.n, 0);
    if (terminals === 0) {
      closeNow(ids);
      return;
    }
    setSelected(new Set(ids));
    setConfirm(true);
  };

  const totalTerminals = rows.reduce((t, r) => t + r.n, 0);
  const footer = confirm ? (
    <>
      <Button onClick={() => setConfirm(false)}>Back</Button>
      <Button variant="danger" data-autofocus onClick={() => closeNow(picked.map((r) => r.sp.id))}>
        {"Close " + plural(picked.length, "space")}
      </Button>
    </>
  ) : (
    <>
      <span className="wbs-foot-note">
        {picked.length ? plural(picked.length, "space") + " selected · " + plural(pickedTerminals, "terminal") : ""}
      </span>
      <Button onClick={props.onClose}>Done</Button>
      <Button variant="danger" disabled={!picked.length} onClick={() => askClose(picked.map((r) => r.sp.id))}>
        {picked.length ? "Close " + plural(picked.length, "space") : "Close spaces"}
      </Button>
    </>
  );

  return (
    <Modal
      title="Manage spaces"
      subtitle={plural(rows.length, "space") + " · " + plural(totalTerminals, "terminal")}
      onClose={props.onClose}
      className="wbs-modal"
      footer={footer}
    >
      {confirm ? (
        <div className="wbs-confirm">
          <p>
            {"Close " + picked.map((r) => r.label).join(", ") + "? "}
            {pickedTerminals === 1
              ? "Its terminal is stopped, with whatever runs in it."
              : "Their " + pickedTerminals + " terminals are stopped, with whatever runs in them."}
          </p>
        </div>
      ) : (
        <>
          <div className="wbs-bar">
            <label className="wbs-check-all">
              <Checkbox
                checked={allOn}
                aria-label="Select every space"
                onChange={(on) => setSelected(on ? new Set(rows.map((r) => r.sp.id)) : new Set())}
              />
              <span>All</span>
            </label>
            {emptyIds.length ? (
              <button type="button" className="wbs-link" onClick={() => setSelected(new Set(emptyIds))}>
                {"Select empty (" + emptyIds.length + ")"}
              </button>
            ) : null}
          </div>
          <ul className="wbs-list">
            {rows.map(({ sp, label, cwd, n }) => (
              <li key={sp.id} className={"wbs-row" + (selected.has(sp.id) ? " is-picked" : "")}>
                <Checkbox
                  checked={selected.has(sp.id)}
                  aria-label={"Select " + label}
                  onChange={(on) => toggle(sp.id, on)}
                />
                <button
                  type="button"
                  className="wbs-tile-btn"
                  aria-label={"Colour of " + label}
                  aria-expanded={colorFor === sp.id}
                  onClick={() => setColorFor((c) => (c === sp.id ? null : sp.id))}
                >
                  <Tile space={sp} label={label} />
                </button>
                <span className="wbs-main">
                  <NameField key={sp.name + String(sp.auto)} space={sp} label={label} onRename={(name) => props.onRename(sp.id, name)} />
                  <span className="wbs-meta" title={cwd || undefined}>
                    {plural(n, "terminal")}
                    {cwd ? " · " + shortPath(cwd) : ""}
                  </span>
                  {colorFor === sp.id ? (
                    <span className="wbs-colors" role="group" aria-label={"Colour of " + label}>
                      {SPACE_COLORS.map((c) => (
                        <button
                          key={c}
                          type="button"
                          className={"wb-menu-swatch" + (c.toLowerCase() === sp.color.toLowerCase() ? " is-on" : "")}
                          style={{ background: c }}
                          aria-label={"Colour " + c}
                          aria-pressed={c.toLowerCase() === sp.color.toLowerCase()}
                          onClick={() => {
                            props.onColor(sp.id, c);
                            setColorFor(null);
                          }}
                        />
                      ))}
                    </span>
                  ) : null}
                </span>
                {sp.id === current ? <span className="wbs-current">Current</span> : null}
                <span className="wbs-actions">
                  {sp.id === current ? null : (
                    <button
                      type="button"
                      className="wb-icon-btn"
                      aria-label={"Open " + label}
                      data-tip="Open"
                      onClick={() => {
                        props.onOpen(sp.id);
                        props.onClose();
                      }}
                    >
                      <Ic name="arrow-right" size={15} />
                    </button>
                  )}
                  <button
                    type="button"
                    className="wb-icon-btn wbs-close"
                    aria-label={"Close " + label}
                    data-tip="Close space"
                    onClick={() => askClose([sp.id])}
                  >
                    <Ic name="trash" size={15} />
                  </button>
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
    </Modal>
  );
}
