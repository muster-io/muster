// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Organization → Alert handling (C-20.FR-1): the Instance labels, whose change alone makes a new Alert a Replacement
// (C-09.FR-7), the buttons of Root messages (C-28.FR-8) and Direct messages (C-43.FR-23) in one form, then the default Notification
// rules with their own editor and save (C-41.FR-9), below the page's warning of a "Managed by" mark.

import { zodResolver } from "@hookform/resolvers/zod";
import { hashKey } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { Controller, FormProvider, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import type { Organization } from "../api/gen/model";
import { UpdateOrganizationBody } from "../api/gen/zod/organization/organization.zod";
import { useCan } from "../components/app-shell";
import { DocsLink } from "../components/docs-link";
import { Label } from "../components/ui/label";
import { DefaultNotificationRules } from "../components/default-notification-rules";
import { ButtonSetEditor } from "../components/button-set-editor";
import { LABEL_NAME } from "../components/labels-editor";
import { MessageProfileReadError } from "../components/message-profile-read-error";
import { MessageProfileImpact } from "../components/message-profile-impact";
import {
  MessageProfileDefaults,
  presentationFields,
  presentationPatch,
  presentationPaths,
  presentationValues,
} from "../components/message-profile-defaults";
import { NetworkListEditor } from "../components/network-list-editor";
import {
  OrganizationPage,
  SaveBar,
  errorText,
  useOrganizationForm,
} from "../components/organization-form";
import { Card, CardContent } from "../components/ui/card";
import { isApiError } from "../lib/api";
import { itemErrors, organizationButtons, organizationButtonsInput } from "../lib/button-sets";
import {
  profileReadData,
  useMessageProfilesReady,
  useProfileCatalogue,
} from "../lib/message-profiles";

export const Route = createFileRoute("/admin/organization/alert-handling")({
  staticData: { shell: true },
  component: AlertHandlingPage,
});

// The generated schema of an item, which leaves snooze_seconds without its minimum of 1; the form checks that below.
const item = UpdateOrganizationBody.def.left.shape.buttons.unwrap().shape.items.unwrap().element;

const schema = z
  .object({
    ...presentationFields,
    direct_messages: z.boolean(),
    instance_labels: z.array(z.string()),
    buttons: z.object({ follows: z.boolean(), items: z.array(item) }),
  })
  .superRefine((v, ctx) => {
    if (!v.buttons.follows) {
      const codes = Object.values(itemErrors(v.buttons.items));
      if (codes.length > 0) {
        ctx.addIssue({ code: "custom", path: ["buttons"], message: codes[0] ?? "invalid" });
      }
    }
    const seen = new Set<string>();
    v.instance_labels.forEach((raw, index) => {
      const name = raw.trim();
      const path = ["instance_labels", index];
      if (name === "") {
        ctx.addIssue({ code: "custom", path, message: "required" });
      } else if (!LABEL_NAME.test(name)) {
        ctx.addIssue({ code: "custom", path, message: "invalid_format" });
      } else if (seen.has(name)) {
        ctx.addIssue({ code: "custom", path, message: "duplicate" });
      }
      seen.add(name);
    });
  });
type AlertHandlingValues = z.infer<typeof schema>;

function hasPresentation(org: Organization) {
  return (
    org.default_message_profile_id !== undefined &&
    org.message_status_styles !== undefined &&
    org.message_label_exclusions !== undefined
  );
}

function AlertHandlingForm({ organization }: { organization: Organization }) {
  const { t } = useTranslation();
  const [review, setReview] = useState<string>();
  const [applied, setApplied] = useState(false);
  const canWrite = useCan("organization:write");
  const canReadProfiles = useCan("message-profiles:read");
  const ready = useMessageProfilesReady();
  const enabled = canWrite && canReadProfiles && ready === true && hasPresentation(organization);
  const catalogue = useProfileCatalogue(enabled);
  const data = enabled ? profileReadData(catalogue) : undefined;
  const { form, formRef, onSubmit, state, base, adopt } = useOrganizationForm<AlertHandlingValues>({
    organization,
    values: (org) => ({
      ...presentationValues(org),
      direct_messages: org.direct_messages,
      instance_labels: org.instance_labels,
      buttons: organizationButtons(org.buttons),
    }),
    patch: (v, current) => ({
      ...(data && hasPresentation(current) ? presentationPatch(v, current) : {}),
      direct_messages: v.direct_messages,
      instance_labels: v.instance_labels.map((l) => l.trim()),
      buttons: organizationButtonsInput(v.buttons),
    }),
    fields: (v) => [
      ...presentationPaths(v),
      "direct_messages",
      "instance_labels",
      "buttons",
      ...v.instance_labels.map((_, i) => `instance_labels.${i}` as const),
    ],
    resolver: zodResolver(schema),
  });
  const { errors, dirtyFields } = form.formState;
  // Activation can reveal fields without a new Organization version. Seed the
  // newly visible controls and their comparison base before registering them.
  useEffect(() => {
    if (enabled && organization.etag === base.etag && !hasPresentation(base)) {
      adopt(organization, { keepDirtyValues: true });
    }
  }, [enabled, organization, base, adopt]);
  const choice = useWatch({ control: form.control, name: "default_message_profile_id" });
  const changed = !!(
    dirtyFields.default_message_profile_id ||
    dirtyFields.message_status_styles ||
    dirtyFields.message_label_exclusions
  );
  const unavailable = isApiError(state.error) && state.error.status === 501;
  const held = changed && (!data || unavailable);
  const blocked = held || state.stale || state.pending || !canWrite;
  const labelErrors = useWatch({ control: form.control, name: "instance_labels" }).map((_, i) =>
    errorText(t, errors.instance_labels?.[i]),
  );
  // A save of the rules below is the newest version of the settings: the form, unchanged, takes it up at once rather
  // than calling it someone else's; with unsaved edits the conflict is real and stays.
  const rulesSaved = (saved: Organization) => {
    if (!state.dirty) {
      adopt(saved);
    }
  };
  return (
    <>
      <form
        ref={formRef}
        noValidate
        className="flex flex-col gap-6"
        onSubmit={
          blocked
            ? (event) => event.preventDefault()
            : data && choice && choice !== base.default_message_profile_id
              ? form.handleSubmit(() => setReview(choice))
              : onSubmit
        }
      >
        {data && hasPresentation(base) && (
          <FormProvider {...form}>
            <MessageProfileDefaults profiles={data.items} />
          </FormProvider>
        )}
        {enabled && catalogue.isError && <MessageProfileReadError read={catalogue} />}
        <Card>
          <CardContent>
            <Controller
              control={form.control}
              name="instance_labels"
              render={({ field }) => (
                <NetworkListEditor
                  id="instance-labels"
                  label={t("organization.alertHandling.instanceLabels")}
                  hint={t("organization.alertHandling.instanceLabelsHint")}
                  addLabel={t("organization.alertHandling.addInstanceLabel")}
                  placeholder="pod"
                  value={field.value}
                  errors={labelErrors}
                  onChange={field.onChange}
                />
              )}
            />
          </CardContent>
        </Card>
        <Card>
          <CardContent>
            <Controller
              control={form.control}
              name="buttons"
              render={({ field }) => (
                <ButtonSetEditor
                  id="organization-buttons"
                  kind="organization"
                  value={field.value}
                  organization={organization}
                  error={errors.buttons?.message}
                  onChange={field.onChange}
                />
              )}
            />
          </CardContent>
        </Card>
        <Card>
          <CardContent className="flex flex-col gap-2">
            <div className="flex items-center gap-2">
              <input
                id="organization-direct-messages"
                type="checkbox"
                role="switch"
                className="size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                disabled={!canWrite}
                aria-describedby="organization-direct-messages-hint"
                {...form.register("direct_messages")}
              />
              <Label htmlFor="organization-direct-messages">
                {t("organization.alertHandling.direct")}
              </Label>
            </div>
            <p id="organization-direct-messages-hint" className="text-sm text-muted-foreground">
              {t("organization.alertHandling.directHint")}
            </p>
            <DocsLink
              to="field.organization_direct_messages"
              kind="learn_more"
              about={t("organization.alertHandling.direct")}
            />
            {errors.direct_messages && (
              <p role="alert" className="text-sm text-destructive">
                {errorText(t, errors.direct_messages)}
              </p>
            )}
          </CardContent>
        </Card>
        <p className="text-sm text-muted-foreground">{t("organization.evaluationNote")}</p>
        {held && (
          <p role="alert" className="text-sm text-destructive">
            {t("messageProfiles.unavailable")}
          </p>
        )}
        <SaveBar
          state={unavailable ? { ...state, error: undefined } : state}
          disabled={blocked}
          testId="alert-handling-status"
        />
      </form>
      {applied && !state.saved && <p role="status">{t("profileImpact.applied")}</p>}
      {review && (
        <MessageProfileImpact
          change={{ action: "change_default", default_profile_id: review }}
          etag={base.etag}
          separate
          close={() => setReview(undefined)}
          onApplied={({ organization: fresh }) => {
            setReview(undefined);
            setApplied(true);
            // Do not silently rebase the rest of a draft onto a second writer's save.
            if (
              !fresh ||
              fresh.default_message_profile_id !== review ||
              hashKey([{ ...base, etag: fresh.etag, default_message_profile_id: review }]) !==
                hashKey([fresh])
            )
              return;
            adopt(fresh, { keepDirtyValues: true });
            form.resetField("default_message_profile_id", { defaultValue: review });
          }}
        />
      )}
      {/* Outside the form: the rules save on their own, and Enter in their fields submits nothing. */}
      <DefaultNotificationRules organization={organization} onSaved={rulesSaved} />
    </>
  );
}

function AlertHandlingPage() {
  const { t } = useTranslation();
  return (
    <OrganizationPage title={t("organization.nav.alertHandling")}>
      {(organization) => <AlertHandlingForm organization={organization} />}
    </OrganizationPage>
  );
}
