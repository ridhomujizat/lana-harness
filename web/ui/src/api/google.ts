import { request } from "./client";

/* The Google accounts of the agents (spec 98). */

export type GoogleApproval = "ask" | "auto";

export interface GoogleProduct {
  id: string;
  label: string;
  server: string;
  granted: boolean;
  state: string;
  tools: number;
  reason?: string;
}

export interface GoogleAccount {
  alias: string;
  email: string;
  state: "new" | "linked" | "needs_reauth";
  approval: GoogleApproval;
  error?: string;
  signing_in: boolean;
  linked_at?: number;
  products: GoogleProduct[];
  /* The owner allowed the calendar, so it can sync with Lana's. */
  calendar: boolean;
}

interface GoogleAccounts {
  accounts: GoogleAccount[];
}

const BASE = "/v1/google/accounts";
const one = (alias: string) => BASE + "/" + encodeURIComponent(alias);

export function listGoogleAccounts(): Promise<GoogleAccounts> {
  return request<GoogleAccounts>("GET", BASE);
}

export function addGoogleAccount(alias: string, clientJSON: string): Promise<GoogleAccounts> {
  return request<GoogleAccounts>("POST", BASE, { alias, client_json: clientJSON });
}

export function startGoogleSignIn(alias: string): Promise<{ auth_url: string }> {
  return request<{ auth_url: string }>("POST", one(alias) + "/sign-in", {});
}

export function setGoogleApproval(alias: string, approval: GoogleApproval): Promise<GoogleAccounts> {
  return request<GoogleAccounts>("PATCH", one(alias), { approval });
}

export function removeGoogleAccount(alias: string): Promise<{ revoked: boolean }> {
  return request<{ revoked: boolean }>("DELETE", one(alias));
}
