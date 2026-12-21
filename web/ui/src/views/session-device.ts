import { createContext, useContext } from "react";

/* Carries the linked laptop id of an open remote room down to attachment and
   approval sub-components without threading a prop through every turn row.
   Undefined for local sessions (REQ-MDV-001). */
export const SessionDeviceContext = createContext<string | undefined>(undefined);

export function useSessionDevice(): string | undefined {
  return useContext(SessionDeviceContext);
}
