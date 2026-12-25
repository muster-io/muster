// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { getGetMeQueryKey } from "../api/gen/endpoints/profile/profile";
import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import { opsRoute } from "../test/fixtures/message-profiles";
import { PETR, seedSession } from "../test/fixtures/schedules";
import { RouteProfileLink } from "./route-policy-message";

function Entry() {
  return (
    <div data-testid="entry">
      <RouteProfileLink routeId={opsRoute.id} />
    </div>
  );
}

const both: Permission[] = ["message-profiles:read", "routes:read"];

test.each([
  { permissions: both, ready: true, shown: true },
  { permissions: both, ready: false, shown: false },
  { permissions: both, ready: undefined, shown: false },
  { permissions: both.slice(0, 1), ready: true, shown: false },
  { permissions: both.slice(1), ready: true, shown: false },
])("Route link with $permissions and ready=$ready", async ({ permissions, ready, shown }) => {
  await i18n.changeLanguage("en");
  const client = new QueryClient();
  seedSession(client, PETR, "admin", permissions);
  client.setQueryData(getGetMeQueryKey(), { message_profiles_ready: ready });
  const router = createRouter({
    routeTree: createRootRoute({ component: Entry }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("entry")).toBeInTheDocument();
  const link = page.getByRole("link", { name: "Open Message profile for this Route" });
  if (shown) {
    await expect
      .element(link)
      .toHaveAttribute("href", "/routes/" + opsRoute.id + "/message-layout?profile=true");
  } else {
    await expect.element(link).not.toBeInTheDocument();
  }
});
