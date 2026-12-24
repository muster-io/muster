// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import { channels } from "../lib/message-profile-layers";
import type { Sample } from "../lib/message-profile-state";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

interface Props {
  route: boolean;
  channelOnly: boolean;
  sample: Sample;
  setChannelOnly: (value: boolean) => void;
  setSample: (sample: Sample) => void;
  disabled: boolean;
}

export function MessageProfileOverrides({
  route,
  channelOnly,
  sample,
  setChannelOnly,
  setSample,
  disabled,
}: Props) {
  const { t } = useTranslation();
  const names = {
    mattermost: t("templates.preview.mattermost"),
    telegram: t("templates.preview.telegram"),
    slack: t("templates.preview.slack"),
    bridge: t("templates.preview.bridge"),
  };
  return (
    <fieldset className="grid min-w-0 gap-2 sm:grid-cols-3" disabled={disabled}>
      <div className="grid min-w-0 gap-1">
        <Label htmlFor="editing-layer">{t("profileLayers.layer")}</Label>
        <NativeSelect
          id="editing-layer"
          className="w-full min-w-0"
          value={channelOnly ? "channel" : "common"}
          onChange={(event) => setChannelOnly(event.target.value === "channel")}
        >
          <NativeSelectOption value="common">
            {route ? t("profileLayers.route") : t("profileLayers.profile")}
          </NativeSelectOption>
          <NativeSelectOption value="channel">
            {route ? t("profileEditor.routeChannel") : t("profileEditor.profileChannel")}
          </NativeSelectOption>
        </NativeSelect>
      </div>
      <div className="grid min-w-0 gap-1">
        <Label htmlFor="editing-channel">{t("profileLayers.channel")}</Label>
        <NativeSelect
          id="editing-channel"
          className="w-full min-w-0"
          value={sample.channel}
          onChange={(event) => {
            const channel = channels.find((item) => item === event.target.value);
            if (channel) setSample({ ...sample, channel, destinationId: "", entry: undefined });
          }}
        >
          {channels.map((name) => (
            <NativeSelectOption key={name} value={name}>
              {names[name]}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
      <div className="grid min-w-0 gap-1">
        <Label htmlFor="editing-message">{t("routes.message.title")}</Label>
        <NativeSelect
          id="editing-message"
          className="w-full min-w-0"
          value={sample.event ? "thread" : "root"}
          onChange={(event) =>
            setSample({
              ...sample,
              event: event.target.value === "thread" ? "alerts_added" : undefined,
              entry: undefined,
            })
          }
        >
          <NativeSelectOption value="root">{t("routes.message.rootMessage")}</NativeSelectOption>
          <NativeSelectOption value="thread">{t("blockOptions.thread")}</NativeSelectOption>
        </NativeSelect>
      </div>
    </fieldset>
  );
}
