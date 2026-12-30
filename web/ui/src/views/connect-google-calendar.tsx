import type { CSSProperties } from "react";
import { useState } from "react";
import { connectGoogle, disconnectGoogle, putGoogle, syncGoogle } from "../api/calendar";
import type { GoogleLink, GoogleState } from "../api/calendar";
import { errorMessage } from "../api/client";
import type { GoogleAccount } from "../api/google";
import { Badge, Button, Checkbox, Modal, Radio, Toggle } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { Alert } from "./settings-pages";
import { ago } from "./workflow-common";

export const SYNC_WORDS: Record<GoogleState, [string, BadgeTone]> = {
  off: ["Off", "gray"],
  linked: ["On", "green"],
  syncing: ["Syncing", "accent"],
  needs_reauth: ["Sign in again", "amber"],
  error: ["Sync error", "red"],
};

/* The calendar part of one account (spec 98 REQ-GGL-040): the sync with
   Lana's calendar, for one account at a time. */
export function CalendarSync({
  account,
  link,
  onChanged,
}: {
  account: GoogleAccount;
  link: GoogleLink;
  onChanged: () => Promise<void>;
}) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [moving, setMoving] = useState(false);
  const mine = link.state !== "off" && link.alias === account.alias;
  const other = link.state !== "off" && link.alias && !mine ? link.alias : "";
  const on = mine && link.state !== "needs_reauth";

  async function act(name: string, run: () => Promise<unknown>) {
    setBusy(name);
    setError("");
    try {
      await run();
    } catch (failure) {
      setError(errorMessage(failure));
    }
    await onChanged();
    setBusy("");
  }

  const connect = () => {
    setMoving(false);
    void act("toggle", () => connectGoogle(account.alias));
  };
  const save = (target: string, changed?: { id: string; selected: boolean }) =>
    void act("save", () =>
      putGoogle(
        link.calendars.map((c) => ({ id: c.id, selected: c.id === changed?.id ? changed.selected : c.selected })),
        target
      )
    );

  return (
    <div className="gacc-cal" role="group" aria-label={"Calendar of " + account.alias}>
      <div className="gacc-cal-head">
        <Toggle
          aria-label={"Sync " + account.alias + " with Lana Calendar"}
          checked={mine}
          disabled={busy !== "" || (!mine && !account.calendar)}
          onChange={(value) => {
            if (!value) void act("toggle", disconnectGoogle);
            else if (other) setMoving(true);
            else connect();
          }}
        />
        <span className="gacc-cal-name">Sync with Lana Calendar</span>
        {mine ? <Badge tone={SYNC_WORDS[link.state][1]}>{SYNC_WORDS[link.state][0]}</Badge> : null}
        {on && link.last_sync ? <span className="mdv-help">Synced {ago(link.last_sync)}</span> : null}
        {on ? (
          <Button
            size="sm"
            variant="ghost"
            icon="refresh-cw"
            loading={busy === "sync"}
            disabled={busy !== ""}
            onClick={() => void act("sync", syncGoogle)}
          >
            Sync now
          </Button>
        ) : null}
      </div>
      {!account.calendar && !mine ? (
        <p className="mdv-help">To use this, sign in again and allow Google Calendar.</p>
      ) : null}
      {error || (mine && link.error) ? <Alert tone="danger" message={error || link.error} /> : null}
      {on ? (
        <div className="gacc-cals" role="table" aria-label="Google calendars">
          <div className="gacc-cals-row gacc-cals-head" role="row">
            <span role="columnheader">Show</span>
            <span role="columnheader">Calendar</span>
            <span role="columnheader">New events go here</span>
          </div>
          {link.calendars.map((cal) => (
            <div className="gacc-cals-row" role="row" key={cal.id}>
              <span role="cell">
                <Checkbox
                  aria-label={"Show " + cal.name}
                  checked={cal.selected}
                  disabled={busy !== "" || cal.id === link.target}
                  onChange={(selected) => save(link.target, { id: cal.id, selected })}
                />
              </span>
              <span className="gacc-cals-name" role="cell">
                <span className="pdot" style={{ "--c": cal.color } as CSSProperties} />
                <span className="trunc">{cal.name}</span>
                {!cal.writable ? <Badge tone="gray">Read only</Badge> : null}
              </span>
              <span role="cell">
                <Radio
                  aria-label={"New events go to " + cal.name}
                  name="gcal-target"
                  checked={link.target === cal.id}
                  disabled={busy !== "" || !cal.writable}
                  onChange={() => save(cal.id, { id: cal.id, selected: true })}
                />
              </span>
            </div>
          ))}
        </div>
      ) : null}
      {moving ? (
        <Modal
          title={"Sync with " + account.alias + " instead?"}
          size="sm"
          onClose={() => setMoving(false)}
          footer={
            <>
              <span className="sp" />
              <Button variant="secondary" onClick={() => setMoving(false)}>
                Cancel
              </Button>
              <Button variant="primary" onClick={connect}>
                Use {account.alias}
              </Button>
            </>
          }
        >
          <p className="mdv-help">
            Lana Calendar syncs with one account at a time. Events from {other} leave Lana and stay in Google. Your Lana
            events stay in Lana.
          </p>
        </Modal>
      ) : null}
    </div>
  );
}
