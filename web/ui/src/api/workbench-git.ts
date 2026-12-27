import { request } from "./client";
import { devicePath } from "./devices";
import { onDevice, type WorkbenchPreview } from "./workbench";

/* Spec 66: git data for the Workbench panel (Files, Changes, Worktrees).
   The daemon runs git; see docs/specs/66-workbench-git/api-contract.md. */

export interface GitInfo {
  repo: string;
  worktree: string;
  branch: string;
  short: string;
  head: string;
  color: string;
  detached: boolean;
  main: boolean;
}

/* Spec 70 REQ-WM-002: a folder of several repos. */
export interface GitRootInfo {
  path: string;
  name: string;
  repos: number;
}

/* A dir outside any repo maps to {repo: null} (with root when it holds
   repos); a refused one to {error}. */
export type GitResolved = GitInfo | { repo: null; root?: GitRootInfo } | { error: string };

export function rootOfResolved(value: GitResolved | undefined): GitRootInfo | undefined {
  if (!value || isGitInfo(value) || "error" in value) return undefined;
  return value.root;
}

export function isGitInfo(value: GitResolved | undefined): value is GitInfo {
  return !!value && typeof (value as GitInfo).repo === "string" && !!(value as GitInfo).worktree;
}

export function resolveGitDirs(dirs: string[], device?: string): Promise<{ dirs: Record<string, GitResolved> }> {
  return request("POST", devicePath(device, "/v1/workbench/git/resolve"), { dirs });
}

export type GitScope = "uncommitted" | "branch" | "last_commit" | `commit:${string}`;

export type GitFileStatus = "M" | "A" | "D" | "R" | "U" | "C";

export interface GitFileChange {
  path: string;
  old_path?: string;
  status: GitFileStatus;
  add: number;
  del: number;
  binary: boolean;
}

export interface GitCommit {
  sha: string;
  subject: string;
  time: string;
}

export interface GitStatus {
  worktree: string;
  branch: string;
  upstream?: string;
  ahead: number;
  behind: number;
  scope: string;
  base?: string;
  merge_base?: string;
  commits?: GitCommit[];
  files: GitFileChange[];
  totals: { files: number; add: number; del: number };
}

/* The status keeps its ETag so a poll that changed nothing costs a 304. */
const etags = new Map<string, { etag: string; body: GitStatus }>();

export async function getGitStatus(worktree: string, scope: GitScope, device?: string): Promise<GitStatus> {
  const path = devicePath(device, "/v1/workbench/git/status?" + new URLSearchParams({ worktree, scope }).toString());
  const cached = etags.get(path);
  const res = await fetch(path, {
    credentials: "same-origin",
    headers: cached ? { "If-None-Match": cached.etag } : undefined,
  });
  if (res.status === 304 && cached) return cached.body;
  if (!res.ok) {
    /* Let the shared client build the ApiError from the envelope. */
    return request("GET", path);
  }
  const body = (await res.json()) as GitStatus;
  const etag = res.headers.get("ETag");
  if (etag) etags.set(path, { etag, body });
  return body;
}

export interface GitDiffLine {
  kind: "ctx" | "add" | "del";
  old?: number;
  new?: number;
  text: string;
  no_newline?: boolean;
}

export interface GitHunk {
  header: string;
  old_start: number;
  new_start: number;
  lines: GitDiffLine[];
}

export interface GitDiff {
  path: string;
  status: GitFileStatus;
  binary: boolean;
  truncated: boolean;
  hunks: GitHunk[];
}

export function getGitDiff(worktree: string, path: string, scope: GitScope, device?: string): Promise<GitDiff> {
  return request("GET", devicePath(device, "/v1/workbench/git/diff?" + new URLSearchParams({ worktree, path, scope }).toString()));
}

export interface GitTreeEntry {
  name: string;
  kind: "dir" | "file";
  status?: GitFileStatus;
  changed?: boolean;
  ignored: boolean;
  size?: number;
}

export function getGitTree(worktree: string, dir: string, device?: string): Promise<{ dir: string; truncated: boolean; entries: GitTreeEntry[] }> {
  return request("GET", devicePath(device, "/v1/workbench/git/tree?" + new URLSearchParams({ worktree, dir }).toString()));
}

