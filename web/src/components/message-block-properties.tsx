// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import type { BlockSource, MessageBlock, ProfileLayer } from "../api/gen/model";
import { blockName } from "../lib/message-profiles";

function sourceName(t: TFunction, layer: ProfileLayer) {
  switch (layer) {
    case "route":
      return t("profileEditor.route");
    case "route_channel":
      return t("profileEditor.routeChannel");
    case "profile_channel":
      return t("profileEditor.profileChannel");
    default:
      return t("profileEditor.profile");
  }
}

function sourceValue(t: TFunction, value: unknown, labelSource: boolean) {
  if (value === true) return t("profileEditor.yes");
  if (value === false) return t("profileEditor.no");
  if (labelSource && value === "group") return t("messageProfiles.blocks.groupLabels");
  if (labelSource && value === "common") return t("messageProfiles.blocks.commonLabels");
  return typeof value === "string" ? value : JSON.stringify(value);
}

export function MessageBlockProperties({
  block,
  source,
}: {
  block: MessageBlock;
  source: BlockSource;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="flex min-w-0 flex-col gap-4 text-sm wrap-anywhere"
      data-testid="block-properties"
    >
      <div>
        <h3 className="font-semibold text-primary">{blockName(t, block)}</h3>
        <code className="text-xs text-muted-foreground">{block.id}</code>
      </div>
      <dl className="grid gap-2 rounded-lg bg-muted/60 p-3">
        <div>
          <dt className="text-xs text-muted-foreground">{t("profileEditor.addedIn")}</dt>
          <dd>{sourceName(t, source.presence)}</dd>
        </div>
        <div>
          <dt className="text-xs text-muted-foreground">{t("profileEditor.orderedIn")}</dt>
          <dd>{sourceName(t, source.position)}</dd>
        </div>
      </dl>
      <dl className="divide-y">
        {Object.entries(block.settings).map(([key, value]) => (
          <div className="flex flex-col gap-1 py-2 first:pt-0" key={key}>
            <dt className="flex flex-wrap items-center justify-between gap-1">
              <code className="text-xs">{key}</code>
              <span className="text-xs text-muted-foreground">
                {sourceName(t, source.settings[key] ?? source.presence)}
              </span>
            </dt>
            <dd className="whitespace-pre-wrap">
              {sourceValue(t, value, block.kind === "labels" && key === "source")}
            </dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
