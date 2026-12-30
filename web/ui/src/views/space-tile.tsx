import { useState } from "react";

import { iconImageUrl } from "../api/icons";
import { PROJECT_ICONS } from "../api/projects";
import { Ic, iconSizeFor } from "../ui/icons";
import { useWbDevice } from "./workbench-device";
import type { WbSpace } from "./workbench-model";

/* The square tile of a Workbench space: its picture or icon (spec 100), else
   the first letter of its name on its colour. */
export function SpaceTile({
  space,
  label,
  size = 22,
  letterSize,
  className = "",
  device: deviceProp,
}: {
  space: Pick<WbSpace, "color" | "icon">;
  label: string;
  size?: number;
  letterSize?: number;
  className?: string;
  /* The laptop of the space: "" is this one, omitted is the one on screen. */
  device?: string;
}) {
  const onScreen = useWbDevice();
  const device = deviceProp ?? onScreen;
  const picture = iconImageUrl(space.icon, device);
  const [failed, setFailed] = useState("");
  const base = "wb-tile" + (className ? " " + className : "");
  const box = { width: size, height: size };
  if (picture && failed !== picture) {
    return (
      <span className={base + " is-picture"} style={box}>
        <img src={picture} alt="" draggable={false} onError={() => setFailed(picture)} />
      </span>
    );
  }
  const letter = label === "~" ? "~" : label.replace(/^[^\p{L}\p{N}]+/u, "")[0]?.toUpperCase() || "?";
  return (
    <span className={base} style={{ ...box, background: space.color, ...(letterSize ? { fontSize: letterSize } : {}) }}>
      {space.icon && PROJECT_ICONS.includes(space.icon) ? <Ic name={space.icon} size={iconSizeFor(size * 0.6)} /> : letter}
    </span>
  );
}