export function searchGitFiles(worktree: string, q: string, device?: string): Promise<{ files: string[] }> {
  return request("GET", devicePath(device, "/v1/workbench/git/search?" + new URLSearchParams({ worktree, q }).toString()));
}

export interface GitTextFile {
  path: string;
  kind: "text";
  size: number;
  lines: number;
  language: string;
  text: string;
}

export type GitFileContent = GitTextFile | WorkbenchPreview;

/* A text file carries its text; every other kind is a spec 61 preview. */
export function isTextFile(f: GitFileContent): f is GitTextFile {
  return typeof (f as GitTextFile).text === "string";
}

export function getGitFile(worktree: string, path: string, device?: string): Promise<GitFileContent> {
  return request<GitFileContent>("GET", devicePath(device, "/v1/workbench/git/file?" + new URLSearchParams({ worktree, path }).toString())).then((f) => onDevice(f, device));
}

export interface GitWorktree {
  path: string;
  name: string;
  branch: string;
  head: string;
  head_time: string;
  main: boolean;
  locked: boolean;
  prunable: boolean;
  dirty: number;
  ahead: number;
  merged: boolean;
  agent: boolean;
  location: "main" | "container" | "sibling" | "other";
  color: string;
  error: string;
}

export interface GitWorktreeList {
  repo: string;
  base: string;
  root: string;
  worktrees: GitWorktree[];
}

export function listGitWorktrees(repo: string, device?: string): Promise<GitWorktreeList> {
  return request("GET", devicePath(device, "/v1/workbench/git/worktrees?" + new URLSearchParams({ repo }).toString()));
}

export function getCopyCandidates(repo: string, device?: string): Promise<{ files: { path: string; size: number; default: boolean }[] }> {
  return request("GET", devicePath(device, "/v1/workbench/git/worktrees/copy-candidates?" + new URLSearchParams({ repo }).toString()));
}

export function suggestWorktreePath(repo: string, branch: string, device?: string): Promise<{ path: string }> {
  return request("GET", devicePath(device, "/v1/workbench/git/worktrees/name?" + new URLSearchParams({ repo, branch }).toString()));
}

export interface CreateWorktreeInput {
  repo: string;
  branch: string;
  new_branch: boolean;
  base: string;
  fetch: boolean;
  path: string;
  copy: string[];
}

export function createGitWorktree(input: CreateWorktreeInput, device?: string): Promise<GitWorktree> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees"), input);
}

export interface RemoveWorktreeInput {
  path: string;
  force: boolean;
  confirm?: string;
  delete_branch: boolean;
}

export function removeGitWorktree(input: RemoveWorktreeInput, device?: string): Promise<{ removed: boolean; branch_deleted: boolean }> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees/remove"), input);
}

export interface WorktreeResult {
  path: string;
  result: "removed" | "moved" | "skipped" | "failed";
  reason?: string;
}

export function cleanupGitWorktrees(paths: string[], deleteBranch: boolean, deleteRemote: boolean, device?: string): Promise<{ results: WorktreeResult[] }> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees/cleanup"), { paths, delete_branch: deleteBranch, delete_remote: deleteRemote });
}

export function moveGitWorktrees(moves: { path: string; to: string }[], device?: string): Promise<{ results: WorktreeResult[] }> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees/move"), { moves });
}

export function pruneGitWorktrees(repo: string, device?: string): Promise<{ pruned: string[] }> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees/prune"), { repo });
}

export function lockGitWorktree(path: string, locked: boolean, device?: string): Promise<GitWorktree> {
  return request("POST", devicePath(device, "/v1/workbench/git/worktrees/lock"), { path, locked });
}

export interface GitSettings {
  base: string;
  worktree_root: string;
  warn_shared: boolean;
}

export function getGitSettings(repo: string, device?: string): Promise<GitSettings> {
  return request("GET", devicePath(device, "/v1/workbench/git/settings?" + new URLSearchParams({ repo }).toString()));
}

