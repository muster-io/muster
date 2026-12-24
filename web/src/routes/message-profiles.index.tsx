// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { createFileRoute } from "@tanstack/react-router";

import { MessageProfileList } from "../components/message-profile-list";
import { OrganizationLayout } from "../components/organization-nav";

export const Route = createFileRoute("/message-profiles/")({
  staticData: { shell: true },
  component: CataloguePage,
});

function CataloguePage() {
  return (
    <OrganizationLayout>
      <MessageProfileList />
    </OrganizationLayout>
  );
}
