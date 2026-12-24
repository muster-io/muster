// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A copy pins its source version when the dialog opens. A rename changes just
// the name, retaining ownership, the document and any management mark.

import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CopyIcon, PencilIcon, PlusIcon } from "lucide-react";
import { useId, useRef, useState } from "react";
import { useController, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import {
  createMessageProfile,
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
  updateMessageProfile,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import type { MessageProfile, Team } from "../api/gen/model";
import { CreateMessageProfileBody } from "../api/gen/zod/message-profiles/message-profiles.zod";
import { applyFieldErrors, fieldErrorText, isApiError, isStale } from "../lib/api";
import { blankProfile, needsLinkRules, profileProblem } from "../lib/message-profiles";
import { useCan } from "./app-shell";
import { ManagedByWarning } from "./managed-by";
import { Field } from "./organization-form";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "./ui/dialog";
import { Input } from "./ui/input";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

type Action = { kind: "create" } | { kind: "copy" | "rename"; profile: MessageProfile };
interface Props {
  action: Action;
  teams: readonly Team[];
  onSaved: (profile: MessageProfile) => void;
}

const fields = CreateMessageProfileBody.shape;
const schema = z.object({
  name: fields.name.trim().min(1, "required"),
  owning_team_id: fields.owning_team_id.or(z.literal("")),
});
type Values = z.infer<typeof schema>;

export function MessageProfileForm({ action, teams, onSaved }: Props) {
  const { t } = useTranslation();
  const [editing, setEditing] = useState<Action | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const canRead = useCan("message-profiles:read");
  const canWrite = useCan("message-profiles:write");
  const canReadRules = useCan("link-rules:read");
  const save = useProfileSave((profile) => {
    setEditing(null);
    onSaved(profile);
  });
  const current = editing ?? action;
  if (
    !canRead ||
    !canWrite ||
    (current.kind === "rename" && current.profile.system_key !== null) ||
    (current.kind !== "create" && !canReadRules && needsLinkRules(current.profile.document))
  )
    return null;
  return (
    <Dialog
      open={editing !== null}
      onOpenChange={(open) => {
        if (save.isPending) return;
        save.reset();
        setEditing(open ? action : null);
      }}
    >
      <DialogTrigger
        render={<Button ref={trigger} variant={action.kind === "create" ? "default" : "outline"} />}
      >
        {action.kind === "create" ? (
          <>
            <PlusIcon aria-hidden="true" />
            {t("messageProfiles.create")}
          </>
        ) : action.kind === "copy" ? (
          <>
            <CopyIcon aria-hidden="true" />
            {t("messageProfiles.copy")}
          </>
        ) : (
          <>
            <PencilIcon aria-hidden="true" />
            {t("messageProfiles.rename")}
          </>
        )}
      </DialogTrigger>
      <DialogContent
        closeLabel={save.isPending ? undefined : t("common.close")}
        finalFocus={trigger}
        className="max-h-[90dvh] overflow-y-auto"
      >
        {editing !== null && <EditName action={editing} teams={teams} save={save} />}
      </DialogContent>
    </Dialog>
  );
}

function useProfileSave(onSaved: Props["onSaved"]) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ action, name, owning_team_id }: Values & { action: Action }) => {
      if (action.kind === "rename") {
        return updateMessageProfile(
          action.profile.id,
          { name },
          { headers: { "If-Match": action.profile.etag } },
        );
      }
      return createMessageProfile({
        name,
        ...(owning_team_id ? { owning_team_id } : {}),
        ...(action.kind === "copy"
          ? { source_id: action.profile.id, source_etag: action.profile.etag }
          : { document: blankProfile() }),
      });
    },
    retry: false,
    onSuccess: async (profile) => {
      // A reopened row can still have a read of the old ETag in flight.
      const queryKey = getGetMessageProfileQueryKey(profile.id);
      await client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, profile);
      void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
      onSaved(profile);
    },
  });
}

