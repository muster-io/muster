// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import { alerts, commonLabels, operations, opsRoute } from "../test/fixtures/message-profiles";
import { structure } from "./message-profile-state";
import { channels } from "./message-profile-layers";
import {
  carriesTemplate,
  comparisonRequests,
  markup,
  routeTransferInput,
  slots,
  supportsLocal,
  transferDraft,
} from "./message-template-transfer";

const templates = {
  root_message: "Root {{ .AlertGroup.Title }}",
  line: "Line {{ .Labels.pod }}",
  ack_timeout_notice: "Timeout {{ .AlertGroup.Title }}",
};
const route = { ...opsRoute, policy: { ...opsRoute.policy, templates } };

test.each(slots)(
  "a new target for %s is independent, remaps IDs and leaves other templates untouched",
  (slot) => {
    const profile = {
      ...operations,
      document: {
        ...operations.document,
        profile_channels: {
          telegram: {
            order: [alerts, commonLabels],
            changes: [
              {
                id: commonLabels,
                before: alerts,
                after: "MB000000000097",
                settings: { repeat: true },
              },
            ],
          },
        },
      },
    };
    const before = structuredClone(profile);
    const draft = transferDraft(profile, route, slot, templates[slot], false);
    expect(profile).toEqual(before);
    expect(draft.local).toBeUndefined();
    expect(draft.channels).toBeUndefined();
    expect(carriesTemplate(draft, slot, templates[slot])).toBe(true);
    const copied = draft.document.blocks.map((item) => item.id);
    expect(copied.some((id) => profile.document.blocks.some((item) => item.id === id))).toBe(false);
    const tel = draft.document.profile_channels?.telegram;
    expect(tel?.order).toEqual([copied[2], copied[3]]);
    expect(tel?.changes?.[0]).toMatchObject({
      id: copied[3],
      before: copied[2],
      settings: { repeat: true },
    });
    expect(tel?.changes?.[0]?.after).not.toBe("MB000000000097");
    for (const channel of channels) {
      const { blocks } = structure(draft, undefined, channel);
      const visible = blocks.filter((item) => item.settings.enabled !== false);
      expect(visible[0]?.kind).toBe("heading");
      expect(visible.at(-1)?.kind).toBe("buttons");
      if (slot === "root_message") {
        expect(visible.map((item) => item.kind)).toEqual([
          "heading",
          "alerts",
          "custom_text",
          "service",
          "buttons",
        ]);
        expect(visible[2]?.settings).toEqual({
          template: templates.root_message,
          format: markup[channel],
        });
      } else if (slot === "line") {
        expect(visible.find((item) => item.kind === "alerts")?.settings).toMatchObject({
          format: "d",
          template: templates.line,
        });
      } else {
        expect(draft.document.ack_timeout_notice).toBe(templates.ack_timeout_notice);
        expect(visible.find((item) => item.kind === "alerts")?.settings.template).toBe(
          "Pod {{ .Alert.Labels.pod }}",
        );
      }
    }
    const input = routeTransferInput(route, { disable: slot });
    expect(input.policy.templates).toEqual({ [slot]: null });
    expect(input.message_profile).toBeUndefined();
    expect(route.policy.templates).toEqual(templates);
  },
);

test.each([false, true])("Root transfer keeps only visible channel Lines (local %s)", (local) => {
  const profile = {
    ...operations,
    document: {
      blocks: operations.document.blocks.map((item) =>
        item.kind === "alerts" ? { ...item, settings: { format: "b" } } : item,
      ),
      profile_channels: {
        telegram: { changes: [{ id: alerts, settings: { template: templates.line } }] },
        slack: {
          changes: [{ id: alerts, settings: { template: templates.line, enabled: false } }],
        },
        bridge: { changes: [{ id: alerts, settings: { enabled: true } }] },
      },
    },
  };
  const draft = transferDraft(profile, route, "root_message", templates.root_message, local);
  expect(!!draft.local).toBe(local);
  for (const channel of channels) {
    const list = structure(draft, undefined, channel).blocks.find((item) => item.kind === "alerts");
    expect(list?.settings.enabled).toBe(channel === "telegram");
    if (channel === "telegram" || channel === "slack")
      expect(list?.settings.template).toBe(templates.line);
  }
});

test("only supported local slots change Route layers. Compact and Ack Timeout need an independent profile", () => {
  const compact = { ...operations, system_key: "compact" };
  for (const slot of slots) expect(supportsLocal(compact, route, slot)).toBe(false);
  expect(supportsLocal(operations, route, "ack_timeout_notice")).toBe(false);
  expect(
    supportsLocal(operations, { ...route, message_profile: { profile_id: operations.id } }, "line"),
  ).toBe(false);
  const draft = transferDraft(operations, route, "line", templates.line, true);
  expect(draft.document).toBe(operations.document);
  expect(draft.local?.changes?.[0]).toEqual(route.message_profile?.route_override?.changes?.[0]);
  expect(draft.local?.thread).toEqual({ show_resolved: false });
  expect(draft.channels).toEqual(route.message_profile?.route_channels);
  expect(carriesTemplate(draft, "line", templates.line)).toBe(true);
  expect(
    carriesTemplate(
      {
        ...draft,
        channels: { telegram: { changes: [{ id: alerts, settings: { enabled: false } }] } },
      },
      "line",
      templates.line,
    ),
  ).toBe(false);
});

test.each(channels)(
  "the %s template and profile previews use identical explicit samples or the same example",
  (channel) => {
    for (const slot of slots) {
      const draft = transferDraft(operations, route, slot, templates[slot], false);
      for (const groupId of ["AG000000000012", ""]) {
        const pair = comparisonRequests(operations, route, draft, slot, {
          channel,
          language: "ru",
          destinationId: "DS000000000001",
          groupId,
        });
        expect(pair.old).toMatchObject({
          kind: slot,
          template: templates[slot],
          format: markup[channel],
          language: "ru",
        });
        expect(pair.next).toMatchObject({
          document: draft.document,
          profile_etag: operations.etag,
          channel,
          language: "ru",
        });
        expect(pair.next.route_override).toBeUndefined();
        expect(pair.next.route_channels).toBeUndefined();
        expect(pair.next.event).toBe(slot === "ack_timeout_notice" ? "ack_timeout" : undefined);
        expect(pair.next.route_etag).toBe(groupId ? route.etag : undefined);
        for (const side of [pair.old, pair.next]) {
          expect(side.alert_group_id).toBe(groupId || undefined);
          expect(side.route_id).toBe(groupId ? route.id : undefined);
          expect(side.destination_id).toBe("DS000000000001");
        }
      }
    }
  },
);
