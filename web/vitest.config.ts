// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Component tests in Vitest browser mode: real Chromium through Playwright (ADR-0009). Screenshots of failures go
// under bin/, which git ignores; that directory is outside the root that the Vite server may write to, so it is
// allowed explicitly. So is the PRD's reference.md, whose table of banners, warnings and notices the tests of the
// notices read through readFile, so that a notice's text and its row cannot drift apart.

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { playwright } from "@vitest/browser-playwright";
import { defineConfig } from "vitest/config";

const attachmentsDir = "../bin/vitest-attachments";
const reference = "../design/prd/l1/reference.md";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: { fs: { allow: [attachmentsDir, reference] } },
  test: {
    include: ["src/**/*.test.{ts,tsx}"],
    attachmentsDir,
    browser: {
      enabled: true,
      headless: true,
      provider: playwright(),
      instances: [{ browser: "chromium" }],
    },
  },
});
