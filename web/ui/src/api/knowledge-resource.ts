import { useEffect, useState } from "react";
import { ApiError, errorMessage, request } from "./client";

export interface KnowledgeResource<T> {
  data?: T;
  error?: string;
  status?: number;
}

export function resourceFailure(failure: unknown): { error: string; status?: number } {
  return {
    error: errorMessage(failure),
    status: failure instanceof ApiError ? failure.status : undefined,
  };
}

// Changing the project, search or note hides stale results immediately. A new
// version loads the same path again; an empty path loads nothing.
export function useKnowledgeResource<T>(path: string, delay = 0, version = 0): KnowledgeResource<T> {
  const key = version + " " + path;
  const [result, setResult] = useState<KnowledgeResource<T> & { key: string }>();
  useEffect(() => {
    if (!path) return undefined;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(() => {
      request<T>("GET", "/v1/knowledge/" + path, undefined, { signal })
        .then((data) => {
          if (!signal.aborted) setResult({ key, data });
        })
        .catch((failure) => {
          if (!signal.aborted) setResult({ key, ...resourceFailure(failure) });
        });
    }, delay);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [key, path, delay]);
  return result?.key === key ? result : {};
}
