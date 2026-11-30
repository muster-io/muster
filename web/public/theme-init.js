// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Applies the theme before the first paint (C-39.FR-3): index.html loads this classic script in <head>, before the
// bundle, so that a page never shows a frame in the other theme. It reads the copy of the last theme the browser
// applied, "light" or "dark", and anything else, an absent copy or a storage that throws included, follows the
// system. web/src/lib/theme.ts writes the copy under the same key and takes over once the bundle runs.
(function () {
  var theme = null;
  try {
    theme = window.localStorage.getItem("muster-theme");
  } catch {
    theme = null;
  }
  if (theme !== "light" && theme !== "dark") {
    theme = window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }
  document.documentElement.setAttribute("data-theme", theme);
})();
