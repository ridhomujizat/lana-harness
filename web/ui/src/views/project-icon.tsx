import { PROJECT_COLORS, PROJECT_ICONS } from "../api/projects";
import type { ProjectColor } from "../api/projects";
import { Ic } from "../ui/icons";

export interface ProjectIconProps {
  icon?: string;
  color?: ProjectColor;
  size?: number;
  className?: string;
}

export function ProjectIcon({
  icon,
  color,
  size = 32,
  className,
}: ProjectIconProps) {
  const palette = (color && PROJECT_COLORS[color]) || PROJECT_COLORS.gray;
  const name = icon && PROJECT_ICONS.includes(icon) ? icon : "folder";
  return (
    <span
      className={"project-icon" + (className ? " " + className : "")}
      data-icon={name}
      aria-hidden="true"
      style={{
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        flex: "none",
        width: size,
        height: size,
        borderRadius: size / 4.5,
        background: palette.bg,
        color: palette.fg,
      }}
    >
      <Ic name={name} size={size * 0.5} />
    </span>
  );
}
