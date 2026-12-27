import { request } from "./client";
import { devicePath } from "./devices";

/* Spec 100: pictures the owner uploads for a project, a Workbench space or an
   agent. An icon field names one as "img:<id>"; any other value is the name of
   a built-in icon. */

const PREFIX = "img:";
const SIDE = 160;
const MAX_INPUT = 20 * 1024 * 1024;

export function isImageIcon(icon: string | undefined | null): icon is string {
  return Boolean(icon) && /^img:[0-9a-f]{32}$/.test(icon as string);
}

/* The URL of an uploaded icon, "" for a built-in one. */
export function iconImageUrl(icon: string | undefined | null, device?: string): string {
  return isImageIcon(icon) ? devicePath(device, "/v1/icons/" + icon.slice(PREFIX.length)) : "";
}

function loadImage(url: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error("This file is not a picture the browser can open."));
    img.src = url;
  });
}

/* Scales any picture the browser can open down to a small square PNG.
   "cover" fills the square and crops (a face); "contain" keeps all of it (a
   logo). */
export async function squarePng(file: File, fit: "cover" | "contain"): Promise<Blob> {
  const url = URL.createObjectURL(file);
  try {
    const img = await loadImage(url);
    /* An SVG without a size reports 0. */
    const width = img.naturalWidth || SIDE;
    const height = img.naturalHeight || SIDE;
    const canvas = document.createElement("canvas");
    canvas.width = SIDE;
    canvas.height = SIDE;
    const context = canvas.getContext("2d");
    if (!context) throw new Error("Could not read the picture.");
    const scale = fit === "cover" ? Math.max(SIDE / width, SIDE / height) : Math.min(SIDE / width, SIDE / height);
    context.imageSmoothingQuality = "high";
    context.drawImage(img, (SIDE - width * scale) / 2, (SIDE - height * scale) / 2, width * scale, height * scale);
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/png"));
    if (!blob) throw new Error("Could not read the picture.");
    return blob;
  } finally {
    URL.revokeObjectURL(url);
  }
}

/* Uploads a picture and returns the value to store, "img:<id>". */
export async function uploadIcon(file: File, fit: "cover" | "contain", device?: string): Promise<string> {
  if (file.size > MAX_INPUT) throw new Error("The picture is larger than 20 MB.");
  const png = await squarePng(file, fit);
  const form = new FormData();
  form.append("file", png, "icon.png");
  const result = await request<{ icon: string }>("POST", devicePath(device, "/v1/icons"), form);
  return result.icon;
}
