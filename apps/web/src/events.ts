import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { active, type Run, type RunEvent } from "./model";

export const emptyLog = { seq: 0, stdout: "", stderr: "" };
export function advance(log: typeof emptyLog, event: RunEvent) {
  if (event.seq <= log.seq) return log;
  if (event.seq !== log.seq + 1) throw new Error("事件序号不连续");
  const next = { ...log, seq: event.seq };
  if (event.type === "stderr" || event.type === "stdout")
    next[event.type] += event.data;
  return next;
}

// Mount once per run. Only advance the reconnect cursor after contiguous events.
// GET /runs/{id} is authoritative even when the event transport is offline.
export function useEvents(run: Run) {
  const client = useQueryClient();
  const current = useRef(emptyLog);
  const [log, setLog] = useState(emptyLog);
  const [retries, setRetries] = useState(0);
  const subscribe = active(run.status) || log.seq < run.lastSeq;
  const { id, workspaceId } = run;
  useEffect(() => {
    if (!subscribe) return;
    let source: EventSource;
    let retryTimer: number;
    let request: number | undefined;
    let attempts = 0;
    let disposed = false;
    function connect() {
      source = new EventSource(
        `/api/runs/${encodeURIComponent(id)}/events?after=${current.current.seq}`,
      );
      const reconnect = () => {
        source.close();
        if (disposed) return;
        setRetries(++attempts);
        retryTimer = window.setTimeout(
          connect,
          Math.min(attempts * 1200, 10000),
        );
      };
      source.onerror = reconnect;
      source.onopen = () => {
        if (!disposed && attempts < 3) setRetries(0);
      };
      source.onmessage = (message) => {
        if (disposed) return;
        let event: RunEvent;
        try {
          event = JSON.parse(message.data) as RunEvent;
          const next = advance(current.current, event);
          if (next === current.current) return;
          current.current = next;
        } catch {
          reconnect();
          return;
        }
        attempts = 0;
        setRetries(0);
        if (request === undefined) {
          request = requestAnimationFrame(() => {
            request = undefined;
            setLog(current.current);
          });
        }
        if (event.type === "status") {
          client.invalidateQueries({ queryKey: ["run", id] });
          client.invalidateQueries({ queryKey: ["history", workspaceId] });
        }
      };
    }
    connect();
    return () => {
      disposed = true;
      source.close();
      clearTimeout(retryTimer);
      if (request !== undefined) cancelAnimationFrame(request);
    };
  }, [id, workspaceId, subscribe, client]);
  return {
    ...log,
    reconnecting: subscribe && retries > 0,
    missing: subscribe && retries >= 3 && log.seq < run.lastSeq,
  };
}
