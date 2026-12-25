import { useCallback, useEffect, useState } from "react";
import {
  getGoogle,
  getSettings,
  putSettings,
  rotateICS,
  syncGoogle,
} from "../api/calendar";
import type { CalendarSettings, GoogleLink } from "../api/calendar";
import { errorMessage } from "../api/client";
import { Ic } from "../ui/icons";
import { Badge, Button, Drawer, Field, Input, Seg, Toggle, useToast } from "../ui/gr8r";
import { SYNC_WORDS } from "./connect-google-calendar";
import { ago } from "./workflow-common";

/* Calendar settings drawer (spec #35 API-CAL-009..014): time zone, week start,
   daily Telegram agenda, the ICS feed and the state of the Google sync, which is
   set up in Connect. */

export function CalendarSettingsDrawer({ onClose, onChanged }: { onClose: () => void; onChanged: () => void }) {
  const toast = useToast();
  const [settings, setSettings] = useState<CalendarSettings | null>(null);
  const [google, setGoogle] = useState<GoogleLink | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");

  const load = useCallback(async () => {
    try {
      const [s, g] = await Promise.all([getSettings(), getGoogle()]);
      setSettings(s);
      setGoogle(g);
      setError("");
    } catch (failure) {
      setError(errorMessage(failure));
    }
  }, []);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- the first update happens after the await
    void load();
  }, [load]);

  async function act(name: string, run: () => Promise<unknown>, done?: string) {
    setBusy(name);
    try {
      await run();
      if (done) {
        toast.show({ title: done, tone: "ok" });
      }
      await load();
      onChanged();
    } catch (failure) {
      toast.show({ title: "Could not save", body: errorMessage(failure), tone: "error" });
    } finally {
      setBusy("");
    }
  }

  function saveGeneral(next: CalendarSettings) {
    setSettings(next);
    void act("general", () => putSettings({ timezone: next.timezone, week_start: next.week_start, agenda: next.agenda }));
  }

  const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone;

  return (
    <Drawer
      title="Calendar settings"
      onClose={onClose}
      className="csettings"
      header={
        <span className="row" style={{ gap: 8 }}>
          <Ic name="settings" size={15} />
          <b>Calendar settings</b>
        </span>
      }
    >
      {error ? <p className="cform-err">{error}</p> : null}
      {!settings && !error ? <p className="muted">Loading…</p> : null}
      {settings ? (
        <section className="cset-sec">
          <h3 className="cset-h">General</h3>
          <Field
            label="Time zone"
            hint={settings.timezone !== browserZone ? "This browser is on " + browserZone + "; times show in browser time." : "Repeats and the agenda use this zone."}
          >
            <Input
              defaultValue={settings.timezone}
              key={settings.timezone}
              onBlur={(event) => {
                const value = event.target.value.trim();
                if (value && value !== settings.timezone) {
                  saveGeneral({ ...settings, timezone: value });
                }
              }}
            />
          </Field>
          <Field label="Week starts on">
            <Seg
              value={String(settings.week_start)}
              onChange={(value) => saveGeneral({ ...settings, week_start: Number(value) })}
              options={[
                { value: "1", label: "Monday" },
                { value: "0", label: "Sunday" },
              ]}
            />
          </Field>
          <div className="cset-line">
            <div className="grow">
              <b>Daily agenda on Telegram</b>
              <p className="muted">Today&apos;s plan, habits and anything missed yesterday. Also on /agenda.</p>
            </div>
            <Input
              type="time"
              className="cset-time"
              aria-label="Agenda time"
              value={settings.agenda.time}
              disabled={!settings.agenda.enabled}
              onChange={(event) => saveGeneral({ ...settings, agenda: { ...settings.agenda, time: event.target.value } })}
            />
            <Toggle
              aria-label="Daily agenda"
              checked={settings.agenda.enabled}
              onChange={(value) => saveGeneral({ ...settings, agenda: { ...settings.agenda, enabled: value } })}
            />
          </div>
        </section>
      ) : null}

      {settings ? (
        <section className="cset-sec">
          <h3 className="cset-h">Subscribe (ICS)</h3>
          <p className="muted">Read-only feed for Apple or Google Calendar. Anyone with the link can read it.</p>
          <div className="row" style={{ gap: 6 }}>
            <Input readOnly value={settings.ics.url} className="mono grow" aria-label="ICS feed URL" onFocus={(event) => event.target.select()} />
            <Button
              size="sm"
              icon="copy"
              onClick={() => {
                void navigator.clipboard?.writeText(settings.ics.url);
                toast.show({ title: "Feed link copied", tone: "ok" });
              }}
            >
              Copy
            </Button>
            <Button size="sm" variant="ghost" icon="refresh-cw" loading={busy === "ics"} onClick={() => void act("ics", rotateICS, "New link made. The old one stopped working.")}>
              New link
            </Button>
          </div>
        </section>
      ) : null}

      {google ? (
        <section className="cset-sec">
          <div className="row" style={{ gap: 8 }}>
            <h3 className="cset-h grow">Google Calendar</h3>
            <Badge tone={SYNC_WORDS[google.state][1]}>{SYNC_WORDS[google.state][0]}</Badge>
          </div>
          <p className="muted">
            {google.state === "off"
              ? "Two-way: Google events show here, and events you or your agents add go to Google. Turn it on for an account in Connect."
              : "Synced both ways with " + (google.alias || "Google") + (google.last_sync ? ", last " + ago(google.last_sync) : "") + "."}
          </p>
          {google.error ? <p className="cform-err">{google.error}</p> : null}
          <div className="row" style={{ gap: 6 }}>
            <a className="btn btn-secondary btn-sm" href="#/connect/app/google">
              {google.state === "off" ? "Open Connect" : "Manage in Connect"}
            </a>
            {google.state !== "off" && google.state !== "needs_reauth" ? (
              <Button size="sm" variant="ghost" icon="refresh-cw" loading={busy === "sync"} onClick={() => void act("sync", syncGoogle, "Google Calendar synced")}>
                Sync now
              </Button>
            ) : null}
          </div>
        </section>
      ) : null}
    </Drawer>
  );
}
