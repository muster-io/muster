// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { test as base } from "@playwright/test";

import type { Me, MeUpdate } from "../src/api/gen/model";
import { type Api, signInAdmin } from "./support";

type SignInAdmin = (admin: Api, language?: "en" | "ru") => Promise<void>;

// Extra active Admins would invalidate the last-Admin check in the OIDC suite.
// Use the spec's API session for cleanup even if the browser sign-in fails.
export const test = base.extend<{ signInAdmin: SignInAdmin }>({
  signInAdmin: async ({ page, locale }, use) => {
    let restore: (() => Promise<unknown>) | undefined;
    try {
      await use(async (admin, language = "en") => {
        const { user } = await admin.call<Me>("GET", "/api/v1/me");
        if ((user.language ?? locale?.split("-")[0]) !== language) {
          const saved: MeUpdate = { name: user.name, language: user.language ?? null };
          restore ??= () => admin.call("PUT", "/api/v1/me", saved);
          await admin.call("PUT", "/api/v1/me", { name: user.name, language });
        }
        await signInAdmin(page);
      });
    } finally {
      await restore?.();
    }
  },
});
