import { Ic } from "../ui/icons";
import "../styles/pages/devices.css";

/* Spec 94 REQ-PJ-036: the project of a room as a quiet inline chip. With href
   it links to the project chat of the session the agent is in. */
export function ProjectChip({ name, href }: { name: string; href?: string }) {
  const body = (
    <>
      <Ic name="folder" size={11} />
      <span data-tip-compact={name}>{name}</span>
    </>
  );
  if (href) {
    return (
      <a className="project-chip" href={href}>
        {body}
      </a>
    );
  }
  return <span className="project-chip">{body}</span>;
}
