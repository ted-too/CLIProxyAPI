import { useSyncExternalStore } from "react";

/** What the hub says about itself on every answer. */
type HubInfo = { version: string; commit: string; built: string; reachable: boolean | null };

let current: HubInfo = { version: "", commit: "", built: "", reachable: null };
const listeners = new Set<() => void>();

function set(next: HubInfo) {
  if (
    next.version === current.version &&
    next.commit === current.commit &&
    next.built === current.built &&
    next.reachable === current.reachable
  ) {
    return;
  }
  current = next;
  for (const listener of listeners) listener();
}

/** Records the version headers of an answer from the hub. */
export function noteAnswer(headers: Headers) {
  set({
    version: headers.get("X-CPA-VERSION") ?? current.version,
    commit: headers.get("X-CPA-COMMIT") ?? current.commit,
    built: headers.get("X-CPA-BUILD-DATE") ?? current.built,
    reachable: true,
  });
}

/** Records that the hub did not answer at all. */
export function noteUnreachable() {
  set({ ...current, reachable: false });
}

export function useHubInfo(): HubInfo {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => current,
    () => current,
  );
}
