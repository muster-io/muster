// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { ChevronDownIcon, ChevronUpIcon, LockKeyholeIcon } from "lucide-react";
import { useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

import type { MessageBlock } from "../api/gen/model";
import { movable } from "../lib/message-profile-state";
import { blockName } from "../lib/message-profiles";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

interface Props {
  blocks: readonly MessageBlock[];
  selected: string;
  preview: readonly MessageBlock[];
  editable: boolean;
  onSelect: (id: string) => void;
  onMove: (id: string, offset: -1 | 1) => void;
}

export function MessageBlockTree({ blocks, selected, preview, editable, onSelect, onMove }: Props) {
  const { t } = useTranslation();
  const order = blocks.filter(movable).map((block) => block.id);
  const common = new Set(blocks.map((block) => block.id));
  const extra = preview.filter((block) => !common.has(block.id));
  const differs = preview
    .filter((block) => common.has(block.id))
    .some((block, index) => block.id !== blocks[index]?.id);
  const position = order.indexOf(selected);
  const moved = useRef<HTMLButtonElement | null>(null);
  useLayoutEffect(() => {
    // Re-inserting an existing DOM node can drop keyboard focus.
    moved.current?.focus();
    moved.current = null;
  });
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {editable && (
        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={position < 1}
            onClick={() => onMove(selected, -1)}
          >
            <ChevronUpIcon aria-hidden="true" />
            {t("profileEditor.up")}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={position < 0 || position + 1 >= order.length}
            onClick={() => onMove(selected, 1)}
          >
            <ChevronDownIcon aria-hidden="true" />
            {t("profileEditor.down")}
          </Button>
        </div>
      )}
      <p className="text-xs text-muted-foreground">
        {editable ? t("profileEditor.shortcut") : t("profileEditor.readOnly")}
      </p>
      {differs && (
        <p role="status" className="rounded-md bg-muted p-2 text-xs">
          {t("profileEditor.overridden")}
        </p>
      )}
      {[blocks, extra].map(
        (items, group) =>
          items.length > 0 && (
            <div key={group}>
              {group === 1 && (
                <h3 className="mb-2 text-sm font-medium">{t("profileEditor.additional")}</h3>
              )}
              <ol className="flex min-w-0 flex-col gap-1.5">
                {items.map((block, index) => {
                  const active = block.id === selected;
                  const canMove = editable && order.includes(block.id);
                  return (
                    <li key={block.id}>
                      <button
                        type="button"
                        aria-pressed={active}
                        data-block={block.id}
                        aria-keyshortcuts={canMove ? "Alt+ArrowUp Alt+ArrowDown" : undefined}
                        className={cn(
                          "flex w-full items-center gap-2 rounded-lg border px-2.5 py-2 text-left text-sm outline-offset-2 hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring",
                          active && "border-primary bg-primary/5 font-semibold text-primary",
                        )}
                        onClick={() => onSelect(block.id)}
                        onKeyDown={(event) => {
                          if (
                            !canMove ||
                            !event.altKey ||
                            !["ArrowUp", "ArrowDown"].includes(event.key)
                          )
                            return;
                          event.preventDefault();
                          const offset = event.key === "ArrowUp" ? -1 : 1;
                          if (!order[order.indexOf(block.id) + offset]) return;
                          moved.current = event.currentTarget;
                          onMove(block.id, offset);
                        }}
                      >
                        <span
                          aria-hidden="true"
                          className="w-4 shrink-0 text-xs tabular-nums text-muted-foreground"
                        >
                          {group === 0 ? index + 1 : null}
                        </span>
                        <span className="min-w-0 flex-1 wrap-anywhere">
                          {blockName(t, block)}
                          {block.settings.enabled === false && (
                            <span className="block text-xs font-normal text-muted-foreground">
                              {t("messageProfiles.hidden")}
                            </span>
                          )}
                        </span>
                        {editable && !canMove && (
                          <LockKeyholeIcon
                            aria-hidden="true"
                            className="size-3.5 shrink-0 text-muted-foreground"
                          />
                        )}
                      </button>
                    </li>
                  );
                })}
              </ol>
            </div>
          ),
      )}
    </div>
  );
}
