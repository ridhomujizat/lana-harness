import { createContext, useContext } from "react";

/* Spec 95 REQ-MDV-031: the laptop the Workbench on screen belongs to: a linked
   laptop's id, or undefined for this one. The page provides it once; every
   view below reads it and passes it to the API, so nothing in a remote
   Workbench can reach this laptop by accident. */
export const WbDeviceContext = createContext<string | undefined>(undefined);

export function useWbDevice(): string | undefined {
  return useContext(WbDeviceContext);
}

/* A per-session or per-folder key that keeps laptops apart: ids and paths can
   be equal on two of them. This laptop's keys stay as they were. */
export function wbKey(id: string, device?: string): string {
  return device ? device + ":" + id : id;
}
