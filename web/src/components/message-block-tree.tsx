// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { ChevronDownIcon, ChevronUpIcon, LockKeyholeIcon } from "lucide-react";
import { useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

import type { MessageBlock } from "../api/gen/model";
import { blockName } from "../lib/message-profiles";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

interface Props {
  blocks: readonly MessageBlock[];
  selected: string;
  order: readonly string[];
  editable: boolean;
  onSelect: (id: string) => void;
  onMove: (id: string, offset: -1 | 1) => void;
}

export function MessageBlockTree({ blocks, selected, order, editable, onSelect, onMove }: Props) {
  const { t } = useTranslation();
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
      <ol className="flex min-w-0 flex-col gap-1.5">
        {blocks.map((block, index) => {
          const active = block.id === selected;
          const movable = editable && order.includes(block.id);
          return (
            <li key={block.id}>
              <button
                type="button"
                aria-pressed={active}
                data-block={block.id}
                aria-keyshortcuts={movable ? "Alt+ArrowUp Alt+ArrowDown" : undefined}
                className={cn(
                  "flex w-full items-center gap-2 rounded-lg border px-2.5 py-2 text-left text-sm outline-offset-2 hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring",
                  active && "border-primary bg-primary/5 font-semibold text-primary",
                )}
                onClick={() => onSelect(block.id)}
                onKeyDown={(event) => {
                  if (!movable || !event.altKey || !["ArrowUp", "ArrowDown"].includes(event.key))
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
                  {index + 1}
                </span>
                <span className="min-w-0 flex-1 wrap-anywhere">
                  {blockName(t, block)}
                  {block.settings.enabled === false && (
                    <span className="block text-xs font-normal text-muted-foreground">
                      {t("messageProfiles.hidden")}
                    </span>
                  )}
                </span>
                {editable && !movable && (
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
  );
}
