// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import {
  hashKey,
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryKey,
} from "@tanstack/react-query";
import { useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  analyzeMessageProfileChange,
  applyMessageProfileChange,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import type { MessageProfile, ProfileChange, ProfileImpact, Route } from "../api/gen/model";
import { isApiError } from "../lib/api";
import { type AppliedChange, readApplied } from "../lib/message-profile-impact";
import { ProfileOffline, useProfileCheck } from "../lib/message-profile-requests";
import {
  profileProblem,
  profileReadData,
  useMessageProfilesReady,
  useProfileCatalogue,
  useProfileTeams,
} from "../lib/message-profiles";
import { useCan } from "./app-shell";
import { ManagedByDeleteLine, ManagedByWarning } from "./managed-by";
import { identify, MessageProfileEffects, ProfileChoice } from "./message-profile-effects";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

interface Props {
  change: ProfileChange;
  // A form, block or comparison is bound to a saved base. A fresh analysis
  // cannot rebase the other edits in that form.
  etag?: string;
  activeKey?: QueryKey;
  owner?: string | null;
  route?: Route;
  compared?: { target: MessageProfile; parent: MessageProfile };
  disabled?: boolean;
  separate?: boolean;
  onApplied: (current: AppliedChange) => void;
  close: () => void;
}

function stillCompared(impact: ProfileImpact, compared: Props["compared"]) {
  if (!compared) return true;
  const { target, parent } = compared;
  return (
    impact.routes[0]?.before.effective_profile_id === parent.id &&
    [target, parent].every((p) =>
      impact.profiles.some((entry) => entry.id === p.id && entry.etag === p.etag),
    )
  );
}

export function MessageProfileImpact(props: Props) {
  const { t } = useTranslation();
  const [initial] = useState(props.change);
  const returnFocus = useRef(
    document.activeElement instanceof HTMLElement ? document.activeElement : null,
  );
  const [change, setChange] = useState(initial);
  const [attempt, setAttempt] = useState(0);
  const [conflict, setConflict] = useState(false);
  const [applied, setApplied] = useState<ProfileImpact>();
  const { action } = change;
  const id = useId();
  const client = useQueryClient();
  const ready = useMessageProfilesReady();
  const read = useCan("message-profiles:read");
  const write = useCan("message-profiles:write");
  const readTeams = useCan("teams:read");
  const readRoutes = useCan("routes:read");
  const writeRoutes = useCan("routes:write");
  const writeOrg = useCan("organization:write");
  const readOrg = useCan("organization:read");
  const routeAction = action === "change_route_owner" || action === "assign_route";
  const allowed =
    ready === true &&
    read &&
    (routeAction ? readRoutes && writeRoutes : action === "change_default" ? writeOrg : write);
  const catalogue = useProfileCatalogue(allowed);
  const data = allowed ? profileReadData(catalogue) : undefined;
  const teams = useProfileTeams(!!data && readTeams);
  const routes = useListRoutes(undefined, {
    query: { enabled: !!data && readRoutes, retry: false },
  });
  const owners = readTeams ? (profileReadData(teams)?.items ?? []) : [];
  const items = readRoutes ? (profileReadData(routes)?.items ?? []) : [];
  const transfer = action === "transfer_profile";
  const subject = data?.items.find((p) => p.id === change.profile_id);
  const assign = action === "assign_route";
  const choiceMissing =
    (transfer && change.owning_team_id === undefined) ||
    (assign && change.profile_id === undefined);
  const ownerMissing =
    transfer && !!change.owning_team_id && !owners.some((tm) => tm.id === change.owning_team_id);
  const selectable = !!data && !choiceMissing && !ownerMissing && !props.disabled;
  const analysis = useQuery({
    queryKey: ["profile-impact", id, attempt, change, allowed, readRoutes, writeRoutes, writeOrg],
    queryFn: ({ signal }) => analyzeMessageProfileChange(change, { signal }),
    enabled: selectable && !applied,
    gcTime: 0,
    retry: false,
    networkMode: "always",
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    refetchOnMount: false,
    placeholderData: keepPreviousData,
  });
  const result = selectable ? analysis.data : undefined;
  const denied =
    !!result &&
    ((result.routes.length > 0 && !readRoutes) ||
      (!writeRoutes &&
        result.routes.some((row) => row.effect !== "unchanged" && row.effect !== "follow")) ||
      (!writeOrg && result.new_default_profile_id !== result.default_profile_id));
  const wrongBase =
    !!result &&
    ((!!props.etag && props.etag !== result.etag) || !stillCompared(result, props.compared));
  const noChange =
    !!result &&
    ((assign && result.routes[0]?.effect === "unchanged") ||
      (transfer &&
        result.profiles.some(
          (p) => p.id === result.target_id && p.owning_team_id === p.new_owning_team_id,
        )) ||
      (action === "change_default" && result.default_profile_id === result.new_default_profile_id));
  const complete =
    !!result?.complete &&
    !!result.confirmation &&
    !result.applied &&
    result.action === action &&
    !denied &&
    !wrongBase &&
    !noChange &&
    !analysis.isPlaceholderData &&
    !analysis.isFetching &&
    !applied;
  const begin = useProfileCheck(complete && hashKey([change, result?.confirmation]));
  const primary = (): ProfileChange =>
    transfer
      ? { ...initial, owning_team_id: change.owning_team_id }
      : assign
        ? { ...initial, profile_id: change.profile_id }
        : initial;
  const review = () => {
    // Preserve selected replacements on a conflict. Only a rejected proposal
    // (for example, a now-compatible Route) needs to rebuild its choices.
    if (isApiError(analysis.error) && analysis.error.status === 422) setChange(primary());
    setAttempt((n) => n + 1);
    void catalogue.refetch();
    if (readRoutes) void routes.refetch();
    if (readTeams) void teams.refetch();
  };
  const refresh = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: (saved: ProfileImpact) => readApplied(client, saved, readOrg, props.activeKey),
    onSuccess: props.onApplied,
  });
  const save = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: ({ signal, confirmed }: { signal: AbortSignal; confirmed: ProfileImpact }) => {
      signal.throwIfAborted();
      return applyMessageProfileChange(
        { change, confirmation: confirmed.confirmation },
        { headers: { "If-Match": confirmed.etag } },
      );
    },
    onSuccess: (saved) => {
      setApplied(saved);
      refresh.mutate(saved);
    },
    onError: (error) => {
      if (isApiError(error) && (error.status === 409 || error.status === 412)) {
        setConflict(true);
        review();
      }
    },
  });
  const pending = save.isPending || refresh.isPending;
  const update = (next: ProfileChange) => {
    if (pending || applied) return;
    save.reset();
    setConflict(false);
    setAttempt((n) => n + 1);
    setChange(next);
  };
  const title = {
    change_default: t("profileImpact.changeDefault"),
    assign_route: t("profileImpact.assign"),
    change_route_owner: t("profileImpact.changeOwner"),
    transfer_profile: t("profileImpact.transfer"),
    delete_profile: t("profileImpact.delete"),
    delete_block: t("profileImpact.deleteBlock"),
  }[action];
  const error =
    analysis.error ?? (!conflict ? save.error : null) ?? (!data ? catalogue.error : null);
  const blocked = !allowed || denied;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) props.close();
      }}
    >
      <DialogContent
        finalFocus={returnFocus}
        className="grid max-h-[90dvh] grid-rows-[auto_minmax(0,1fr)_auto] wrap-anywhere sm:max-w-2xl"
        closeLabel={pending ? undefined : t("common.close")}
      >
        <DialogHeader className="min-w-0 pr-6">
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {props.separate ? t("profileImpact.separate") : t("profileImpact.hint")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid min-w-0 gap-3 overflow-y-auto p-1" data-testid="impact-scroll">
          {applied ? (
            <p role="status">
              {refresh.isError ? t("profileImpact.readFailed") : t("profileImpact.applied")}
            </p>
          ) : blocked ? (
            <p role="alert">{t("profileImpact.denied")}</p>
          ) : (
            <>
              {conflict && (
                <p role="alert" className="font-medium text-destructive">
                  {t("profileImpact.again")}
                </p>
              )}
              {(wrongBase || props.disabled) && <p role="alert">{t("profileImpact.changed")}</p>}
              {data && (
                <fieldset className="grid min-w-0 gap-3" disabled={pending}>
                  {action === "delete_profile" ? (
                    <ManagedByDeleteLine tool={subject?.managed_by} />
                  ) : (
                    !routeAction && (
                      <ManagedByWarning object="messageProfile" tool={subject?.managed_by} />
                    )
                  )}
                  {transfer && change.profile_id && (
                    <>
                      <p>{identify(data.items, change.profile_id)}</p>
                      <label className="grid min-w-0 gap-1 font-medium">
                        {t("profileImpact.newOwner")}
                        <NativeSelect
                          className="w-full min-w-0"
                          aria-label={t("profileImpact.newOwner")}
                          value={
                            change.owning_team_id === null
                              ? "organization"
                              : (change.owning_team_id ?? "")
                          }
                          onChange={(e) =>
                            update({
                              ...initial,
                              owning_team_id:
                                e.target.value === "organization" ? null : e.target.value,
                            })
                          }
                        >
                          <NativeSelectOption value="" disabled>
                            {t("profileImpact.select")}
                          </NativeSelectOption>
                          {props.owner !== null && (
                            <NativeSelectOption value="organization">
                              {t("nav.organization")}
                            </NativeSelectOption>
                          )}
                          {ownerMissing && (
                            <NativeSelectOption value={change.owning_team_id ?? ""} disabled>
                              {t("profileImpact.missing")}
                            </NativeSelectOption>
                          )}
                          {owners
                            .filter((tm) => tm.id !== props.owner)
                            .map((tm) => (
                              <NativeSelectOption value={tm.id} key={tm.id}>
                                {tm.name}
                              </NativeSelectOption>
                            ))}
                        </NativeSelect>
                      </label>
                      {(!readTeams || teams.isError) && (
                        <p role="alert">{t("messageProfiles.teamsUnavailable")}</p>
                      )}
                    </>
                  )}
                  {assign && props.route && !props.compared && (
                    <>
                      <p>{props.route.name}</p>
                      <ProfileChoice
                        label={t("profileImpact.choice")}
                        items={data.items}
                        owner={props.route.owning_team?.id ?? null}
                        inherit
                        value={change.profile_id}
                        onSelect={(value) =>
                          update({ ...initial, profile_id: value === "inherit" ? null : value })
                        }
                      />
                    </>
                  )}
                  {action === "change_route_owner" && (
                    <p>
                      {t("profileImpact.newOwner")} ·{" "}
                      {change.owning_team_id
                        ? identify(owners, change.owning_team_id)
                        : t("teams.owner.none")}
                    </p>
                  )}
                  {noChange && !analysis.isFetching && (
                    <p role="status">{t("profileImpact.same")}</p>
                  )}
                  {result && (
                    <MessageProfileEffects
                      analysis={result}
                      change={change}
                      profiles={data.items}
                      teams={owners}
                      routes={items}
                      update={update}
                    />
                  )}
                </fieldset>
              )}
              {((!data && catalogue.isPending) || analysis.isFetching) && (
                <p role="status">{t("common.loading")}</p>
              )}
              {error && (
                <div className="grid min-w-0 gap-2">
                  <p role="alert" className="text-destructive">
                    {error instanceof ProfileOffline
                      ? t("profileEditor.offline")
                      : profileProblem(t, error)}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => {
                      save.reset();
                      review();
                    }}
                  >
                    {t("profileImpact.review")}
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={pending} onClick={props.close}>
            {applied ? t("common.close") : t("common.cancel")}
          </Button>
          {applied ? (
            refresh.isError &&
            allowed && (
              <Button type="button" onClick={() => refresh.mutate(applied)}>
                {t("common.reload")}
              </Button>
            )
          ) : (
            <Button
              type="button"
              disabled={!complete || pending || !!error}
              onClick={() => {
                if (complete && result) {
                  save.mutate({ signal: begin(), confirmed: result });
                }
              }}
            >
              {t("profileImpact.confirm")}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
