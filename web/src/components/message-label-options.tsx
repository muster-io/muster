// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import {
  Choice,
  Flag,
  Names,
  NumberSetting,
  TextSetting,
  useControls,
} from "./message-block-controls";
import { FieldMap } from "./message-block-fields";
import { Differences } from "./message-heading-options";

export function Exclusions() {
  const { t } = useTranslation();
  return (
    <>
      <Flag name="inherit_exclusions" label={t("blockOptions.inheritExclusions")} fallback={true} />
      <Names
        name="exclude"
        label={t("blockOptions.exclude")}
        help={t("blockOptions.exclusionHelp")}
      />
      <Names name="allow" label={t("blockOptions.allow")} help={t("blockOptions.allowHelp")} />
    </>
  );
}

export function MessageLabelOptions() {
  const { t } = useTranslation();
  const { block, issue } = useControls();
  const labels = block.kind === "labels";
  const settings = block.settings;
  const aggregate = settings.source !== "group" && settings.source !== "common";
  return (
    <>
      {labels ? (
        <>
          <Choice
            name="source"
            label={t("blockOptions.labelSource")}
            fallback="all"
            options={{
              all: t("blockOptions.allLabels"),
              route: t("blockOptions.routeLabels"),
              group: t("messageProfiles.blocks.groupLabels"),
              common: t("messageProfiles.blocks.commonLabels"),
              aggregate: t("blockOptions.aggregate"),
            }}
          />
          <Names
            name="labels"
            label={t("blockOptions.labelKeys")}
            help={t("blockOptions.namesHelp")}
          />
          <Choice
            name="format"
            label={t("blockOptions.labelFormat")}
            fallback="inline"
            options={{
              inline: t("blockOptions.inline"),
              lines: t("blockOptions.lines"),
              values: t("blockOptions.values"),
            }}
          />
          {settings.format !== "values" && (
            <Flag name="bold_names" label={t("blockOptions.boldNames")} fallback={false} />
          )}
          {aggregate && (
            <Choice
              name="distinct_values"
              label={t("blockOptions.distinct")}
              fallback="count"
              options={{
                count: t("blockOptions.count"),
                unique: t("blockOptions.unique"),
                hidden: t("blockOptions.hide"),
              }}
            />
          )}
          {((aggregate && settings.distinct_values === "unique") ||
            issue?.field === "distinct_limit") && (
            <NumberSetting
              name="distinct_limit"
              label={t("blockOptions.distinctLimit")}
              fallback={5}
            />
          )}
        </>
      ) : (
        <>
          <Names
            name="annotations"
            label={t("blockOptions.annotationKeys")}
            help={t("blockOptions.namesHelp")}
          />
          <Differences annotations />
        </>
      )}
      <TextSetting
        name="caption"
        label={t("blockOptions.caption")}
        help={t("blockOptions.captionHelp")}
      />
      {(!labels || settings.format !== "values" || issue?.field === "aliases") && (
        <FieldMap name="aliases" label={t("blockOptions.aliases")} />
      )}
      <Flag name="repeat" label={t("blockOptions.repeat")} fallback={false} />
      {labels && <Exclusions />}
    </>
  );
}
