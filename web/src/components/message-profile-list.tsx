// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The catalogue is usable with only profile read access. A missing Route
// presentation or a failed Route read must never make a used profile look unused.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { ChevronDownIcon, LockKeyholeIcon } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { useGetMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import type { MessageProfile, MessageProfileSummary, Team } from "../api/gen/model";
import {
  blockName,
  profileReadData,
  profileUnsupported,
  profileUsage,
  useMessageProfilesReady,
  useProfileCatalogue,
  useProfileTeams,
} from "../lib/message-profiles";
import { NoPermission, useCan } from "./app-shell";
import { ManagedByBadge } from "./managed-by";
import { MessageProfileForm } from "./message-profile-form";
import { MessageProfileImpact } from "./message-profile-impact";
import { Button } from "./ui/button";
import { MessageProfileReadError } from "./message-profile-read-error";
import { PageHeading } from "./organization-form";
import { Card, CardContent } from "./ui/card";

function ownerName(t: TFunction, profile: MessageProfileSummary, teams: readonly Team[]) {
  if (profile.system_key !== null) return t("messageProfiles.builtIn");
  if (profile.owning_team_id === null) return t("nav.organization");
  const team = teams.find((item) => item.id === profile.owning_team_id);
  return t("messageProfiles.team", { name: team?.name ?? profile.owning_team_id });
}

function ProfileContent({
  id,
  teams,
  onSaved,
}: {
  id: string;
  teams: readonly Team[];
  onSaved: (profile: MessageProfile | undefined) => void;
}) {
  const { t } = useTranslation();
  const writable = useCan("message-profiles:write");
  const [action, setAction] = useState<"transfer_profile" | "delete_profile">();
  const read = useGetMessageProfile(id, {
    query: { retry: false, enabled: (query) => !profileUnsupported(query.state.error) },
  });
  const profile = profileReadData(read);
  if (!profile) {
    return read.isError ? (
      <MessageProfileReadError read={read} />
    ) : (
      <p role="status">{t("common.loading")}</p>
    );
  }
  return (
    <div className="flex min-w-0 flex-col gap-4 border-t pt-4">
      {read.isError && <MessageProfileReadError read={read} />}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-medium">{t("messageProfiles.structure")}</h3>
        <div className="flex flex-wrap gap-2">
          <Link
            to="/message-profiles/$profileId"
            params={{ profileId: id }}
            className="self-center text-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:underline"
          >
            {t("profileEditor.openProfile")}
          </Link>
          <MessageProfileForm action={{ kind: "copy", profile }} teams={teams} onSaved={onSaved} />
          <MessageProfileForm
            action={{ kind: "rename", profile }}
            teams={teams}
            onSaved={onSaved}
          />
          {writable && profile.system_key === null && (
            <>
              <Button type="button" variant="outline" onClick={() => setAction("transfer_profile")}>
                {t("profileImpact.transfer")}
              </Button>
              <Button type="button" variant="outline" onClick={() => setAction("delete_profile")}>
                {t("profileImpact.delete")}
              </Button>
              {action && (
                <MessageProfileImpact
                  change={{ action, profile_id: id }}
                  owner={profile.owning_team_id}
                  close={() => setAction(undefined)}
                  onApplied={({ profile: updated }) => {
                    setAction(undefined);
                    onSaved(updated);
                  }}
                />
              )}
            </>
          )}
        </div>
      </div>
      <ol className="grid list-inside list-decimal gap-2 marker:text-muted-foreground sm:grid-cols-2 lg:grid-cols-3">
        {profile.document.blocks.map((block) => (
          <li key={block.id} className="rounded-md bg-muted/50 px-3 py-2 wrap-anywhere">
            {blockName(t, block)}
            {block.settings.enabled === false && (
              <span className="ml-2 text-xs text-muted-foreground">
                {t("messageProfiles.hidden")}
              </span>
            )}
          </li>
        ))}
      </ol>
      <details className="min-w-0">
        <summary className="w-fit cursor-pointer font-medium focus-visible:outline-ring">
          {t("messageProfiles.document")}
        </summary>
        <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-muted p-3 text-xs whitespace-pre-wrap wrap-anywhere">
          {JSON.stringify(profile.document, null, 2)}
        </pre>
      </details>
    </div>
  );
}

