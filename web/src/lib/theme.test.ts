// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The theme in a real browser: the copy in localStorage, System resolved by the media query and followed while the page
// is open, a storage that throws, and public/theme-init.js, which reads the same copy before the bundle runs.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { commands } from "vitest/browser";

import {
  THEME_COPY_KEY,
  applyTheme,
  followSystem,
  readCopy,
  resolve,
  systemPrefersDark,
  writeCopy,
} from "./theme";

/** A media query whose match the test sets and whose change it announces, in place of the browser's. */
class FakeQuery extends EventTarget {
  matches = false;
  readonly media = "(prefers-color-scheme: dark)";
  set(dark: boolean) {
    this.matches = dark;
    this.dispatchEvent(new Event("change"));
  }
}

let query: FakeQuery;

beforeEach(() => {
  window.localStorage.removeItem(THEME_COPY_KEY);
  delete document.documentElement.dataset.theme;
  query = new FakeQuery();
  vi.spyOn(window, "matchMedia").mockImplementation((media) => {
    expect(media).toBe("(prefers-color-scheme: dark)");
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the theme reads matches and the change event only
    return query as unknown as MediaQueryList;
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.removeItem(THEME_COPY_KEY);
  delete document.documentElement.dataset.theme;
});

/** The script's source; the path is relative to the root of the SPA. */
function initScript(): Promise<string> {
  return commands.readFile("public/theme-init.js");
}

/** Runs public/theme-init.js as index.html does: a classic script, before any module. */
async function runInitScript(): Promise<void> {
  const source = await initScript();
  const script = document.createElement("script");
  script.textContent = source;
  document.head.append(script);
  script.remove();
}

describe("the copy", () => {
  test("keeps light and dark, and System removes it", () => {
    expect(readCopy()).toBe("system");
    writeCopy("dark");
    expect(window.localStorage.getItem(THEME_COPY_KEY)).toBe("dark");
    expect(readCopy()).toBe("dark");
    writeCopy("light");
    expect(readCopy()).toBe("light");
    writeCopy("system");
    expect(window.localStorage.getItem(THEME_COPY_KEY)).toBeNull();
    expect(readCopy()).toBe("system");
  });

  test("holds the theme only: anything else reads as System", () => {
    window.localStorage.setItem(THEME_COPY_KEY, "sepia");
    expect(readCopy()).toBe("system");
    window.localStorage.setItem(THEME_COPY_KEY, '{"theme":"dark"}');
    expect(readCopy()).toBe("system");
  });

  test("a storage that throws reads as System and keeps nothing, without an error", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    expect(readCopy()).toBe("system");
    expect(() => writeCopy("dark")).not.toThrow();
    expect(() => writeCopy("system")).not.toThrow();
  });
});

describe("resolving and applying", () => {
  test.each([
    ["system", false, "light"],
    ["system", true, "dark"],
    ["light", false, "light"],
    ["light", true, "light"],
    ["dark", false, "dark"],
    ["dark", true, "dark"],
  ] as const)("%s with a dark system %s is %s", (theme, dark, shown) => {
    expect(resolve(theme, dark)).toBe(shown);
  });

  test("applyTheme sets the document's theme, System from the media query", () => {
    applyTheme("dark");
    expect(document.documentElement.dataset.theme).toBe("dark");
    applyTheme("light");
    expect(document.documentElement.dataset.theme).toBe("light");
    applyTheme("system");
    expect(document.documentElement.dataset.theme).toBe("light");
    query.set(true);
    expect(systemPrefersDark()).toBe(true);
    applyTheme("system");
    expect(document.documentElement.dataset.theme).toBe("dark");
  });

  test("System follows a change of the system while the page is open; Light and Dark ignore it", () => {
    const stop = followSystem();
    applyTheme("system");
    expect(document.documentElement.dataset.theme).toBe("light");
    query.set(true);
    expect(document.documentElement.dataset.theme).toBe("dark");
    query.set(false);
    expect(document.documentElement.dataset.theme).toBe("light");

    applyTheme("dark");
    query.set(true);
    query.set(false);
    expect(document.documentElement.dataset.theme).toBe("dark");
    applyTheme("light");
    query.set(true);
    expect(document.documentElement.dataset.theme).toBe("light");

    stop();
    applyTheme("system");
    expect(document.documentElement.dataset.theme).toBe("dark");
    query.set(false);
    // Unsubscribed: nothing re-applies.
    expect(document.documentElement.dataset.theme).toBe("dark");
  });
});

describe("public/theme-init.js", () => {
  test("reads the copy under the key of theme.ts", async () => {
    const source = await initScript();
    expect([...source.matchAll(/localStorage\.getItem\("([^"]+)"\)/g)].map((m) => m[1])).toEqual([
      THEME_COPY_KEY,
    ]);
  });

  test("applies the copy, and follows the system without one", async () => {
    writeCopy("dark");
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("dark");

    writeCopy("light");
    query.matches = true;
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("light");

    writeCopy("system");
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("dark");
    query.matches = false;
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("light");

    window.localStorage.setItem(THEME_COPY_KEY, "sepia");
    query.matches = true;
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("dark");
  });

  test("follows the system when the storage throws", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    query.matches = true;
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("dark");
    query.matches = false;
    await runInitScript();
    expect(document.documentElement.dataset.theme).toBe("light");
  });
});