function EditName({
  action,
  teams,
  save,
}: Pick<Props, "action" | "teams"> & { save: ReturnType<typeof useProfileSave> }) {
  const { t } = useTranslation();
  const id = useId();
  const canReadTeams = useCan("teams:read");
  const form = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: {
      name: action.kind === "rename" ? action.profile.name : "",
      owning_team_id: "",
    },
  });
  const { errors } = form.formState;
  // A native select falls back to its first option when the selected Team
  // disappears. Keep the draft and require an explicit replacement instead.
  const owner = useController({ control: form.control, name: "owning_team_id" });
  const selected = owner.field.value;
  const available = canReadTeams ? teams : [];
  const ownerMissing = !!selected && !available.some((team) => team.id === selected);
  const showOwner = owner.fieldState.isTouched || canReadTeams || ownerMissing;
  const onError = (error: unknown) => {
    if (isApiError(error) && error.code === "name_taken") {
      form.setError("name", { message: "name_taken" }, { shouldFocus: true });
    } else if (isApiError(error) && error.errors?.length) {
      applyFieldErrors(error, form.setError, ["name", "owning_team_id"], (code) => code);
    }
  };
  const blocked =
    ownerMissing ||
    save.isPending ||
    isStale(save.error) ||
    (isApiError(save.error) &&
      (save.error.status === 501 || save.error.code === "profile_impact_required"));
  return (
    <>
      <DialogHeader className="min-w-0 pr-7">
        <DialogTitle className="wrap-anywhere">
          {action.kind === "create"
            ? t("messageProfiles.create")
            : action.kind === "copy"
              ? t("messageProfiles.copyTitle", { name: action.profile.name })
              : t("messageProfiles.renameTitle", { name: action.profile.name })}
        </DialogTitle>
        {action.kind !== "rename" && (
          <DialogDescription>
            {action.kind === "copy"
              ? t("messageProfiles.copyHint")
              : t("messageProfiles.blankHint")}
          </DialogDescription>
        )}
      </DialogHeader>
      {action.kind === "rename" && (
        <ManagedByWarning object="messageProfile" tool={action.profile.managed_by} />
      )}
      <form
        noValidate
        className="flex min-w-0 flex-col gap-4"
        onSubmit={form.handleSubmit((values) => {
          if (!blocked && values.owning_team_id === selected) {
            save.mutate({ action, ...values }, { onError });
          }
        })}
      >
        <Field
          id={id}
          label={t("messageProfiles.name")}
          error={
            errors.name
              ? errors.name.message === "name_taken"
                ? t("messageProfiles.nameTaken")
                : fieldErrorText(t, errors.name.message ?? "")
              : undefined
          }
        >
          {(control) => (
            <Input
              {...control}
              {...form.register("name")}
              autoComplete="off"
              disabled={save.isPending}
            />
          )}
        </Field>
        {action.kind !== "rename" && showOwner && (
          <Field
            id={`${id}-owner`}
            label={t("messageProfiles.owner")}
            hint={t("messageProfiles.ownerHint")}
            error={
              ownerMissing
                ? t("messageProfiles.ownerRequired")
                : errors.owning_team_id
                  ? fieldErrorText(t, errors.owning_team_id.message ?? "")
                  : undefined
            }
          >
            {(control) => (
              <NativeSelect
                {...control}
                {...owner.field}
                value={ownerMissing ? "unavailable" : (selected ?? "")}
                className="w-full"
                disabled={save.isPending}
              >
                {ownerMissing && (
                  <NativeSelectOption value="unavailable" disabled>
                    {t("messageProfiles.ownerUnavailable")}
                  </NativeSelectOption>
                )}
                <NativeSelectOption value="">{t("nav.organization")}</NativeSelectOption>
                {available.map((team) => (
                  <NativeSelectOption key={team.id} value={team.id}>
                    {team.name}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            )}
          </Field>
        )}
        {save.isError && !errors.name && !errors.owning_team_id && (
          <p role="alert" className="text-destructive">
            {isStale(save.error) ? t("messageProfiles.changed") : profileProblem(t, save.error)}
          </p>
        )}
        <DialogFooter>
          <DialogClose
            disabled={save.isPending}
            render={<Button type="button" variant="outline" />}
          >
            {t("common.cancel")}
          </DialogClose>
          <Button type="submit" disabled={blocked}>
            {t("common.save")}
          </Button>
        </DialogFooter>
      </form>
    </>
  );
}
