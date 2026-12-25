import { request } from "./client";
import { devicePath } from "./devices";

/* Question answer calls of API-ASK-005 and the question SSE event of
   API-ASK-004. */

export interface QuestionOption {
  label: string;
  description?: string;
}

export interface QuestionPrompt {
  question: string;
  header: string;
  multi_select: boolean;
  options: QuestionOption[];
}

export interface BlockAction {
  id: string;
  label: string;
  style?: "primary" | "danger" | "secondary" | "quiet";
  hold_to_confirm?: boolean;
}

export interface QuickReply {
  id: string;
  label: string;
  value?: string;
}

export interface FormField {
  id: string;
  label: string;
  type: "text" | "textarea" | "select" | "checkbox" | "number";
  required?: boolean;
  placeholder?: string;
  options?: string[];
  default?: string;
}

export interface QuestionBlock {
  kind: "confirm" | "quick_replies" | "form";
  title?: string;
  body?: string;
  risk?: string;
  destructive?: boolean;
  actions?: BlockAction[];
  quick_replies?: QuickReply[];
  fields?: FormField[];
  /* Outside content as plain text: labelled values, then a text. */
  rows?: { label: string; value: string }[];
  text?: string;
  source?: string;
}

export type QuestionBlockState = "pending" | "answered" | "expired" | "closed";

export interface QuestionEvent {
  request_id: string;
  questions: QuestionPrompt[];
  block?: QuestionBlock;
  state?: QuestionBlockState;
  expires_at: number;
  /* Optional on the wire: the SSE event carries request_id, questions, and
     expires_at; the session log adds call_id (and a turn id). */
  call_id?: string;
  turn_id?: string;
}

/* The request omits keys it does not set (the Go struct reads the zero value),
   so selected and skipped are optional here. */
export interface QuestionAnswerEntry {
  question: number;
  selected?: number[];
  other?: string | null;
  skipped?: boolean;
}

export interface QuestionAnswerRequest {
  answers?: QuestionAnswerEntry[];
  skip_all?: boolean;
  action_id?: string;
  values?: Record<string, string>;
}

export interface QuestionAnswerResponse {
  outcome: string;
}

function questionPath(requestId: string, device?: string): string {
  return devicePath(device, "/v1/questions/" + encodeURIComponent(requestId));
}

export function answerQuestion(
  requestId: string,
  body: QuestionAnswerRequest,
  device?: string
): Promise<QuestionAnswerResponse> {
  return request<QuestionAnswerResponse>("POST", questionPath(requestId, device), body);
}

export function skipAllQuestions(
  requestId: string,
  device?: string
): Promise<QuestionAnswerResponse> {
  return request<QuestionAnswerResponse>("POST", questionPath(requestId, device), {
    skip_all: true,
  });
}