export function MessageProfileList() {
  const { t } = useTranslation();
  const ready = useMessageProfilesReady();
  const canRead = useCan("message-profiles:read");
  const canReadRoutes = useCan("routes:read");
  const canReadTeams = useCan("teams:read");
  const catalogue = useProfileCatalogue(ready === true && canRead);
  const data = profileReadData(catalogue);
  const loaded = ready === true && canRead && data !== undefined;
  const routes = useListRoutes(undefined, {
    query: { enabled: loaded && canReadRoutes, retry: false },
  });
  const teams = useProfileTeams(loaded && canReadTeams);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [saved, setSaved] = useState("");
  if (!canRead) return <NoPermission />;
  if (ready === undefined) return <p role="status">{t("common.loading")}</p>;
  if (!ready) return <p role="status">{t("messageProfiles.unavailable")}</p>;
  if (!data) {
    return catalogue.isError ? (
      <MessageProfileReadError read={catalogue} />
    ) : (
      <p role="status">{t("common.loading")}</p>
    );
  }
  const { items, default_message_profile_id: defaultId } = data;
  // The catalogue may already reflect a deletion or another rename even
  // when a separate Organization read prevented the dialog's onApplied.
  const savedProfile = saved && items.find((item) => item.id === expanded && item.name === saved);
  const owners = canReadTeams ? (profileReadData(teams)?.items ?? []) : [];
  const usage =
    canReadRoutes && routes.isSuccess ? profileUsage(routes.data.items, defaultId) : undefined;
  const onSaved = (profile: MessageProfile | undefined) => {
    setExpanded(profile?.id ?? null);
    setSaved(profile?.name ?? "");
  };
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <PageHeading
          title={t("organization.nav.messageProfiles")}
          hint={t("messageProfiles.intro")}
        />
        <MessageProfileForm action={{ kind: "create" }} teams={owners} onSaved={onSaved} />
      </div>
      {savedProfile && (
        <p role="status" className="text-sm wrap-anywhere">
          {t("messageProfiles.saved", { name: savedProfile.name })}
        </p>
      )}
      {catalogue.isError && <MessageProfileReadError read={catalogue} />}
      {canReadTeams && teams.isError && (
        <p role="alert" className="text-sm text-destructive">
          {t("messageProfiles.teamsUnavailable")}
        </p>
      )}
      <ul className="flex min-w-0 flex-col gap-3">
        {items.map((profile) => {
          const open = expanded === profile.id;
          const used = usage?.get(profile.id);
          const count = used === undefined ? 0 : used.explicit.length + used.inherited.length;
          const contentId = `content-${profile.id}`;
          return (
            <li key={profile.id} data-testid="message-profile">
              <Card>
                <CardContent className="flex min-w-0 flex-col gap-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <h2 className="min-w-0">
                      <button
                        type="button"
                        aria-expanded={open}
                        aria-controls={open ? contentId : undefined}
                        className="flex max-w-full items-center gap-2 rounded-md text-left text-base font-semibold wrap-anywhere hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                        onClick={() => {
                          setExpanded(open ? null : profile.id);
                          setSaved("");
                        }}
                      >
                        <ChevronDownIcon
                          aria-hidden="true"
                          className={open ? "size-4 shrink-0" : "size-4 shrink-0 -rotate-90"}
                        />
                        {profile.name}
                      </button>
                    </h2>
                    {profile.id === defaultId && (
                      <span className="rounded-full bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary">
                        {t("messageProfiles.default")}
                      </span>
                    )}
                    <ManagedByBadge tool={profile.managed_by} />
                  </div>
                  <div className="flex flex-wrap items-center gap-x-6 gap-y-1 break-words text-muted-foreground">
                    <span className="inline-flex min-w-0 items-center gap-1.5 wrap-anywhere">
                      {profile.system_key !== null && (
                        <LockKeyholeIcon className="size-3.5 shrink-0" aria-hidden="true" />
                      )}
                      {ownerName(t, profile, owners)}
                    </span>
                    {canReadRoutes && (
                      <span>
                        {routes.isPending
                          ? t("common.loading")
                          : usage === undefined
                            ? t("messageProfiles.usageUnavailable")
                            : t("messageProfiles.routes", { count })}
                      </span>
                    )}
                  </div>
                  {open && (
                    <div id={contentId} className="flex min-w-0 flex-col gap-3">
                      {used && (
                        <div className="flex flex-col gap-1 wrap-anywhere">
                          {used.explicit.length > 0 && (
                            <p>
                              {t("messageProfiles.explicit", { routes: used.explicit.join(", ") })}
                            </p>
                          )}
                          {used.inherited.length > 0 && (
                            <p>
                              {t("messageProfiles.inherited", {
                                routes: used.inherited.join(", "),
                              })}
                            </p>
                          )}
                        </div>
                      )}
                      <ProfileContent id={profile.id} teams={owners} onSaved={onSaved} />
                    </div>
                  )}
                </CardContent>
              </Card>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
