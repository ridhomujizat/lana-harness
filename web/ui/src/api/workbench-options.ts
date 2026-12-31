import { request } from "./client";

/* API-WBA-002: the choices the Workbench tab offers for each coding agent,
   plus what the machine reports about it (installed, signed in). */

export type WorkbenchReady =
  | "signed_in"
  | "signed_out"
  | "key_set"
  | "key_missing"
  | "unknown";

export interface WorkbenchOptionChoice {
  id: string;
  label: string;
}

export interface WorkbenchPermissionChoice extends WorkbenchOptionChoice {
  /* Only Mode "full auto" may save this mode (REQ-WBA-005). */
  needs_full_auto?: boolean;
}

/* Parts a tool does not let the owner choose, shown as fixed text
   (REQ-WBA-003). */
export interface WorkbenchFixedParts {
  account?: string;
  model?: string;
  permission?: string;
}

export interface WorkbenchAgentOptions {
  id: string;
  name: string;
  installed: boolean;
  ready: WorkbenchReady | string;
  accounts: WorkbenchOptionChoice[];
  models: WorkbenchOptionChoice[];
  permissions: WorkbenchPermissionChoice[];
  fixed?: WorkbenchFixedParts;
  /* Gaps of this tool, as short sentences (REQ-WBA-071). */
  limits?: string[];
}

export interface WorkbenchOptionsResponse {
  agents: WorkbenchAgentOptions[];
}

export function getWorkbenchOptions(): Promise<WorkbenchOptionsResponse> {
  return request<WorkbenchOptionsResponse>("GET", "/v1/agents/workbench-options");
}
