import { useState } from "react";

import { iconImageUrl } from "../api/icons";
import { PROJECT_COLORS, PROJECT_ICONS } from "../api/projects";
import type { ProjectColor } from "../api/projects";
import { Ic } from "../ui/icons";

export interface ProjectIconProps {
  icon?: string;
  color?: ProjectColor;
  size?: number;
  className?: string;
  /* The linked laptop that owns the project; omitted is this one. */
  device?: string;
}

export function ProjectIcon({
  icon,
  color,
  size = 32,
  className,
  device,
}: ProjectIconProps) {
  const palette = (color && PROJECT_COLORS[color]) || PROJECT_COLORS.gray;
  const name = icon && PROJECT_ICONS.includes(icon) ? icon : "folder";
  /* An uploaded picture (spec 100); the folder stands in when it is gone. */
  const picture = iconImageUrl(icon, device);
  const [failed, setFailed] = useState("");
  const show = picture && failed !== picture;
  return (
    <span
      className={"project-icon" + (className ? " " + className : "")}
      data-icon={show ? "image" : name}
      aria-hidden="true"
      style={{
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        flex: "none",
        width: size,
        height: size,
        borderRadius: size / 4.5,
        background: show ? "transparent" : palette.bg,
        color: palette.fg,
      }}
    >
      {show ? (
        <img
          src={picture}
          alt=""
          draggable={false}
          style={{ width: "100%", height: "100%", borderRadius: "inherit", objectFit: "contain" }}
          onError={() => setFailed(picture)}
        />
      ) : (
        <Ic name={name} size={size * 0.5} />
      )}
    </span>
  );
}
