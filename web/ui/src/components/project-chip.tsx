import { Ic } from "../ui/icons";
import "../styles/pages/devices.css";

/* Spec 94 REQ-PJ-036: the project of a room as a quiet inline chip. */
export function ProjectChip({ name }: { name: string }) {
  return (
    <span className="project-chip">
      <Ic name="folder" size={11} />
      <span data-tip-compact={name}>{name}</span>
    </span>
  );
}
