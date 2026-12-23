import { request } from "./client";

/* Spec 97 REQ-MSY-050: Lana's setup in the coding agents of this laptop
   (API-MSY-015 and 016). */

export type CodingAgentId = "claude" | "codex" | "agy";

/* The Workbench hooks, and shared memory (its hook and MCP server). */
export type CodingAgentPart = "workbench" | "memory";

export interface CodingAgent {
  id: CodingAgentId;
  /* outdated: a part is missing, or runs a Lana that moved. */
  state: "absent" | "none" | "outdated" | "installed";
  missing: CodingAgentPart[];
  error?: string;
}

export interface CodingAgents {
  /* False for a dev or test daemon, which must not touch the owner's agents. */
  allowed: boolean;
  /* Projects with shared memory on this laptop. */
  projects: number;
  agents: CodingAgent[];
}

export function getCodingAgents(): Promise<CodingAgents> {
  return request<CodingAgents>("GET", "/v1/coding-agents");
}

export function putCodingAgent(id: CodingAgentId, install: boolean): Promise<CodingAgents> {
  return request<CodingAgents>("PUT", "/v1/coding-agents", { id, install });
}
