import { useCallback, useRef, useState, type SetStateAction } from "react";

// Keep attachment drafts in memory only (text: composer.ts). Async callbacks (e.g. an upload
// that finishes after navigation) retain the setter for the record where the action originated.
export function useDraftById<T>(id: string | undefined, initial: T) {
  const empty = useRef(initial);
  const [drafts, setDrafts] = useState(() => new Map<string | undefined, T>());
  const update = useCallback(
    (action: SetStateAction<T>) => {
      setDrafts((prev) => {
        const current = prev.get(id) ?? empty.current;
        const value = typeof action === "function" ? (action as (v: T) => T)(current) : action;
        if (Object.is(current, value)) return prev;
        const next = new Map(prev);
        if (Object.is(value, empty.current)) next.delete(id);
        else next.set(id, value);
        return next;
      });
    },
    [id],
  );
  return [drafts.get(id) ?? empty.current, update] as const;
}
