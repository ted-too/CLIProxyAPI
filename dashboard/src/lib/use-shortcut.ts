import { useEffect, useRef } from "react";

/** Whether this is a Mac, where the shortcut key is Command and is written ⌘. */
const IS_MAC = /Mac|iPhone|iPad/.test(globalThis.navigator?.platform ?? "");

/** How a Ctrl-or-Command shortcut is written for the person at this machine: "⌘B" or "Ctrl+B". */
export function shortcutLabel(key: string): string {
  return IS_MAC ? `⌘${key.toUpperCase()}` : `Ctrl+${key.toUpperCase()}`;
}

/**
 * Runs an action on Ctrl or Command plus a letter, wherever focus is. It
 * stands aside while a dialog is open, and for the same letter with Shift or
 * Alt, which belong to the browser.
 */
export function useShortcut(key: string, action: () => void) {
  const latest = useRef(action);
  useEffect(() => {
    latest.current = action;
  });
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return;
      if (event.key.toLowerCase() !== key.toLowerCase() || event.repeat) return;
      if (document.querySelector("dialog[open]")) return;
      // Ctrl+B is the browser's own in some browsers (bookmarks in Firefox).
      event.preventDefault();
      latest.current();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [key]);
}
