// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useState } from "react";
import { expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import type { Sample } from "../lib/message-profile-state";
import { MessageProfileOverrides } from "./message-profile-overrides";

function Controls({ route }: { route: boolean }) {
  const [channelOnly, setChannelOnly] = useState(false);
  const [sample, setSample] = useState<Sample>({
    channel: "mattermost",
    language: "ru",
    destinationId: "DS000000000002",
    groupId: "AG000000000001",
    event: "ack_timeout",
    entry: "TE000000000002",
  });
  return (
    <>
      <MessageProfileOverrides
        route={route}
        disabled={false}
        sample={sample}
        setSample={setSample}
        channelOnly={channelOnly}
        setChannelOnly={setChannelOnly}
      />
      <output>{JSON.stringify(sample)}</output>
    </>
  );
}

test.each([true, false])(
  "reading a channel on a Route %s keeps the layer explicit and drops incompatible references",
  async (route) => {
    await i18n.changeLanguage("en");
    await render(<Controls route={route} />);
    const layer = page.getByLabelText("Settings layer");
    await expect.element(layer).toHaveValue("common");
    await layer.selectOptions("channel");
    await expect
      .element(page.getByRole("option", { name: route ? "Route channel" : "Profile channel" }))
      .toBeInTheDocument();
    await page.getByLabelText("Channel", { exact: true }).selectOptions("telegram");
    await expect.element(layer).toHaveValue("channel");
    await expect.element(page.getByRole("status")).toHaveTextContent(
      JSON.stringify({
        channel: "telegram",
        language: "ru",
        destinationId: "",
        groupId: "AG000000000001",
        event: "ack_timeout",
      }),
    );
    await page.getByLabelText("Message", { exact: true }).selectOptions("root");
    await expect.element(page.getByRole("status")).not.toMatchTextContent("event");
  },
);
