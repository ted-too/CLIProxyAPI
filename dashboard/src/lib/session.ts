import { useSyncExternalStore } from "react";

// What the browser remembers: the management key and a few display choices.
type Session = {
  key: string;
  showEmails: boolean;
  theme: "dark" | "light";
  /** Whether the sidebar shows its labels. Remembered, so it stays as left across pages and visits. */
  sidebarOpen: boolean;
};

const STORAGE_KEY = "hub.session.v1";
const DEFAULTS: Session = { key: "", showEmails: false, theme: "dark", sidebarOpen: false };

function read(): Session {
  try {
    const raw = globalThis.localStorage?.getItem(STORAGE_KEY);
    if (!raw) return DEFAULTS;
    return { ...DEFAULTS, ...(JSON.parse(raw) as Partial<Session>) };
  } catch {
    return DEFAULTS;
  }
}

let current = read();
const listeners = new Set<() => void>();

export function getSession(): Session {
  return current;
}

export function updateSession(patch: Partial<Session>) {
  current = { ...current, ...patch };
  try {
    globalThis.localStorage?.setItem(STORAGE_KEY, JSON.stringify(current));
  } catch {
    // Private windows may refuse storage; the session then lasts until reload.
  }
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useSession(): Session {
  return useSyncExternalStore(subscribe, getSession, getSession);
}
