import { Fragment, useMemo, useState } from "react";

import type { WorkbenchSession } from "../api/workbench";
import { Button, Checkbox, Modal } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { IconPicker } from "./icon-picker";
import { SpaceTile } from "./space-tile";
import { wbKey } from "./workbench-device";
import { SPACE_COLORS, activeSpace, spaceCwd, spaceLabel, spaceSessions, type WbLayout, type WbSpace } from "./workbench-model";

/* Workbench UX r2 (owner, 2026-12-10): one place to manage every space —
   rename in place, change the colour, open one, and close several at once
   (e.g. the "~" spaces New space leaves behind). Closing stops the spaces'
   terminals, so it asks once with the totals. With linked laptops the list
   has one group per laptop, whichever one is on screen (owner, 2026-12-22). */

/* One laptop's spaces; device is undefined for this one. */
export interface SpaceGroup {
  device?: string;
  name: string;
  layout: WbLayout;
  sessions: Record<string, WorkbenchSession>;
}

export interface ManageSpacesProps {
  groups: SpaceGroup[];
  /* The laptop on screen: its active space is the current one. */
  currentDevice?: string;
  onClose: () => void;
  onOpen: (spaceId: string, device?: string) => void;
  onRename: (spaceId: string, name: string, device?: string) => void;
  onColor: (spaceId: string, color: string, device?: string) => void;
  onIcon: (spaceId: string, icon: string, device?: string) => void;
  /* This laptop's spaces only: they are the ones the sidebar shows. */
  onPin: (spaceId: string, pinned: boolean) => void;
  onCloseSpaces: (spaceIds: string[], device?: string) => void;
}

function shortPath(path: string): string {
  const home = path.replace(/^\/(Users|home)\/[^/]+/, "~");
  const parts = home.split("/");
  return home.length > 40 && parts.length > 3 ? parts[0] + "/…/" + parts.slice(-2).join("/") : home;
}

function plural(n: number, word: string): string {
  return n + " " + word + (n === 1 ? "" : "s");
}