export function putGitSettings(repo: string, settings: Partial<GitSettings>, device?: string): Promise<GitSettings> {
  return request("PUT", devicePath(device, "/v1/workbench/git/settings?" + new URLSearchParams({ repo }).toString()), settings);
}

/* Spec 70: the repos of a root folder (REQ-WM-003). */
export interface GitRootRepo {
  name: string;
  display: string;
  worktree: string;
  branch?: string;
  short?: string;
  detached?: boolean;
  head?: string;
  color?: string;
  changed: number;
  additions: number;
  deletions: number;
  ahead: number;
  behind: number;
  error?: string;
  slow?: boolean;
  etag?: string;
}

export interface GitRootSummary {
  root: string;
  name: string;
  repos: GitRootRepo[];
  other: { name: string; kind: "dir" | "file" }[];
  changed_repos: number;
  changed_files: number;
}

const rootTags = new Map<string, { etag: string; body: GitRootSummary }>();

export async function getGitRoot(dir: string, device?: string): Promise<GitRootSummary> {
  const path = devicePath(device, "/v1/workbench/git/root?" + new URLSearchParams({ dir }).toString());
  const cached = rootTags.get(path);
  const res = await fetch(path, { credentials: "same-origin", headers: cached ? { "If-None-Match": cached.etag } : undefined });
  if (res.status === 304 && cached) return cached.body;
  if (!res.ok) return request("GET", path);
  const body = (await res.json()) as GitRootSummary;
  const etag = res.headers.get("ETag");
  if (etag) rootTags.set(path, { etag, body });
  return body;
}

/* REQ-WM-083: keeps the daemon's root watcher alive while the panel shows
   the root; renewed every 30 s by the caller. */
export function subscribeGitRoot(root: string, client: string, device?: string): Promise<void> {
  return request("PUT", devicePath(device, "/v1/workbench/git/root/subscribe"), { root, client });
}

export function unsubscribeGitRoot(root: string, client: string, device?: string): Promise<void> {
  return request("DELETE", devicePath(device, "/v1/workbench/git/root/subscribe"), { root, client });
}

/* REQ-WM-004, 005: folders and files outside any repo. */
export interface FolderEntry {
  name: string;
  kind: "dir" | "file";
  size?: number;
  modified?: string;
  repo?: boolean;
  short?: string;
  color?: string;
  changed?: number;
}

export function listFolder(dir: string, device?: string): Promise<{ dir: string; entries: FolderEntry[]; truncated: boolean }> {
  return request("GET", devicePath(device, "/v1/workbench/files/tree?" + new URLSearchParams({ dir }).toString()));
}

export function readPlainFile(path: string, device?: string): Promise<GitFileContent> {
  return request<GitFileContent>("GET", devicePath(device, "/v1/workbench/files/file?" + new URLSearchParams({ path }).toString())).then((f) => onDevice(f, device));
}

/* Instructions files may come back as a preview descriptor instead of text;
   follow raw_url for those. */
const MAX_TEXT_BYTES = 262144;

export async function readTextFile(path: string, device?: string): Promise<string> {
  const content = await readPlainFile(path, device);
  if (content.size > MAX_TEXT_BYTES) throw new Error("too large");
  if (isTextFile(content)) return content.text;
  const raw = (content as WorkbenchPreview).raw_url;
  if (raw) {
    const res = await fetch(raw, { credentials: "same-origin" });
    if (!res.ok) throw new Error("not text");
    return res.text();
  }
  throw new Error("not text");
}

/* git.root events reach the panel through this small hub: the page owns the
   one SSE connection and forwards them here. */
export interface GitRootEvent {
  root: string;
  etag: string;
  repos: Record<string, string>;
  /* The linked laptop the root is on; undefined for this one. */
  device?: string;
}
type RootListener = (ev: GitRootEvent) => void;
const rootListeners = new Set<RootListener>();

export function onGitRootEvent(fn: RootListener): () => void {
  rootListeners.add(fn);
  return () => rootListeners.delete(fn);
}

export function emitGitRootEvent(ev: GitRootEvent): void {
  rootListeners.forEach((fn) => fn(ev));
}
