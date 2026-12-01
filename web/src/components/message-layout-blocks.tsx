// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Blocks from top to bottom" of the message layout editor (C-38.FR-2, C-38 UI): the fixed title first; the four
// movable blocks — Fields, Text, Key labels, Alert list — each a row with a switch, a handle to drag it and "Move up"
// and "Move down" for the keyboard and touch, with the new place announced; then the fixed blocks "Notices",
// "Assignees / Acknowledged by", "Buttons — the set of each Destination" and "Links", with "Open in Muster" always
// shown and the switch "Other links". A hidden block keeps its place and its content. The handles use the browser's
// drag events. Read-only, the same blocks say whether they show, with no switch, handle or button. The content of the
// Fields, Key labels and Alert list blocks comes from the editor; the Text block holds the switches "Summary" and
// "Description".

import { ArrowDownIcon, ArrowUpIcon, GripVerticalIcon } from "lucide-react";
import type { TFunction } from "i18next";
import { type DragEvent, type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import type { RouteMessageLayoutBlock } from "../api/gen/model";
import {
  type LayoutDraft,
  moveBlock,
  moveBlockTo,
  showBlock,
} from "../lib/message-layout";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

/** The name of a movable block. */
export function blockName(t: TFunction, block: RouteMessageLayoutBlock): string {
  switch (block) {
    case "fields":
      return t("routes.messageLayout.block.fields");
    case "text":
      return t("routes.messageLayout.block.text");
    case "labels":
      return t("routes.messageLayout.block.labels");
    default:
      return t("routes.messageLayout.block.alerts");
  }
}

const SWITCH =
  "size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-50";

/** A switch with its label, or, read-only, the label and whether it shows. */
function Toggle({
  id,
  label,
  checked,
  onChange,
  readOnly,
}: {
  id: string;
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  readOnly: boolean;
}) {
  const { t } = useTranslation();
  if (readOnly) {
    return (
      <p className="text-sm" data-testid="layout-toggle-read">
        {label}: {checked ? t("routes.messageLayout.shown") : t("routes.messageLayout.hidden")}
      </p>
    );
  }
  return (
    <div className="flex items-center gap-2">
      <input
        id={id}
        type="checkbox"
        role="switch"
        className={SWITCH}
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
      />
      <label htmlFor={id} className="text-sm">
        {label}
      </label>
    </div>
  );
}

/** A block that always shows, as static text. */
function FixedBlock({
  testId,
  name,
  children,
}: {
  testId: string;
  name: string;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <li
      className="flex min-w-0 flex-col gap-2 border-t bg-muted/40 px-3 py-2.5 first:border-t-0"
      data-testid="layout-fixed-block"
      data-fixed={testId}
    >
      <div className="flex min-w-0 flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
        <h3 className="min-w-0 text-sm font-medium wrap-anywhere">{name}</h3>
        <span className="text-xs text-muted-foreground">
          {t("routes.messageLayout.alwaysShown")}
        </span>
      </div>
      {children}
    </li>
  );
}

/** Where a dragged block would land: before or after the block under the pointer. */
interface DropTarget {
  block: RouteMessageLayoutBlock;
  before: boolean;
}

export function MessageLayoutBlocks({
  id,
  draft,
  onChange,
  readOnly = false,
  slots = {},
  notes = {},
  children,
}: {
  id: string;
  draft: LayoutDraft;
  onChange?: (next: LayoutDraft) => void;
  readOnly?: boolean;
  /** The content of the Fields, Key labels and Alert list blocks, shown while the block shows. */
  slots?: Partial<Record<RouteMessageLayoutBlock, ReactNode>>;
  /** A note on a block, shown whether it shows or not, such as that the Route's template renders it. */
  notes?: Partial<Record<RouteMessageLayoutBlock, ReactNode>>;
  /** What follows the blocks in the same column. */
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const [announcement, setAnnouncement] = useState("");
  const [dragging, setDragging] = useState<RouteMessageLayoutBlock | null>(null);
  const [dropTarget, setDropTarget] = useState<DropTarget | null>(null);
  const rows = useRef(new Map<RouteMessageLayoutBlock, HTMLLIElement>());
  // After a move from the keyboard the focus stays on the button pressed, which the new order re-creates.
  const focusMove = useRef<string | null>(null);
  useEffect(() => {
    const target = focusMove.current;
    if (target === null) {
      return;
    }
    focusMove.current = null;
    document.querySelector<HTMLElement>(`#${CSS.escape(id)} [data-move="${target}"]`)?.focus();
  });

  const reorder = (order: RouteMessageLayoutBlock[], moved: RouteMessageLayoutBlock) => {
    if (order.join() === draft.order.join()) {
      return;
    }
    setAnnouncement(
      t("routes.messageLayout.moved", {
        name: blockName(t, moved),
        position: order.indexOf(moved) + 1,
        total: order.length,
      }),
    );
    onChange?.({ ...draft, order });
  };

  const onDragStart = (block: RouteMessageLayoutBlock) => (e: DragEvent<HTMLElement>) => {
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData("text/plain", block);
    const row = rows.current.get(block);
    if (row !== undefined) {
      e.dataTransfer.setDragImage(row, 16, 16);
    }
    setDragging(block);
  };
  const endDrag = () => {
    setDragging(null);
    setDropTarget(null);
  };
  const dropProps = (block: RouteMessageLayoutBlock) => ({
    onDragOver: (e: DragEvent<HTMLLIElement>) => {
      if (dragging === null) {
        return;
      }
      e.preventDefault();
      e.dataTransfer.dropEffect = "move";
      const rect = e.currentTarget.getBoundingClientRect();
      const before = e.clientY < rect.top + rect.height / 2;
      if (dropTarget?.block !== block || dropTarget.before !== before) {
        setDropTarget({ block, before });
      }
    },
    onDrop: (e: DragEvent<HTMLLIElement>) => {
      if (dragging === null) {
        return;
      }
      e.preventDefault();
      const moved = dragging;
      const target = dropTarget;
      endDrag();
      if (target !== null && target.block !== moved) {
        reorder(moveBlockTo(draft.order, moved, target.block, target.before), moved);
      }
    },
  });

  const editable = !readOnly && onChange !== undefined;

  const textContent = (
    <div className="flex flex-col gap-1.5" data-testid="layout-text-parts">
      <Toggle
        id={`${id}-summary`}
        label={t("routes.messageLayout.summary")}
        checked={draft.showSummary}
        readOnly={!editable}
        onChange={(showSummary) => onChange?.({ ...draft, showSummary })}
      />
      <Toggle
        id={`${id}-description`}
        label={t("routes.messageLayout.description")}
        checked={draft.showDescription}
        readOnly={!editable}
        onChange={(showDescription) => onChange?.({ ...draft, showDescription })}
      />
    </div>
  );

  return (
    <section
      id={id}
      aria-labelledby={`${id}-title`}
      className="flex min-w-0 flex-col gap-3"
      data-testid="layout-blocks"
    >
      <h2 id={`${id}-title`} className="text-base font-semibold">
        {t("routes.messageLayout.blocks")}
      </h2>
      <p className="sr-only" role="status" aria-live="polite">
        {announcement}
      </p>
      <ol className="flex min-w-0 flex-col rounded-lg border" aria-labelledby={`${id}-title`}>
        <FixedBlock testId="title" name={t("routes.messageLayout.fixed.title")} />
        {draft.order.map((block, index) => {
          const name = blockName(t, block);
          const shown = draft.shown[block];
          const first = index === 0;
          const last = index === draft.order.length - 1;
          const nameId = `${id}-${block}-name`;
          const switchId = `${id}-${block}-switch`;
          const indicator =
            dragging !== null && dragging !== block && dropTarget?.block === block
              ? dropTarget.before
                ? "shadow-[inset_0_3px_0_0_var(--color-primary)]"
                : "shadow-[inset_0_-3px_0_0_var(--color-primary)]"
              : undefined;
          const move = (step: -1 | 1) => {
            const disabled = step < 0 ? first : last;
            if (disabled) {
              return;
            }
            focusMove.current = `${block}-${step < 0 ? "up" : "down"}`;
            reorder(moveBlock(draft.order, block, step), block);
          };
          const content = block === "text" ? textContent : slots[block];
          return (
            <li
              key={block}
              ref={(el) => {
                if (el === null) {
                  rows.current.delete(block);
                } else {
                  rows.current.set(block, el);
                }
              }}
              className={cn(
                "flex min-w-0 flex-col gap-2 border-t px-3 py-3",
                dragging === block && "opacity-60",
                indicator,
              )}
              aria-labelledby={nameId}
              data-testid="layout-block"
              data-block={block}
              data-shown={shown ? "true" : "false"}
              {...(editable ? dropProps(block) : {})}
            >
              <div className="flex min-w-0 items-center gap-2">
                {editable && (
                  <div
                    draggable
                    aria-hidden="true"
                    title={t("routes.list.dragHint")}
                    className="-ml-1 flex size-6 shrink-0 cursor-grab items-center justify-center rounded text-muted-foreground hover:bg-muted active:cursor-grabbing"
                    data-testid="layout-block-handle"
                    onDragStart={onDragStart(block)}
                    onDragEnd={endDrag}
                  >
                    <GripVerticalIcon className="size-4" />
                  </div>
                )}
                <h3 id={nameId} className="min-w-0 flex-1 text-sm font-semibold wrap-anywhere">
                  {editable ? <label htmlFor={switchId}>{name}</label> : name}
                </h3>
                {editable ? (
                  <input
                    id={switchId}
                    type="checkbox"
                    role="switch"
                    className={SWITCH}
                    checked={shown}
                    data-testid="layout-block-switch"
                    onChange={(e) => onChange?.(showBlock(draft, block, e.target.checked))}
                  />
                ) : (
                  <span className="text-xs text-muted-foreground" data-testid="layout-block-state">
                    {shown ? t("routes.messageLayout.shown") : t("routes.messageLayout.hidden")}
                  </span>
                )}
                {editable && (
                  <div className="flex shrink-0 gap-0.5">
                    {(["up", "down"] as const).map((direction) => {
                      const disabled = direction === "up" ? first : last;
                      return (
                        <Button
                          key={direction}
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          className="aria-disabled:cursor-not-allowed aria-disabled:opacity-40 aria-disabled:hover:bg-transparent"
                          aria-label={
                            direction === "up"
                              ? t("routes.messageLayout.moveUp")
                              : t("routes.messageLayout.moveDown")
                          }
                          title={
                            direction === "up"
                              ? t("routes.messageLayout.moveUp")
                              : t("routes.messageLayout.moveDown")
                          }
                          aria-describedby={nameId}
                          aria-disabled={disabled}
                          data-move={`${block}-${direction}`}
                          onClick={() => move(direction === "up" ? -1 : 1)}
                        >
                          {direction === "up" ? (
                            <ArrowUpIcon aria-hidden="true" />
                          ) : (
                            <ArrowDownIcon aria-hidden="true" />
                          )}
                        </Button>
                      );
                    })}
                  </div>
                )}
              </div>
              {notes[block]}
              {shown && content !== undefined && <div className="min-w-0">{content}</div>}
            </li>
          );
        })}
        <FixedBlock testId="notices" name={t("routes.messageLayout.fixed.notices")} />
        <FixedBlock testId="people" name={t("routes.messageLayout.fixed.people")} />
        <FixedBlock testId="buttons" name={t("routes.messageLayout.fixed.buttons")} />
        <FixedBlock testId="links" name={t("routes.messageLayout.fixed.links")}>
          <p className="text-sm" data-testid="layout-open-in-muster">
            {t("routes.messageLayout.openInMuster")}
          </p>
          <Toggle
            id={`${id}-other-links`}
            label={t("routes.messageLayout.otherLinks")}
            checked={draft.showLinks}
            readOnly={!editable}
            onChange={(showLinks) => onChange?.({ ...draft, showLinks })}
          />
        </FixedBlock>
      </ol>
      {children}
    </section>
  );
}
