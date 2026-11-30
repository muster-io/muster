// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The theme of the web UI (C-39): System, Light or Dark, set on the document as data-theme="light" or "dark", which
// styles.css follows. The browser keeps a copy of the last theme applied in localStorage, which public/theme-init.js
// reads before the first paint; the profile's theme wins once it is read. The copy holds the theme only, "light" or
// "dark", and is absent for System; it is a convenience, so a storage that refuses it leaves the system's theme.

import { useSyncExternalStore } from "react";

import type { Theme } from "../api/gen/model";

/** The key of the copy in localStorage; public/theme-init.js reads the same key. */
export const THEME_COPY_KEY = "muster-theme";

const DARK_QUERY = "(prefers-color-scheme: dark)";

export type AppliedTheme = "light" | "dark";

/** The theme of the copy: light or dark as stored, System for anything else or a storage that throws. */
export function readCopy(): Theme {
  try {
    const copy = window.localStorage.getItem(THEME_COPY_KEY);
    return copy === "light" || copy === "dark" ? copy : "system";
  } catch {
    return "system";
  }
}

/** Keeps theme as the copy: light or dark stored, System removing it. A storage that throws keeps nothing. */
export function writeCopy(theme: Theme): void {
  try {
    if (theme === "system") {
      window.localStorage.removeItem(THEME_COPY_KEY);
    } else {
      window.localStorage.setItem(THEME_COPY_KEY, theme);
    }
  } catch {
    // The copy is a convenience: without it a page load follows the system until the profile is read.
  }
}

/** The theme shown for a choice: System follows the system's dark preference, Light and Dark ignore it. */
export function resolve(theme: Theme, systemDark: boolean): AppliedTheme {
  if (theme === "system") {
    return systemDark ? "dark" : "light";
  }
  return theme;
}

function darkQuery(): MediaQueryList {
  return window.matchMedia(DARK_QUERY);
}

/** Whether the system prefers the dark theme now. */
export function systemPrefersDark(): boolean {
  return darkQuery().matches;
}

/** The choice applied last; System re-applies when the system's preference changes. */
let current: Theme = "system";

/** Sets the theme on the document at once. */
export function applyTheme(theme: Theme): void {
  current = theme;
  document.documentElement.dataset.theme = resolve(theme, systemPrefersDark());
}

function reapplySystem(): void {
  if (current === "system") {
    applyTheme("system");
  }
}

/** Follows a change of the system's preference while the page is open, for System; returns the unsubscribe. */
export function followSystem(): () => void {
  const query = darkQuery();
  query.addEventListener("change", reapplySystem);
  return () => query.removeEventListener("change", reapplySystem);
}

function subscribeSystem(onChange: () => void): () => void {
  const query = darkQuery();
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
}

/** Whether the system prefers the dark theme, following its changes. */
export function useSystemDark(): boolean {
  return useSyncExternalStore(subscribeSystem, systemPrefersDark);
}
