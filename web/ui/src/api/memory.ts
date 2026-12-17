import { request } from "./client";

export interface AboutYouMemory {
  content: string;
  characters: number;
  limit: number;
  version: string;
  legacy_delimiters: boolean;
}

export interface AgentMemorySummary {
  name: string;
  display_name: string;
  memory_count: number;
  characters: number;
  limit: number;
}

export interface MemoryBackupInfo {
  name: string;
  size: number;
  created_at: number;
}

export interface MemoryOverviewResponse {
  about_you: AboutYouMemory;
  agents: AgentMemorySummary[];
  backups: MemoryBackupInfo[];
}

export interface SaveAboutYouResponse {
  version: string;
  characters: number;
  limit: number;
}

export interface AgentMemoryEntry {
  id: number;
  content: string;
}

export interface AgentMemoryDetailResponse {
  name: string;
  display_name: string;
  version: string;
  characters: number;
  limit: number;
  entries: AgentMemoryEntry[];
}

export interface PromoteMemoryResponse {
  about_version: string;
  about_content: string;
  about_characters: number;
  agent_version: string;
  agent_entries: AgentMemoryEntry[];
  agent_characters: number;
  already_in_about: boolean;
}

export type ReviewCategory =
  | "global_profile"
  | "operational_instruction"
  | "agent_specific"
  | "scheduled_task"
  | "temporary"
  | "sensitive"
  | "ambiguous";

export type ReviewAction = "keep" | "move" | "remove" | "review";

export interface ReviewItem {
  id: string;
  text: string;
  section?: string;
  category: ReviewCategory;
  proposed_action: ReviewAction;
  reason: string;
  sensitive: boolean;
}

export interface ReviewDecision {
  id: string;
  action: ReviewAction;
  target_agent?: string;
}

export interface MemoryReviewResponse {
  version: string;
  items: ReviewItem[];
  legacy_delimiters: boolean;
  characters_before: number;
  estimated_tokens_before: number;
  summary: Partial<Record<ReviewCategory, number>>;
  backups: MemoryBackupInfo[];
}

export interface CleanupPreviewResponse {
  version: string;
  about_you_after: string;
  characters_before: number;
  characters_after: number;
  estimated_tokens_before: number;
  estimated_tokens_after: number;
  kept: number;
  moved: Record<string, string[]>;
  removed: number;
  errors?: string[];
}

export interface ApplyCleanupResponse {
  version: string;
  backup: string;
  kept: number;
  moved: number;
  removed: number;
  characters_before: number;
  characters_after: number;
}

export interface RestoreBackupResponse {
  version: string;
  backup: string;
}

export function getMemoryOverview(): Promise<MemoryOverviewResponse> {
  return request<MemoryOverviewResponse>("GET", "/v1/memory");
}

export function saveAboutYou(
  content: string,
  expectedVersion: string
): Promise<SaveAboutYouResponse> {
  return request<SaveAboutYouResponse>("PUT", "/v1/memory/about", {
    content,
    expected_version: expectedVersion,
  });
}

export function getAgentMemory(
  name: string
): Promise<AgentMemoryDetailResponse> {
  return request<AgentMemoryDetailResponse>(
    "GET",
    "/v1/memory/agents/" + encodeURIComponent(name)
  );
}

export function saveAgentMemory(
  name: string,
  entries: string[],
  expectedVersion: string
): Promise<AgentMemoryDetailResponse> {
  return request<AgentMemoryDetailResponse>(
    "PUT",
    "/v1/memory/agents/" + encodeURIComponent(name),
    { entries, expected_version: expectedVersion }
  );
}

export function promoteAgentMemory(params: {
  agent: string;
  entry_id: number;
  expected_agent_version: string;
  expected_about_version: string;
  remove_from_agent: boolean;
}): Promise<PromoteMemoryResponse> {
  return request<PromoteMemoryResponse>("POST", "/v1/memory/promote", params);
}

export function getMemoryReview(): Promise<MemoryReviewResponse> {
  return request<MemoryReviewResponse>("GET", "/v1/memory/review");
}

export function previewMemoryCleanup(
  decisions: ReviewDecision[]
): Promise<CleanupPreviewResponse> {
  return request<CleanupPreviewResponse>("POST", "/v1/memory/review/preview", {
    decisions,
  });
}

export function applyMemoryCleanup(
  expectedVersion: string,
  confirm: boolean,
  decisions: ReviewDecision[]
): Promise<ApplyCleanupResponse> {
  return request<ApplyCleanupResponse>("POST", "/v1/memory/review/apply", {
    expected_version: expectedVersion,
    confirm,
    decisions,
  });
}

export function restoreMemoryBackup(
  backup: string,
  expectedVersion: string
): Promise<RestoreBackupResponse> {
  return request<RestoreBackupResponse>("POST", "/v1/memory/review/restore", {
    backup,
    expected_version: expectedVersion,
  });
}
