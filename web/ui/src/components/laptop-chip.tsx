import { Ic } from "../ui/icons";
import "../styles/pages/devices.css";

/* Inline laptop origin label (spec 95 REQ-MDV-002, MD·4, MD·6, MD·7, MD·13). */
export function LaptopChip({ name }: { name: string }) {
  return (
    <span className="mdv-laptop-chip">
      <Ic name="laptop" size={11} />
      <span data-tip-compact={name}>{name}</span>
    </span>
  );
}
