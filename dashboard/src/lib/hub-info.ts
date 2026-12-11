import { useSyncExternalStore } from "react";

/** What the hub says about itself on every answer. */
type HubInfo = {
  version: string;
  commit: string;
  built: string;
  /** The machine the hub runs on, such as "edge-1"; empty until the hub has said. */
  host: string;
  reachable: boolean | null;
};

// The machine's name is remembered, so the page does not open under a
// placeholder and then change.
const HOST_KEY = "hub.host.v1";

function rememberedHost(): string {
  try {
    return localStorage.getItem(HOST_KEY) ?? "";
  } catch {
    return "";
  }
}

let current: HubInfo = {
  version: "",
  commit: "",
  built: "",
  host: rememberedHost(),
  reachable: null,
};
const listeners = new Set<() => void>();

function set(next: HubInfo) {
  if (
    next.version === current.version &&
    next.commit === current.commit &&
    next.built === current.built &&
    next.host === current.host &&
    next.reachable === current.reachable
  ) {
    return;
  }
  if (next.host !== current.host) {
    try {
      localStorage.setItem(HOST_KEY, next.host);
    } catch {
      // Private browsing: the name is asked for again next time.
    }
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
    host: headers.get("X-CPA-HOSTNAME") ?? current.host,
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
