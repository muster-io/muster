// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The timeline of a play of Escalation chains (C-42.FR-8): what it was played from — the source, the Severity level and
// the start in the person's time zone — and how many moments it has, then the moments one under the other as a list,
// each with "+N min" from the start and its time, and its entries, each after its chain and step number: whom a step
// would Page, normally or importantly and in the Threads of which Destinations, each action of a person's Notification
// rule, "would call @{login} through {gateway}", the skips with their reasons, the people a Page would not reach and
// why — at the end of the Page's line, in the colour of errors, as C-42 scenario 5 writes it —, "would send
// escalation_webhook to {Destination}" and the passes of a repeat folded into one line. The moment the Alert Group would
// become Unclaimed stands among the moments by its time, normally at the end, and a chain that repeats without end says
// so. The timeline is computed only: the page shows it and nothing else does.

import { useId } from "react";
import { useTranslation } from "react-i18next";

import type { ChainPlay, DestinationType, SeverityLevel } from "../api/gen/model";
import {
  type TimelineLine,
  foldedText,
  lineText,
  offsetText,
  startText,
  timelineRows,
  unclaimedText,
  withoutEndText,
} from "../lib/chain-play";
import { stamp } from "../lib/schedule-time";
import { useTimeFormat } from "../lib/time";
import { severityLabel } from "./integration-alerts";
import { type PickedSource, sourceText } from "./test-source-picker";
import { cn } from "./ui/utils";

function lineClass(line: TimelineLine): string | undefined {
  if (line.kind === "nobody") {
    return "text-muted-foreground";
  }
  switch (line.entry.kind) {
    case "direct_message":
      return line.entry.direct_unreachable_reason === null ? undefined : "text-muted-foreground";
    case "skipped":
    case "repeats":
      return "text-muted-foreground";
    case "not_reached":
      return "text-destructive";
    default:
      return undefined;
  }
}

/** A line of a moment, the people a Page would not reach at its end in the colour of errors. */
function LineText({ line, type }: { line: TimelineLine; type: DestinationType }) {
  const { t, i18n } = useTranslation();
  const text = lineText(t, i18n.resolvedLanguage ?? "en", line, type);
  const folded = line.kind === "entry" ? foldedText(t, line.notReached, type) : null;
  if (folded === null || !text.endsWith(folded)) {
    return text;
  }
  return (
    <>
      {text.slice(0, text.length - folded.length)}
      <span className="text-destructive" data-testid="chain-play-not-delivered">
        {folded}
      </span>
    </>
  );
}

/** The heading of a moment: "+10 min · Sat 03:10". */
function MomentHeading({ offset, at }: { offset: number; at: string }) {
  const { t, i18n } = useTranslation();
  const { timeZone } = useTimeFormat();
  return (
    <p className="text-sm font-medium">
      <span data-testid="chain-play-offset">{offsetText(t, offset)}</span>
      <span className="font-normal text-muted-foreground">
        {" · "}
        <time dateTime={at}>{stamp(at, timeZone, i18n.resolvedLanguage ?? "en")}</time>
      </span>
    </p>
  );
}

export interface ChainPlayTimelineProps {
  play: ChainPlay;
  /** The source the chains were played from. */
  source: PickedSource;
  /** The Severity level they were played at; null when the page did not know it. */
  level: SeverityLevel | null;
  /** The type of the Destination tested, whose messenger names a missing Account link. */
  type: DestinationType;
}

export function ChainPlayTimeline({ play, source, level, type }: ChainPlayTimelineProps) {
  const { t, i18n } = useTranslation();
  const language = i18n.resolvedLanguage ?? "en";
  const { timeZone } = useTimeFormat();
  const headingId = useId();
  const rows = timelineRows(play);
  const played = t("destinationTest.chains.played", {
    source: sourceText(t, source),
    level: level === null ? t("destinationTest.severity.source") : severityLabel(t, level),
    start: startText(play.start, timeZone, language),
  });
  return (
    <section
      aria-labelledby={headingId}
      className="flex min-w-0 flex-col gap-3"
      data-testid="chain-play-timeline"
    >
      <h4 id={headingId} className="sr-only">
        {t("destinationTest.chains.timeline")}
      </h4>
      <p className="text-sm wrap-anywhere text-muted-foreground" data-testid="chain-play-played">
        {played} · {t("destinationTest.chains.moments", { count: play.moments.length })}
      </p>
      {play.repeats_without_end && (
        <p
          className="rounded-lg border bg-card px-4 py-2.5 text-sm wrap-anywhere"
          data-testid="chain-play-without-end"
        >
          {withoutEndText(t, language)}
        </p>
      )}
      {rows.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="chain-play-empty">
          {t("destinationTest.chains.empty")}
        </p>
      ) : (
        <ol className="flex min-w-0 flex-col gap-2" data-testid="chain-play-moments">
          {rows.map((row) =>
            row.kind === "moment" ? (
              <li
                key={`moment-${row.offset}`}
                className="flex min-w-0 flex-col gap-1 rounded-lg border bg-card px-3 py-2"
                data-testid="chain-play-moment"
              >
                <MomentHeading offset={row.offset} at={row.at} />
                <ul className="flex min-w-0 flex-col gap-1 text-sm">
                  {row.lines.map((line, index) => (
                    <li
                      key={index}
                      className={cn("min-w-0 wrap-anywhere", lineClass(line))}
                      data-testid="chain-play-entry"
                      data-kind={line.kind === "entry" ? line.entry.kind : "nobody"}
                    >
                      <LineText line={line} type={type} />
                    </li>
                  ))}
                </ul>
              </li>
            ) : (
              <li
                key="unclaimed"
                className="flex min-w-0 flex-col gap-1 rounded-lg border bg-card px-3 py-2"
                data-testid="chain-play-unclaimed"
              >
                <MomentHeading offset={row.offset} at={row.at} />
                <p
                  className="text-sm font-medium wrap-anywhere"
                  data-testid="chain-play-unclaimed-text"
                >
                  {unclaimedText(t, language, play)}
                </p>
              </li>
            ),
          )}
        </ol>
      )}
    </section>
  );
}