function NameField({ space, label, title, onRename }: { space: WbSpace; label: string; title: string; onRename: (name: string) => void }) {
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
      aria-label={"Name of " + title}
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
  const { groups, currentDevice } = props;
  const many = groups.length > 1;
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [confirm, setConfirm] = useState(false);
  const [colorFor, setColorFor] = useState<string | null>(null);

  const rows = useMemo(
    () =>
      groups.flatMap((group) => {
        const { device, layout, sessions } = group;
        const current = device === currentDevice ? activeSpace(layout)?.id : undefined;
        return layout.spaces.map((sp) => {
          const label = spaceLabel(sp, sessions);
          return {
            sp,
            group,
            key: wbKey(sp.id, device),
            label,
            /* Two laptops can have a space of the same name. */
            title: device && groups.length > 1 ? label + " on " + group.name : label,
            cwd: spaceCwd(sp, sessions),
            n: spaceSessions(sp).filter((id) => sessions[id]).length,
            current: sp.id === current,
          };
        });
      }),
    [groups, currentDevice],
  );
  const picked = rows.filter((r) => selected.has(r.key));
  const pickedTerminals = picked.reduce((t, r) => t + r.n, 0);
  const emptyIds = rows.filter((r) => r.n === 0).map((r) => r.key);
  const allOn = rows.length > 0 && picked.length === rows.length;

  const toggle = (keys: string[], on: boolean) =>
    setSelected((cur) => {
      const next = new Set(cur);
      for (const key of keys) {
        if (on) next.add(key);
        else next.delete(key);
      }
      return next;
    });

  const closeNow = (keys: string[]) => {
    for (const group of groups) {
      const ids = rows.filter((r) => r.group === group && keys.includes(r.key)).map((r) => r.sp.id);
      if (ids.length) props.onCloseSpaces(ids, group.device);
    }
    setSelected(new Set());
    setConfirm(false);
  };
  const askClose = (ids: string[]) => {
    const terminals = rows.filter((r) => ids.includes(r.key)).reduce((t, r) => t + r.n, 0);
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
      <Button variant="danger" data-autofocus onClick={() => closeNow(picked.map((r) => r.key))}>
        {"Close " + plural(picked.length, "space")}
      </Button>
    </>
  ) : (
    <>
      <span className="wbs-foot-note">
        {picked.length ? plural(picked.length, "space") + " selected · " + plural(pickedTerminals, "terminal") : ""}
      </span>
      <Button onClick={props.onClose}>Done</Button>
      <Button variant="danger" disabled={!picked.length} onClick={() => askClose(picked.map((r) => r.key))}>
        {picked.length ? "Close " + plural(picked.length, "space") : "Close spaces"}
      </Button>
    </>
  );

  const renderRow = ({ sp, group, key, label, title, cwd, n, current }: (typeof rows)[number]) => (
    <li key={key} className={"wbs-row" + (selected.has(key) ? " is-picked" : "")}>
      <Checkbox
        checked={selected.has(key)}
        aria-label={"Select " + title}
        onChange={(on) => toggle([key], on)}
      />
      <button
        type="button"
        className="wbs-tile-btn"
        aria-label={"Colour and icon of " + title}
        aria-expanded={colorFor === key}
        onClick={() => setColorFor((c) => (c === key ? null : key))}
      >
        <SpaceTile space={sp} label={label} size={26} className="wbs-tile" device={group.device ?? ""} />
      </button>
      <span className="wbs-main">
        <NameField key={sp.name + String(sp.auto)} space={sp} label={label} title={title} onRename={(name) => props.onRename(sp.id, name, group.device)} />
        <span className="wbs-meta" title={cwd || undefined}>
          {plural(n, "terminal")}
          {cwd ? " · " + shortPath(cwd) : ""}
        </span>
        {colorFor === key ? (
          <span className="wbs-colors" role="group" aria-label={"Colour of " + title}>
            {SPACE_COLORS.map((c) => (
              <button
                key={c}
                type="button"
                className={"wb-menu-swatch" + (c.toLowerCase() === sp.color.toLowerCase() ? " is-on" : "")}
                style={{ background: c }}
                aria-label={"Colour " + c}
                aria-pressed={c.toLowerCase() === sp.color.toLowerCase()}
                onClick={() => {
                  props.onColor(sp.id, c, group.device);
                  setColorFor(null);
                }}
              />
            ))}
          </span>
        ) : null}
        {colorFor === key ? (
          <IconPicker
            value={sp.icon || ""}
            device={group.device}
            label={"Icon of " + title}
            clearLabel="Use the letter"
            onPick={(icon) => props.onIcon(sp.id, icon, group.device)}
          />
        ) : null}
      </span>
      {current ? <span className="wbs-current">Current</span> : null}
      <span className="wbs-actions">
        {group.device ? null : (
          <button
            type="button"
            className={"wb-icon-btn" + (sp.pinned ? " is-on" : "")}
            aria-label={(sp.pinned ? "Unpin " : "Pin ") + title}
            aria-pressed={Boolean(sp.pinned)}
            data-tip={sp.pinned ? "Unpin from sidebar" : "Pin to sidebar"}
            onClick={() => props.onPin(sp.id, !sp.pinned)}
          >
            <Ic name={sp.pinned ? "pin-off" : "pin"} size={16} />
          </button>
        )}
        {current ? null : (
          <button
            type="button"
            className="wb-icon-btn"
            aria-label={"Open " + title}
            data-tip="Open"
            onClick={() => {
              props.onOpen(sp.id, group.device);
              props.onClose();
            }}
          >
            <Ic name="arrow-right" size={16} />
          </button>
        )}
        <button
          type="button"
          className="wb-icon-btn wbs-close"
          aria-label={"Close " + title}
          data-tip="Close space"
          onClick={() => askClose([key])}
        >
          <Ic name="trash-2" size={16} />
        </button>
      </span>
    </li>
  );

  return (
    <Modal
      title="Manage spaces"
      subtitle={(many ? plural(groups.length, "laptop") + " · " : "") + plural(rows.length, "space") + " · " + plural(totalTerminals, "terminal")}
      onClose={props.onClose}
      className="wbs-modal"
      footer={footer}
    >
      {confirm ? (
        <div className="wbs-confirm">
          <p>
            {"Close " + picked.map((r) => r.title).join(", ") + "? "}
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
                onChange={(on) => setSelected(on ? new Set(rows.map((r) => r.key)) : new Set())}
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
            {groups.map((g) => {
              const mine = rows.filter((r) => r.group === g);
              return (
                <Fragment key={g.device ?? ""}>
                  {many ? (
                    <li className="wbs-group">
                      <Checkbox
                        checked={mine.length > 0 && mine.every((r) => selected.has(r.key))}
                        disabled={!mine.length}
                        aria-label={"Select every space on " + g.name}
                        onChange={(on) => toggle(mine.map((r) => r.key), on)}
                      />
                      <Ic name="laptop" size={14} />
                      <span className="wbs-group-name">{g.name}</span>
                      <span className="wbs-group-n">
                        {mine.length ? plural(mine.length, "space") + " · " + plural(mine.reduce((t, r) => t + r.n, 0), "terminal") : "No spaces"}
                      </span>
                    </li>
                  ) : null}
                  {mine.map(renderRow)}
                </Fragment>
              );
            })}
          </ul>
        </>
      )}
    </Modal>
  );
}
