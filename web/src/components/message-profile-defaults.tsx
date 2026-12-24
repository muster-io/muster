// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Organization → Alert handling saves these values with its other fields and
// the same ETag. Old pages and unchanged fields omit the presentation settings.

import { Link } from "@tanstack/react-router";
import { Controller, useFormContext, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";

import type { MessageProfileSummary, Organization } from "../api/gen/model";
import { UpdateOrganizationBody } from "../api/gen/zod/organization/organization.zod";
import { NetworkListEditor } from "./network-list-editor";
import { Field, errorText } from "./organization-form";
import { Card, CardContent } from "./ui/card";
import { Input } from "./ui/input";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

const statuses = ["firing", "acknowledged", "snoozed", "resolved", "storm"] as const;
const input = UpdateOrganizationBody.def.right.shape;
const hex = /^#[0-9a-fA-F]{6}$/;

export const presentationFields = {
  default_message_profile_id: input.default_message_profile_id,
  message_label_exclusions: input.message_label_exclusions,
  message_status_styles: input.message_status_styles.superRefine((styles, ctx) => {
    if (!styles) return;
    for (const status of statuses) {
      const { emoji, color } = styles[status];
      // The API checks the complete sequence. A JS length or maxlength would
      // reject a valid eight-code-point sequence containing surrogate pairs.
      if (emoji === "" || Array.from(emoji).length > 8) {
        ctx.addIssue({ code: "custom", path: [status, "emoji"], message: "invalid_format" });
      }
      if (!hex.test(color)) {
        ctx.addIssue({ code: "custom", path: [status, "color"], message: "invalid_format" });
      }
    }
  }),
};

type Defaults = Pick<Organization, keyof typeof presentationFields>;

export function presentationValues(org: Organization): Defaults {
  return {
    default_message_profile_id: org.default_message_profile_id,
    message_label_exclusions: org.message_label_exclusions,
    message_status_styles: org.message_status_styles,
  };
}

export function presentationPatch(values: Defaults, base: Defaults): Defaults {
  const patch: Defaults = {};
  if (values.default_message_profile_id !== base.default_message_profile_id) {
    patch.default_message_profile_id = values.default_message_profile_id;
  }
  const styles = values.message_status_styles;
  if (
    styles &&
    statuses.some(
      (key) =>
        styles[key].emoji !== base.message_status_styles?.[key].emoji ||
        styles[key].color !== base.message_status_styles?.[key].color,
    )
  ) {
    patch.message_status_styles = styles;
  }
  const exclusions = values.message_label_exclusions;
  if (
    exclusions &&
    (exclusions.length !== base.message_label_exclusions?.length ||
      exclusions.some((mask, i) => mask !== base.message_label_exclusions?.[i]))
  ) {
    patch.message_label_exclusions = exclusions;
  }
  return patch;
}

export function presentationPaths(values: Defaults) {
  return [
    "default_message_profile_id" as const,
    ...statuses.flatMap((key) => [
      `message_status_styles.${key}.emoji` as const,
      `message_status_styles.${key}.color` as const,
    ]),
    ...(values.message_label_exclusions ?? []).map(
      (_, i) => `message_label_exclusions.${i}` as const,
    ),
  ];
}

export function MessageProfileDefaults({
  profiles,
}: {
  profiles: readonly MessageProfileSummary[];
}) {
  const { t } = useTranslation();
  const {
    register,
    control,
    formState: { errors },
  } = useFormContext<Defaults>();
  const selected = useWatch({ control, name: "default_message_profile_id" });
  const choices = profiles.filter((profile) => profile.owning_team_id === null);
  const names = {
    firing: t("alertGroups.status.firing"),
    acknowledged: t("alertGroups.status.acknowledged"),
    snoozed: t("alertGroups.status.snoozed"),
    resolved: t("alertGroups.status.resolved"),
    storm: t("messageProfiles.storm"),
  };
  return (
    <Card data-testid="profile-defaults">
      <CardContent className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-base font-medium">{t("organization.nav.messageProfiles")}</h2>
          <Link className="text-primary underline underline-offset-4" to="/message-profiles">
            {t("messageProfiles.open")}
          </Link>
        </div>
        <Field
          id="default-message-profile"
          label={t("messageProfiles.select")}
          hint={t("messageProfiles.defaultHint")}
          error={errorText(t, errors.default_message_profile_id)}
        >
          {(props) => (
            <NativeSelect {...props} className="w-full" {...register("default_message_profile_id")}>
              {selected && !choices.some((p) => p.id === selected) && (
                <NativeSelectOption value={selected} disabled>
                  {t("messageProfiles.missing")}
                </NativeSelectOption>
              )}
              {choices.map((profile) => (
                <NativeSelectOption key={profile.id} value={profile.id}>
                  {profile.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
        </Field>
        <fieldset className="min-w-0">
          <legend className="mb-1 font-medium">{t("messageProfiles.styles")}</legend>
          <p className="mb-3 text-muted-foreground">{t("messageProfiles.styleHint")}</p>
          <ul className="flex flex-col gap-3">
            {statuses.map((status) => {
              const name = names[status];
              const errorsOf = errors.message_status_styles?.[status];
              const id = `style-${status}`;
              return (
                <li key={status} className="flex min-w-0 flex-col gap-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="w-full font-medium sm:w-40">{name}</span>
                    <Input
                      {...register(`message_status_styles.${status}.emoji`)}
                      className="w-20"
                      aria-label={t("messageProfiles.emoji", { status: name })}
                      autoComplete="off"
                      aria-invalid={!!errorsOf?.emoji}
                      aria-describedby={errorsOf?.emoji ? `${id}-emoji` : undefined}
                    />
                    <Controller
                      name={`message_status_styles.${status}.color`}
                      control={control}
                      render={({ field }) => (
                        <>
                          <input
                            type="color"
                            aria-label={t("messageProfiles.picker", { status: name })}
                            className="h-8 w-10 shrink-0 cursor-pointer rounded-md border border-input bg-transparent p-0.5"
                            value={
                              field.value && hex.test(field.value)
                                ? field.value.toLowerCase()
                                : "#000000"
                            }
                            onChange={field.onChange}
                          />
                          <Input
                            {...field}
                            className="w-28 font-mono"
                            autoComplete="off"
                            spellCheck={false}
                            aria-label={t("messageProfiles.colour", { status: name })}
                            aria-invalid={!!errorsOf?.color}
                            aria-describedby={errorsOf?.color ? `${id}-color` : undefined}
                          />
                        </>
                      )}
                    />
                  </div>
                  {errorsOf?.emoji && (
                    <p role="alert" id={`${id}-emoji`} className="text-destructive">
                      {t("messageProfiles.emojiError")}
                    </p>
                  )}
                  {errorsOf?.color && (
                    <p role="alert" id={`${id}-color`} className="text-destructive">
                      {t("messageProfiles.colourError")}
                    </p>
                  )}
                </li>
              );
            })}
          </ul>
        </fieldset>
        <Controller
          name="message_label_exclusions"
          control={control}
          render={({ field }) => (
            <NetworkListEditor
              id="message-exclusions"
              label={t("messageProfiles.exclusions")}
              hint={t("messageProfiles.exclusionsHint")}
              addLabel={t("messageProfiles.addExclusion")}
              value={field.value ?? []}
              onChange={field.onChange}
              errors={(field.value ?? []).map((_, i) =>
                errorText(t, errors.message_label_exclusions?.[i]),
              )}
            />
          )}
        />
      </CardContent>
    </Card>
  );
}
