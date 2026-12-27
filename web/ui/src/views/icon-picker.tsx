import { useEffect, useRef, useState } from "react";

import { ApiError, errorMessage } from "../api/client";
import { iconImageUrl, uploadIcon } from "../api/icons";
import { PROJECT_ICONS } from "../api/projects";
import { Ic } from "../ui/icons";

/* Spec 100: the one icon picker of projects and Workbench spaces: a built-in
   icon, or a picture from the computer. */

export interface IconPickerProps {
  value: string;
  onPick: (icon: string) => void;
  /* The laptop that keeps the icon; omitted is this one. */
  device?: string;
  label?: string;
  /* Shown first when the owner can go back to having no icon. */
  clearLabel?: string;
}

export function UploadPictureButton({
  fit,
  device,
  disabled,
  className = "btn btn-secondary btn-sm",
  onUploaded,
  onError,
}: {
  fit: "cover" | "contain";
  device?: string;
  disabled?: boolean;
  className?: string;
  onUploaded: (icon: string) => void;
  onError: (message: string) => void;
}) {
  const input = useRef<HTMLInputElement>(null);
  const alive = useRef(true);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  const send = (file: File) => {
    setBusy(true);
    onError("");
    uploadIcon(file, fit, device)
      .then((icon) => alive.current && onUploaded(icon))
      .catch((err) => alive.current && onError(err instanceof Error && !(err instanceof ApiError) ? err.message : errorMessage(err)))
      .finally(() => alive.current && setBusy(false));
  };
  return (
    <>
      <button type="button" className={className} disabled={disabled || busy} onClick={() => input.current?.click()}>
        <Ic name="upload" size={14} />
        {busy ? "Uploading…" : "Upload picture"}
      </button>
      <input
        ref={input}
        type="file"
        accept="image/*"
        aria-label="Picture file"
        hidden
        onChange={(event) => {
          const file = event.target.files?.[0];
          event.target.value = "";
          if (file) send(file);
        }}
      />
    </>
  );
}

export function IconPicker({ value, onPick, device, label = "Icons", clearLabel }: IconPickerProps) {
  const [error, setError] = useState("");
  const picture = iconImageUrl(value, device);
  return (
    <div className="icon-picker">
      <div className="pj-icon-grid" role="group" aria-label={label}>
        {PROJECT_ICONS.map((name) => (
          <button
            key={name}
            type="button"
            className="pj-icon-tile"
            aria-label={name}
            aria-pressed={name === value}
            onClick={() => onPick(name)}
          >
            <Ic name={name} size={17} />
          </button>
        ))}
      </div>
      <div className="icon-picker-row">
        {picture ? <img className="icon-picker-now" src={picture} alt="The uploaded picture" /> : null}
        <UploadPictureButton fit="contain" device={device} onUploaded={onPick} onError={setError} />
        {clearLabel && value ? (
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => onPick("")}>
            {clearLabel}
          </button>
        ) : null}
      </div>
      {error ? (
        <p className="err" role="alert">
          <Ic name="circle-alert" size={12} />
          {error}
        </p>
      ) : null}
    </div>
  );
}
