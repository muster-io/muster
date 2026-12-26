// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useState } from "react";
import { useTranslation } from "react-i18next";

import { useGetMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import { useGetRoute } from "../api/gen/endpoints/routes/routes";
import type { Destination } from "../api/gen/model";
import { useSession } from "../lib/api";
import { editorDraft, rootDraft } from "../lib/message-profile-state";
import {
  needsLinkRules,
  profileReadData,
  referencesRules,
  useMessageProfilesReady,
  useProfileCatalogue,
} from "../lib/message-profiles";
import { useCan } from "./app-shell";
import {
  MessagePreviewControls,
  PreviewMode,
  useInteractivePreview,
  usePreviewFields,
} from "./message-preview-controls";
import { MessageProfilePreview, ProfileIssues } from "./message-profile-preview";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

interface Props {
  destination: Exclude<Destination, { type: "webhook" }>;
  dirty: boolean;
  readError?: unknown;
}

// The existing Destination test requires separate permission. Its input
// and requests must never change as a side effect of this preview.
export function DestinationProfilePreview(props: Props) {
  const session = useSession();
  const ready = useMessageProfilesReady();
  const profiles = useCan("message-profiles:read");
  const routes = useCan("routes:read");
  const destinations = useCan("destinations:read");
  const preview = useCan("templates:preview");
  if (!ready || !profiles || !routes || !destinations || !preview) return null;
  // Keep only transient failures mounted. A refusal or removal, like a
  // different actor or target, ends this private editing context.
  if (!profileReadData({ data: props.destination, error: props.readError })) return null;
  return <ChooseRoute key={[session?.user.id, props.destination.id].join("/")} {...props} />;
}

function ChooseRoute({ destination, dirty, readError }: Props) {
  const { t } = useTranslation();
  const [routeId, setRouteId] = useState("");
  const [effective, setEffective] = useState(true);
  const [selected, setSelected] = useState("");
  const form = usePreviewFields(true);
  const links = useCan("link-rules:read");
  // A Destination can belong to more than one Route. Do not guess a
  // presentation, even if there is only one reference today.
  const id = destination.routes.some((r) => r.id === routeId) ? routeId : "";
  const read = useGetRoute(id, { query: { enabled: !!id && !readError, retry: false } });
  // A Route change refreshes getRoute independently of the Destination's
  // cached references. Gate the parent reads and preview on the current link.
  const current = !readError && id && read.isSuccess && !read.isFetching ? read.data : undefined;
  const route = current?.destinations.some(
    (d) => d.id === destination.id && d.type === destination.type,
  )
    ? current
    : undefined;
  const assignment = route?.message_profile;
  const inherited = !!assignment && !assignment.profile_id;
  const catalogue = useProfileCatalogue(inherited);
  const profileId =
    assignment?.profile_id ??
    (inherited && catalogue.isSuccess && !catalogue.isFetching
      ? catalogue.data.default_message_profile_id
      : "");
  const parent = useGetMessageProfile(profileId, { query: { enabled: !!profileId, retry: false } });
  const profile = profileId && parent.isSuccess && !parent.isFetching ? parent.data : undefined;
  const denied =
    !links &&
    !!profile &&
    (needsLinkRules(profile.document) ||
      (effective &&
        (referencesRules(assignment?.route_override ?? {}) ||
          Object.values(assignment?.route_channels ?? {}).some(referencesRules))));
  const root =
    route && profile
      ? rootDraft(
          profile,
          editorDraft(profile, route),
          {
            channel: destination.type,
            language: route.policy.language,
            groupId: "",
            destinationId: destination.id,
            destinationEtag: destination.etag,
          },
          effective ? route : undefined,
        )
      : { channel: destination.type };
  const model = useInteractivePreview(form, root, !!profile && !denied);
  const error =
    readError || read.error || (inherited && catalogue.error) || (profileId && parent.error);

  return (
    <section
      className="grid min-w-0 gap-3 rounded-lg border bg-card p-4 text-sm wrap-anywhere"
      data-testid="destination-profile-preview"
    >
      <h2 className="font-semibold">{t("messagePreview.destination")}</h2>
      {dirty && <p role="status">{t("messagePreview.saved")}</p>}
      {destination.routes.length ? (
        <div className="grid min-w-0 gap-1">
          <Label htmlFor="destination-preview-route">{t("profileEditor.context")}</Label>
          <NativeSelect
            id="destination-preview-route"
            className="w-full min-w-0"
            value={id}
            onChange={(event) => setRouteId(event.target.value)}
          >
            <NativeSelectOption value="">{t("messagePreview.chooseRoute")}</NativeSelectOption>
            {destination.routes.map((r) => (
              <NativeSelectOption key={r.id} value={r.id}>
                {r.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
      ) : (
        <p>{t("messagePreview.noRoutes")}</p>
      )}
      {id &&
        (error ? (
          <ProfileIssues error={error} />
        ) : current && !route ? (
          <p role="alert">{t("messagePreview.detached")}</p>
        ) : route && !assignment ? (
          <p role="status">{t("messageProfiles.unavailable")}</p>
        ) : route && profile ? (
          <>
            <p className="font-medium">{profile.name}</p>
            <PreviewMode route={route} effective={effective} onChange={setEffective} />
            {denied ? (
              <p role="status">{t("profileEditor.denied")}</p>
            ) : (
              <>
                <MessagePreviewControls model={model} />
                {!model.available ? null : model.error ? (
                  <ProfileIssues error={model.error} />
                ) : model.result ? (
                  <MessageProfilePreview
                    result={model.result}
                    expanded={model.expanded}
                    onExpand={model.setExpanded}
                    selected={selected}
                    onSelect={setSelected}
                  />
                ) : (
                  <p role="status">{t("common.loading")}</p>
                )}
              </>
            )}
          </>
        ) : (
          <p role="status">{t("common.loading")}</p>
        ))}
    </section>
  );
}
