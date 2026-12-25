// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { MessageBlock } from "../../api/gen/model";
import { type BlockControls, Controls } from "../../components/message-block-controls";
import { MessageBlockProperties } from "../../components/message-block-properties";
import { ThreadLinkOptions } from "../../components/message-link-options";
import i18n from "../../i18n";
import { type Settings, editSettings, structure } from "../../lib/message-profile-state";
import { validateBlocks } from "../../lib/message-profile-validation";

interface Options {
  language?: "en" | "ru";
  readOnly?: boolean;
  canReadRules?: boolean;
  links?: MessageBlock;
  preview?: Settings;
}

function Fixture({
  block,
  options,
  report,
}: {
  block: MessageBlock;
  options: Options;
  report: (settings: Settings) => void;
}) {
  const [draft, setDraft] = useState({ document: { blocks: [block] } });
  const current = draft.document.blocks[0];
  const source = structure(draft).sources[0];
  if (!current || !source) throw new Error("Missing block");
  function change(patch: Settings) {
    const next = editSettings(draft, false, block.id, patch);
    setDraft({ document: next.document });
    report(next.document.blocks[0]?.settings ?? {});
  }
  const controls: BlockControls = {
    block: current,
    source,
    layer: "profile",
    change: options.readOnly ? undefined : change,
    issue: validateBlocks(draft.document.blocks),
    canReadRules: options.canReadRules,
    preview: options.preview && { ...current, settings: options.preview },
    previewSource: options.preview && {
      ...source,
      settings: Object.fromEntries(Object.keys(options.preview).map((key) => [key, "route"])),
    },
  };
  if (current.kind === "thread")
    return (
      <Controls.Provider value={controls}>
        <ThreadLinkOptions links={options.links} />
      </Controls.Provider>
    );
  return <MessageBlockProperties {...controls} onRemove={() => undefined} />;
}

export async function showBlock(kind: string, settings: Settings = {}, options: Options = {}) {
  await i18n.changeLanguage(options.language ?? "en");
  const client = new QueryClient();
  const block = { kind, settings, id: "MB000000000019" };
  let actual = settings;
  const view = await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <Fixture
          block={block}
          options={options}
          report={(next) => {
            actual = next;
          }}
        />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { value: () => actual, view };
}

export const field = (name: string) => page.getByLabelText(name, { exact: true });
export const action = (name: string) => page.getByRole("button", { name, exact: true });
