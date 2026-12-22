import { useEffect, useState } from "react";
import { errorMessage, request } from "./client";

// Changing the project, search or note hides stale results immediately.
export function useKnowledgeResource<T>(path: string, delay = 0, pending?: (data: T) => boolean): { data?: T; error?: string } {
  const [result, setResult] = useState<{ path: string; data?: T; error?: string }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer = window.setTimeout(fetchResource, delay);
    function fetchResource() {
      request<T>("GET", "/v1/knowledge/" + path, undefined, { signal })
        .then((data) => {
          if (signal.aborted) return;
          setResult({ path, data });
          if (pending?.(data)) timer = window.setTimeout(fetchResource, 5000);
        })
        .catch((e) => { if (!signal.aborted) setResult({ path, error: errorMessage(e) }); });
    }
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [path, delay, pending]);
  return result?.path === path ? result : {};
}
