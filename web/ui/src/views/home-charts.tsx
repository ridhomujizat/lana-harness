import type { ReactNode } from "react";
import { EmptyState } from "../ui/gr8r";
import { compact, share } from "./dashboard-common";

/* Charts of the Home page (spec 28, owner request 2026-11-05: Home shows only
   graphics). Plain SVG, sized by viewBox, coloured with Gr8r tokens. */

export interface ShareRow {
  key: string;
  label: string;
  sub?: string;
  value: number;
  /* A mark before the label, such as an agent avatar (spec 43). */
  icon?: ReactNode;
}

/* Horizontal share bars, e.g. tokens by model, agent or source. */
export function ShareBars({ rows, empty, unit = "tok" }: { rows: ShareRow[]; empty: string; unit?: string }) {
  const total = rows.reduce((sum, row) => sum + row.value, 0);
  if (rows.length === 0 || total === 0) {
    return <EmptyState size="sm" icon="chart-bar" text={empty} />;
  }
  const max = Math.max(...rows.map((row) => row.value));
  return (
    <ul className="hc-bars">
      {rows.map((row) => (
        <li key={row.key}>
          <div className="hc-bars-top">
            {row.icon ? (
              <span className="hc-bars-label">
                {row.icon}
                <span className="trunc">{row.label}</span>
              </span>
            ) : (
              <span className="trunc">{row.label}</span>
            )}
            <b className="num">
              {compact(row.value)} {unit}
            </b>
          </div>
          <div className="hc-track">
            <span style={{ width: (row.value / max) * 100 + "%" }} />
          </div>
          {row.sub ? <span className="hc-bars-sub">{row.sub} · {share(row.value, total)}</span> : null}
        </li>
      ))}
    </ul>
  );
}
