// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { hashKey, useMutation, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useController, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";

import {
  createMessageProfile,
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
  getMessageProfile,
  useGetMessageProfile,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import {
  getGetRouteQueryKey,
  getListRoutesQueryKey,
  updateRoute,
} from "../api/gen/endpoints/routes/routes";
import type { MessageProfile, MessageProfileList, Route } from "../api/gen/model";
import { CreateMessageProfileBody } from "../api/gen/zod/message-profiles/message-profiles.zod";
import { ApiError, isApiError, isStale } from "../lib/api";
import { checkParents, ProfileOffline, useProfileCheck } from "../lib/message-profile-requests";
import {
  assignedProfile,
  editorDraft,
  routeOrderInput,
  type Sample,
} from "../lib/message-profile-state";
import {
  needsLinkRules,
  profileReadData,
  profileUnsupported,
  useProfileCatalogue,
} from "../lib/message-profiles";
import {
  type Slot,
  carriesTemplate,
  hasDifferences,
  routeTransferInput,
  slots,
  supportsLocal,
  transferDraft,
} from "../lib/message-template-transfer";
import { useCan } from "./app-shell";
import { ProfileIssues } from "./message-profile-preview";
import { MessageTemplateComparison } from "./message-template-comparison";
import { MessageProfileImpact } from "./message-profile-impact";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "./ui/dialog";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

interface TransferProps {
  profile: MessageProfile;
  route: Route;
  observed: { route?: Route; profile: MessageProfile; defaultId: string };
  sample: Sample;
  destinationPicker?: ReactNode;
  onDestinationChanged: () => void;
  disabled: boolean;
  onChanged: (route: Route) => void;
}

type Mode = "copy" | "local" | "existing" | "assigned";
type Action = "create" | "assign" | "override" | "disable";
type Progress = { profile: MessageProfile; route?: Route; done?: boolean };

// Mount the action inside the successful comparison. A new version, sample
// or failed preview disposes of the dialog and its confirmation together.
function AssignmentReview({
  route,
  target,
  parent,
  disabled,
  onAssigned,
}: {
  route: Route;
  target: MessageProfile;
  parent: MessageProfile;
  disabled: boolean;
  onAssigned: (fresh: Route) => void;
}) {
  const { t } = useTranslation();
  const [review, setReview] = useState(false);
  return (
    <>
      <Button type="button" variant="outline" disabled={disabled} onClick={() => setReview(true)}>
        {t("profileImpact.review")}
      </Button>
      {review && (
        <MessageProfileImpact
          change={{ action: "assign_route", route_id: route.id, profile_id: target.id }}
          etag={route.etag}
          compared={{ target, parent }}
          disabled={disabled}
          close={() => setReview(false)}
          onApplied={({ route: fresh }) => {
            setReview(false);
            if (fresh) onAssigned(fresh);
          }}
        />
      )}
    </>
  );
}

export function MessageTemplateTransfer(props: TransferProps) {
  const { t } = useTranslation();
  const available = slots.filter((slot) => !!props.route.policy.templates[slot]);
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [changed, setChanged] = useState<Route>();
  const first = available[0];
  if (!first) return null;
  const close = () => {
    if (pending) return;
    setOpen(false);
    if (changed) props.onChanged(changed);
  };
  return (
    <Dialog open={open} onOpenChange={(next) => (next ? setOpen(true) : close())}>
      <DialogTrigger render={<Button variant="outline" type="button" disabled={props.disabled} />}>
        {t("templateTransfer.title")}
      </DialogTrigger>
      <DialogContent
        closeLabel={pending ? undefined : t("common.close")}
        className="max-h-[90dvh] overflow-y-auto sm:max-w-3xl"
      >
        <DialogHeader className="pr-6">
          <DialogTitle>{t("templateTransfer.title")}</DialogTitle>
          <DialogDescription className="wrap-anywhere">
            {t("templateTransfer.hint", { route: props.route.name })}
          </DialogDescription>
        </DialogHeader>
        {open && (
          <Transfer
            {...props}
            first={first}
            close={close}
            pending={pending}
            setPending={setPending}
            onChanged={setChanged}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function Transfer({
  profile,
  route,
  observed,
  sample,
  destinationPicker,
  onDestinationChanged,
  first,
  disabled,
  close,
  pending,
  setPending,
  onChanged,
}: TransferProps & {
  first: Slot;
  pending: boolean;
  setPending: (pending: boolean) => void;
  close: () => void;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const [slot, setSlot] = useState(first);
  const [mode, setMode] = useState<Mode>("copy");
  const [choice, setChoice] = useState("");
  const [progress, setProgress] = useState<Progress>();
  const { control } = useForm({ defaultValues: { name: "" } });
  const { field } = useController({ control, name: "name" });
  const name = field.value.trim();
  const canReadRules = useCan("link-rules:read");
  const template = route.policy.templates[slot] ?? "";
  const stored = editorDraft(profile, route);
  const possible =
    (profile.system_key === null || supportsLocal(profile, route, slot)) &&
    carriesTemplate(stored, slot, template);
  const [candidate, setCandidate] = useState(() =>
    transferDraft(profile, route, first, template, false),
  );
  const catalogue = useProfileCatalogue(mode === "existing");
  // Continue observing the saved target after creation or assignment, when
  // the enclosing editor may still be reading the original profile.
  const existing = useGetMessageProfile(progress?.profile.id ?? choice, {
    query: {
      enabled: (q) =>
        !progress?.done &&
        (!!progress || (mode === "existing" && !!choice)) &&
        !profileUnsupported(q.state.error),
      retry: false,
    },
  });
  const saved = mode === "existing" ? profileReadData(existing) : undefined;
  const target = progress?.profile ?? saved ?? profile;
  const current = progress?.route ?? route;
  const assigned = !!progress?.route || mode === "assigned";
  const action: Action = assigned
    ? "disable"
    : progress || mode === "existing"
      ? "assign"
      : mode === "local"
        ? "override"
        : "create";
  const draft = assigned
    ? editorDraft(target, current)
    : action === "assign"
      ? editorDraft(target)
      : candidate;
  const valid = action !== "assign" || ((!!saved || !!progress) && target.system_key === null);
  const matches =
    valid && current.policy.templates[slot] === template && carriesTemplate(draft, slot, template);
  const allowed = canReadRules || !needsLinkRules(target.document);
  // Our first PUT makes the enclosing editor stale. Allow that exact Route
  // revision while the original read catches up, but no other parent change.
  const parent = assigned ? target : profile;
  const changed = progress?.route
    ? (observed.route?.etag !== route.etag && observed.route?.etag !== current.etag) ||
      assignedProfile(current, observed.defaultId) !== parent.id ||
      (parent.id === profile.id &&
        (observed.profile.id !== parent.id || observed.profile.etag !== parent.etag))
    : disabled;
  const stale = changed || (!!progress && profileReadData(existing)?.etag !== target.etag);
  const begin = useProfileCheck(
    !stale && allowed && matches && hashKey([target.id, target.etag, current.etag, slot, sample]),
  );
  const mutation = useMutation({
    networkMode: "always",
    retry: false,
    mutationFn: async (signal: AbortSignal): Promise<Progress> => {
      await checkParents({ profile: parent, route: current }, signal);
      if (action === "assign") {
        const latest = await getMessageProfile(target.id, { signal });
        if (latest.etag !== target.etag) throw new ApiError(412, {}, undefined);
      }
      signal.throwIfAborted();
      // A query can update before React has committed its next render.
      for (const expected of parent === target ? [target] : [parent, target]) {
        const cached = client.getQueryState<MessageProfile>(
          getGetMessageProfileQueryKey(expected.id),
        );
        if (cached && profileReadData(cached)?.etag !== expected.etag)
          throw new ApiError(412, {}, undefined);
      }
      const list = client.getQueryData<MessageProfileList>([
        ...getListMessageProfilesQueryKey(),
        "all",
      ]);
      if (list && assignedProfile(current, list.default_message_profile_id) !== parent.id)
        throw new ApiError(412, {}, undefined);
      if (action === "create") {
        const created = await createMessageProfile({
          name,
          document: draft.document,
          owning_team_id: profile.owning_team_id,
        });
        return { profile: created };
      }
      const input =
        action === "disable"
          ? routeTransferInput(current, { disable: slot })
          : action === "assign"
            ? routeTransferInput(current, { assign: target.id })
            : routeOrderInput(current, draft.local, draft.channels);
      const updated = await updateRoute(current.id, input, {
        headers: { "If-Match": current.etag },
      });
      return {
        profile: target,
        route: updated,
        done: action === "disable" && updated.policy.templates[slot] === null,
      };
    },
    onSuccess: (next) => {
      setProgress(next);
      if (next.route) {
        onChanged(next.route);
        void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
        void client.invalidateQueries({ queryKey: getGetRouteQueryKey(next.route.id) });
      } else {
        client.setQueryData(getGetMessageProfileQueryKey(next.profile.id), next.profile);
        void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
      }
    },
    onSettled: () => setPending(false),
  });
  const select = (nextSlot: Slot, nextMode: Mode) => {
    mutation.reset();
    setSlot(nextSlot);
    setMode(nextMode);
    setChoice("");
    setCandidate(
      transferDraft(
        profile,
        route,
        nextSlot,
        route.policy.templates[nextSlot] ?? "",
        nextMode === "local",
      ),
    );
  };
  const frozen = pending || !!progress;
  const labels = {
    root_message: t("routes.message.rootMessage"),
    line: t("routes.message.line"),
    ack_timeout_notice: t("routes.message.ackTimeoutNotice"),
  };
  const actions = {
    create: t("templateTransfer.save"),
    override: t("templateTransfer.saveLocal"),
    assign: t("templateTransfer.assign", { name: target.name }),
    disable: t("templateTransfer.disable", { slot: labels[slot] }),
  };
  const check = mutation.variables;
  const error =
    check?.aborted && !(check.reason instanceof ProfileOffline) ? undefined : mutation.error;
  const conflict = isStale(error) || stale;
  // The comparison's signal expires on a version change. A completed
  // assignment refusal still requires review for the refreshed comparison.
  const held = isApiError(mutation.error) && mutation.error.code === "profile_impact_required";
  const canSubmit =
    !pending &&
    !conflict &&
    !held &&
    !profileUnsupported(error) &&
    (action !== "create" ||
      (!!name && CreateMessageProfileBody.shape.name.safeParse(name).success));
  return (
    <div className="grid min-w-0 gap-3 wrap-anywhere">
      <fieldset className="grid min-w-0 gap-2" disabled={frozen}>
        <Label htmlFor="transfer-slot">{t("templateTransfer.slot")}</Label>
        <NativeSelect
          className="w-full min-w-0"
          id="transfer-slot"
          value={slot}
          onChange={(event) => {
            const next = slots.find((key) => key === event.target.value);
            if (next) select(next, "copy");
          }}
        >
          {slots
            .filter((key) => !!route.policy.templates[key])
            .map((key) => (
              <NativeSelectOption key={key} value={key}>
                {labels[key]}
              </NativeSelectOption>
            ))}
        </NativeSelect>
        <details>
          <summary className="cursor-pointer">{t("templateTransfer.source")}</summary>
          <pre className="mt-1 max-h-40 overflow-auto text-xs wrap-anywhere whitespace-pre-wrap">
            {template}
          </pre>
        </details>
        <Label htmlFor="transfer-target">{t("templateTransfer.target")}</Label>
        <NativeSelect
          className="w-full min-w-0"
          id="transfer-target"
          value={mode}
          onChange={(event) => {
            const next = event.target.value;
            if (next === "copy" || next === "local" || next === "existing" || next === "assigned")
              select(slot, next);
          }}
        >
          <NativeSelectOption value="copy">{t("templateTransfer.independent")}</NativeSelectOption>
          {supportsLocal(profile, route, slot) && (
            <NativeSelectOption value="local">{t("templateTransfer.local")}</NativeSelectOption>
          )}
          <NativeSelectOption value="existing">{t("templateTransfer.existing")}</NativeSelectOption>
          {possible && (
            <NativeSelectOption value="assigned">{t("templateTransfer.resume")}</NativeSelectOption>
          )}
        </NativeSelect>
        {mode === "existing" && (
          <>
            <Label htmlFor="transfer-existing">{t("profileEditor.profile")}</Label>
            <NativeSelect
              id="transfer-existing"
              className="w-full min-w-0"
              value={choice}
              onChange={(event) => {
                mutation.reset();
                setChoice(event.target.value);
              }}
            >
              <NativeSelectOption value="">{t("templateTransfer.choose")}</NativeSelectOption>
              {profileReadData(catalogue)
                ?.items.filter(
                  (item) =>
                    item.system_key === null &&
                    item.id !== profile.id &&
                    (item.owning_team_id === null || item.owning_team_id === route.owning_team?.id),
                )
                .map((item) => (
                  <NativeSelectOption key={item.id} value={item.id}>
                    {item.name}
                  </NativeSelectOption>
                ))}
            </NativeSelect>
            {catalogue.error && <ProfileIssues error={catalogue.error} />}
            {choice && existing.error && <ProfileIssues error={existing.error} />}
          </>
        )}
        {mode === "copy" && (
          <>
            <Label htmlFor="transfer-name">{t("messageProfiles.name")}</Label>
            <Input id="transfer-name" {...field} />
          </>
        )}
      </fieldset>
      {slot === "root_message" && (
        <p className="text-xs text-muted-foreground">{t("templateTransfer.frame")}</p>
      )}
      {slot === "line" && (
        <p className="text-xs text-muted-foreground">{t("templateTransfer.line")}</p>
      )}
      {mode !== "local" && !assigned && hasDifferences(route) && (
        <p className="text-sm">{t("templateTransfer.impact")}</p>
      )}
      {progress && (
        <p role="status">
          {progress.done
            ? t("templateTransfer.done", { slot: labels[slot], name: target.name })
            : progress.route
              ? t("templateTransfer.assigned", { name: target.name })
              : t("templateTransfer.created", { name: target.name })}
        </p>
      )}
      {!progress?.done && (
        <>
          {conflict && (
            <p role="alert" className="text-destructive">
              {t("templateTransfer.changed")}
            </p>
          )}
          {held && (
            <p role="alert" className="text-destructive">
              {t("templateTransfer.held")}
            </p>
          )}
          {error && !conflict && !held && <ProfileIssues error={error} />}
          {destinationPicker ? (
            destinationPicker
          ) : !allowed ? (
            <p role="alert">{t("blockOptions.rulesDenied")}</p>
          ) : !matches ? (
            (mode !== "existing" || !!saved) && <p role="alert">{t("templateTransfer.mismatch")}</p>
          ) : (
            <MessageTemplateComparison
              profile={target}
              route={current}
              sample={sample}
              draft={draft}
              slot={slot}
              onDestinationChanged={onDestinationChanged}
            >
              {held && action === "assign" && (
                <AssignmentReview
                  key={hashKey([
                    current.id,
                    current.etag,
                    parent.id,
                    parent.etag,
                    target.id,
                    target.etag,
                    sample,
                    slot,
                  ])}
                  route={current}
                  parent={parent}
                  target={target}
                  disabled={stale || pending}
                  onAssigned={(fresh) => {
                    mutation.reset();
                    setProgress({ profile: target, route: fresh });
                    onChanged(fresh);
                  }}
                />
              )}
              {action === "disable" && (
                <p className="text-xs text-muted-foreground">
                  {t("templateTransfer.warning", { route: current.name })}
                </p>
              )}
              <Button
                type="button"
                className="h-auto max-w-full whitespace-normal"
                disabled={!canSubmit}
                onClick={() => {
                  setPending(true);
                  mutation.mutate(begin());
                }}
              >
                {actions[action]}
              </Button>
            </MessageTemplateComparison>
          )}
        </>
      )}
      <Button type="button" variant="outline" disabled={pending} onClick={close}>
        {progress ? t("common.close") : t("common.cancel")}
      </Button>
    </div>
  );
}
