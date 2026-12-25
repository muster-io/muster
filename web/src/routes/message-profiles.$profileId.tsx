// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { createFileRoute } from "@tanstack/react-router";

import { MessageProfileEditor } from "../components/message-profile-editor";
import { OrganizationLayout } from "../components/organization-nav";

export const Route = createFileRoute("/message-profiles/$profileId")({
  staticData: { shell: true },
  component: ProfilePage,
});

function ProfilePage() {
  const { profileId } = Route.useParams();
  return (
    <OrganizationLayout>
      <MessageProfileEditor profileId={profileId} />
    </OrganizationLayout>
  );
}
