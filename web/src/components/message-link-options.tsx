// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import { getListLinkRulesQueryKey, listLinkRules } from "../api/gen/endpoints/links/links";
import type { MessageBlock } from "../api/gen/model";
import { problemText } from "../lib/api";
import { stringItems } from "../lib/message-profile-validation";
import { allPages, profileReadData, profileUnsupported } from "../lib/message-profiles";
import { Choice, Flag, Setting, useControls } from "./message-block-controls";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

function Placement({ links }: { links?: MessageBlock }) {
  const { t } = useTranslation();
  return (
    <Choice
      name="placement"
      label={t("blockOptions.placement")}
      fallback={links?.settings.placement ?? "beside_alert"}
      inheritedFrom={links && t("messageProfiles.blocks.links")}
      options={{
        shared: t("blockOptions.shared"),
        beside_alert: t("blockOptions.beside"),
        label: t("blockOptions.onLabel"),
      }}
      help={t("blockOptions.placementHelp")}
    />
  );
}

// Thread overrides borrow both defaults independently from Links. Rule IDs
// always belong to Links and are never inserted into a Thread edit.
export function ThreadLinkOptions({ links }: { links?: MessageBlock }) {
  const { t } = useTranslation();
  return (
    <>
      <Flag
        name="links_enabled"
        label={t("blockOptions.threadLinks")}
        inheritedFrom={links && t("messageProfiles.blocks.links")}
        fallback={!!links && links.settings.enabled !== false}
        help={t("blockOptions.threadLinksHelp")}
      />
      <Placement links={links} />
    </>
  );
}

function RulePicker() {
  const { t } = useTranslation();
  const { block, canReadRules, change } = useControls();
  const explicit = Array.isArray(block.settings.rules);
  const query = useQuery({
    queryKey: [...getListLinkRulesQueryKey(), "profile-editor"],
    queryFn: ({ signal }) =>
      allPages((cursor) => listLinkRules({ cursor, limit: 500 }, { signal })),
    enabled: (read) =>
      !!canReadRules && !!change && explicit && !profileUnsupported(read.state.error),
    retry: false,
  });
  const rules = canReadRules ? profileReadData(query)?.items : undefined;
  if (!canReadRules && stringItems(block.settings.rules).length > 0)
    return <p className="text-xs text-muted-foreground">{t("blockOptions.rulesDenied")}</p>;
  return (
    <Setting
      name="rules"
      label={t("blockOptions.rules")}
      fallback="all"
      options={{ all: t("blockOptions.allRules") }}
      help={canReadRules ? t("blockOptions.rulesHelp") : t("blockOptions.rulesDenied")}
    >
      {(input, value, set) => {
        const ids = stringItems(value);
        return (
          <>
            <NativeSelect
              {...input}
              className="w-full min-w-0"
              value={explicit ? "selected" : "all"}
              onChange={(event) => set(event.target.value === "all" ? "all" : [])}
            >
              <NativeSelectOption value="all">{t("blockOptions.allRules")}</NativeSelectOption>
              <NativeSelectOption value="selected" disabled={!canReadRules}>
                {t("blockOptions.selectedRules")}
              </NativeSelectOption>
            </NativeSelect>
            {explicit &&
              rules?.map((rule) => (
                <label key={rule.id} className="flex min-w-0 items-center gap-2 py-1">
                  <input
                    type="checkbox"
                    checked={ids.includes(rule.id)}
                    onChange={(event) =>
                      set(
                        event.target.checked
                          ? [...ids, rule.id]
                          : ids.filter((id) => id !== rule.id),
                      )
                    }
                  />
                  <span className="min-w-0">{rule.name}</span>
                </label>
              ))}
            {explicit &&
              ids
                .filter((id) => !rules?.some((rule) => rule.id === id))
                .map((id) => (
                  <label key={id} className="flex min-w-0 items-center gap-2">
                    <input
                      type="checkbox"
                      checked
                      onChange={() => set(ids.filter((key) => key !== id))}
                    />
                    <span>
                      {id} · {t("profileEditor.unavailable")}
                    </span>
                  </label>
                ))}
            {explicit && canReadRules && query.isPending && (
              <p role="status">{t("common.loading")}</p>
            )}
            {explicit && canReadRules && query.isError && (
              <p role="alert" className="text-xs text-destructive">
                {problemText(t, query.error)}
              </p>
            )}
          </>
        );
      }}
    </Setting>
  );
}

export function MessageLinkOptions() {
  return (
    <>
      <Placement />
      <RulePicker />
    </>
  );
}
