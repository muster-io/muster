// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Escalation chains of the Destination test (C-42.FR-7 to FR-9): with the source chosen above and a Severity level
// of its own, the source's by default, the page lists the chains that would run on such an Alert Group and Page in this
// Destination (listDestinationChainPlayOffers) — each with its name, its origin, the Route or the Team, and the
// Destinations its Pages would reach —, read again when the source or the Severity level changes, whether or not a
// step-by-step run is going on. Without any it says so, with a link to the Escalation chains for those who may change
// them. Each offer has a check, and "All chains" checks them all; "Start from" is "Now" or a date and time on the wall
// clock of the person's time zone. "Play" plays the checked chains (createDestinationChainPlay) — every offered one,
// with `plays` left out, when all are checked — and shows the answer at once as a timeline. Playing only computes:
// nothing is sent or recorded, and the page makes no request but the operation's own; while the offers are read, Play
// waits for them. A refusal, a 403 or a 422, shows its problem at the form, until the source or the Severity level
// changes, and keeps the last timeline; a chain changed since the offers were read reads them again, and an Alert Group
// no longer offered sends the selector back to the example. A refused read of the offers is announced.

import { keepPreviousData, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getListDestinationChainPlayOffersQueryKey,
  useCreateDestinationChainPlay,
  useListDestinationChainPlayOffers,
} from "../api/gen/endpoints/destinations/destinations";
import type {
  ChainPlay,
  ChainPlayOffer,
  Destination,
  ListDestinationChainPlayOffersParams,
  SeverityLevel,
} from "../api/gen/model";
import { problemText, serverNow } from "../lib/api";
import {
  isChainChanged,
  isOffersSourceGone,
  offerDestinationsText,
  offerKey,
  offerText,
  playChoice,
  playProblemText,
  startFromLocal,
} from "../lib/chain-play";
import { isSourceGone } from "../lib/destination-test";
import { toLocalInput } from "../lib/schedule-time";
import { useTimeFormat } from "../lib/time";
import { useCan } from "./app-shell";
import { ChainPlayTimeline } from "./chain-play-timeline";
import {
  type PickedSeverity,
  type PickedSource,
  SeverityLevelPicker,
  TEST_SOURCE_QUERY,
  testSource,
} from "./test-source-picker";
import { Button } from "./ui/button";
import { Input } from "./ui/input";

/** A timeline as the page shows it, with what it was played from. */
interface ShownPlay {
  play: ChainPlay;
  source: PickedSource;
  level: SeverityLevel | null;
}

/** The query of the offers for a source and a Severity level, the source flattened as the operation takes it. */
export function offersParams(
  source: PickedSource,
  severity: PickedSeverity,
): ListDestinationChainPlayOffersParams {
  return {
    source_kind: source.kind,
    ...(source.kind === "alert_group" ? { source_alert_group_id: source.id } : {}),
    ...(severity === "" ? {} : { severity_level: severity }),
  };
}

/** The checked offers: "all", or the keys of those checked one by one. */
type Picked = ReadonlySet<string> | "all";

export interface DestinationChainPlayProps {
  destination: Destination;
  /** The source chosen above, which the offers and the play take. */
  source: PickedSource;
  /** The chosen Alert Group is no longer offered: the selector returns to the example and says why. */
  onSourceGone: () => void;
}

export function DestinationChainPlay({
  destination,
  source,
  onSourceGone,
}: DestinationChainPlayProps) {
  const { t, i18n } = useTranslation();
  const language = i18n.resolvedLanguage ?? "en";
  const { timeZone } = useTimeFormat();
  const queryClient = useQueryClient();
  const id = useId();
  const canChangeChains = useCan("escalation-chains:write");
  const [severity, setSeverity] = useState<PickedSeverity>("");
  const [picked, setPicked] = useState<Picked>("all");
  const [startChosen, setStartChosen] = useState(false);
  const [startValue, setStartValue] = useState("");
  const [shown, setShown] = useState<ShownPlay | null>(null);
  const [problem, setProblem] = useState<string | null>(null);

  const offers = useListDestinationChainPlayOffers(destination.id, offersParams(source, severity), {
    query: { placeholderData: keepPreviousData, retry: false },
  });
  const gone = offers.isError && isOffersSourceGone(offers.error);
  useEffect(() => {
    if (gone) {
      void queryClient.invalidateQueries({ queryKey: [TEST_SOURCE_QUERY] });
      onSourceGone();
    }
  }, [gone, onSourceGone, queryClient]);

  // A problem belongs to the source and the Severity level it was met with: another of either clears it.
  const formKey = `${source.kind === "example" ? "example" : source.id}:${severity}`;
  const playedFrom = useRef<Omit<ShownPlay, "play"> & { formKey: string }>({
    source,
    level: null,
    formKey,
  });
  const problemFor = useRef(formKey);
  useEffect(() => {
    if (problemFor.current !== formKey) {
      problemFor.current = formKey;
      setProblem(null);
    }
  }, [formKey]);

  const play = useCreateDestinationChainPlay({
    mutation: {
      onMutate: () => setProblem(null),
      onSuccess: (answer) => setShown({ ...playedFrom.current, play: answer }),
      onError: (err) => {
        // A rejection of an earlier selection must not reset the shared source picker.
        if (playedFrom.current.formKey !== problemFor.current) return;
        if (isSourceGone(err)) {
          void queryClient.invalidateQueries({ queryKey: [TEST_SOURCE_QUERY] });
          onSourceGone();
          return;
        }
        if (isChainChanged(err)) {
          void queryClient.invalidateQueries({
            queryKey: getListDestinationChainPlayOffersQueryKey(destination.id),
          });
        }
        setProblem(playProblemText(t, err));
      },
    },
  });

  const items: ChainPlayOffer[] = gone ? [] : (offers.data?.items ?? []);
  const isChecked = (offer: ChainPlayOffer) => picked === "all" || picked.has(offerKey(offer));
  const allChecked = items.length > 0 && items.every(isChecked);
  const someChecked = items.some(isChecked);
  const toggle = (offer: ChainPlayOffer, on: boolean) =>
    setPicked((prev) => {
      const next = new Set(prev === "all" ? items.map(offerKey) : prev);
      if (on) {
        next.add(offerKey(offer));
      } else {
        next.delete(offerKey(offer));
      }
      return next;
    });

  const start = startChosen ? startFromLocal(startValue, timeZone) : null;
  const startInvalid = startChosen && start === null;
  // While the offers are read, those shown may be stale — another source's, or a chain's that changed — so Play waits.
  // A failed refetch retains the previous data in the query cache.
  const reading = offers.isFetching || offers.isPlaceholderData || offers.isError;
  const canPlay = someChecked && !startInvalid && !reading && !play.isPending;
  const offersRefusal = offers.isError && !gone ? problemText(t, offers.error) : null;

  const onPlay = () => {
    // An Alert Group can change level between listing and playing. Use the level of the offers
    // both for the computation and for the timeline caption.
    const level = severity === "" ? (offers.data?.severity_level ?? null) : severity;
    playedFrom.current = { source, level, formKey };
    play.mutate({
      destinationId: destination.id,
      data: {
        source: testSource(source),
        ...(level !== null && (severity !== "" || source.kind === "alert_group")
          ? { severity_level: level }
          : {}),
        // "All chains" leaves the plays out, so that the server plays every offer, a chain offered from two Routes once.
        ...(allChecked ? {} : { plays: items.filter(isChecked).map(playChoice) }),
        ...(start === null ? {} : { start }),
      },
    });
  };

  return (
    <div className="flex min-w-0 flex-col gap-4" data-testid="chain-play">
      <SeverityLevelPicker
        value={severity}
        onChange={setSeverity}
        hint={t("destinationTest.chains.severityHint")}
      />
      <fieldset className="flex min-w-0 flex-col gap-2" data-testid="chain-play-offers">
        <legend className="mb-1 text-sm font-medium">
          {t("destinationTest.chains.offers.legend")}
        </legend>
        {offersRefusal !== null && (
          <p
            className="text-sm wrap-anywhere text-destructive"
            data-testid="chain-play-offers-error"
          >
            {offersRefusal}
          </p>
        )}
        {/* Announces a refused read of the offers; it stays mounted, so that the refusal is announced when it comes. An
            Alert Group no longer offered is no refusal here: the selector says so. */}
        <div
          role="status"
          aria-live="polite"
          className="sr-only"
          data-testid="chain-play-offers-status"
        >
          {offersRefusal}
        </div>
        {offersRefusal === null && offers.data === undefined && (
          <p className="text-sm text-muted-foreground" data-testid="chain-play-reading">
            {t("destinationTest.chains.offers.reading")}
          </p>
        )}
        {offers.data !== undefined && items.length === 0 && !offers.isError && (
          <div className="flex min-w-0 flex-col gap-1" data-testid="chain-play-none">
            <p className="text-sm wrap-anywhere" data-testid="chain-play-none-text">
              {t("destinationTest.chains.offers.none")}
            </p>
            {canChangeChains && (
              <Link
                to="/escalation-chains"
                className="w-fit text-sm text-primary underline-offset-4 hover:underline focus-visible:underline"
                data-testid="chain-play-chains-link"
              >
                {t("destinationTest.chains.offers.link")}
              </Link>
            )}
          </div>
        )}
        {items.length > 0 && (
          <>
            <label className="flex items-center gap-2 text-sm font-medium">
              <input
                type="checkbox"
                className="size-4 shrink-0 accent-primary"
                checked={allChecked}
                ref={(box) => {
                  if (box !== null) {
                    box.indeterminate = someChecked && !allChecked;
                  }
                }}
                disabled={reading}
                onChange={(e) => setPicked(e.target.checked ? "all" : new Set())}
                data-testid="chain-play-all"
              />
              <span className="min-w-0">{t("destinationTest.chains.offers.all")}</span>
            </label>
            <ul className="flex min-w-0 flex-col gap-2 ps-6">
              {items.map((offer) => (
                <li key={offerKey(offer)} className="min-w-0" data-testid="chain-play-offer">
                  <label className="flex min-w-0 items-start gap-2 text-sm">
                    <input
                      type="checkbox"
                      className="mt-0.5 size-4 shrink-0 accent-primary"
                      checked={isChecked(offer)}
                      disabled={reading}
                      onChange={(e) => toggle(offer, e.target.checked)}
                    />
                    <span className="flex min-w-0 flex-col">
                      <span className="wrap-anywhere" data-testid="chain-play-offer-name">
                        {offerText(t, offer)}
                      </span>
                      <span
                        className="text-xs wrap-anywhere text-muted-foreground"
                        data-testid="chain-play-offer-destinations"
                      >
                        {offerDestinationsText(t, language, offer)}
                      </span>
                    </span>
                  </label>
                </li>
              ))}
            </ul>
          </>
        )}
      </fieldset>
      <fieldset className="flex min-w-0 flex-col gap-2" data-testid="chain-play-start">
        <legend className="mb-1 text-sm font-medium">
          {t("destinationTest.chains.start.legend")}
        </legend>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="radio"
            name={`${id}-start`}
            className="size-4 shrink-0 accent-primary"
            checked={!startChosen}
            onChange={() => setStartChosen(false)}
          />
          <span className="min-w-0">{t("destinationTest.chains.start.now")}</span>
        </label>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="radio"
            name={`${id}-start`}
            className="size-4 shrink-0 accent-primary"
            checked={startChosen}
            onChange={() => {
              setStartChosen(true);
              if (startValue === "") {
                setStartValue(toLocalInput(new Date(serverNow()), timeZone));
              }
            }}
          />
          <span className="min-w-0">{t("destinationTest.chains.start.chosen")}</span>
        </label>
        <Input
          type="datetime-local"
          className="w-full max-w-56 min-w-0"
          aria-label={t("destinationTest.chains.start.input")}
          aria-describedby={`${id}-zone`}
          aria-invalid={startInvalid}
          disabled={!startChosen}
          value={startValue}
          onChange={(e) => setStartValue(e.target.value)}
          data-testid="chain-play-start-input"
        />
        <p id={`${id}-zone`} className="text-sm text-muted-foreground">
          {t("destinationTest.chains.start.zone", { zone: timeZone })}
        </p>
        {startInvalid && (
          <p
            className="text-sm text-destructive"
            role="alert"
            data-testid="chain-play-start-invalid"
          >
            {t("destinationTest.chains.start.invalid", { zone: timeZone })}
          </p>
        )}
      </fieldset>
      <div>
        <Button disabled={!canPlay} onClick={onPlay}>
          {play.isPending ? t("destinationTest.chains.playing") : t("destinationTest.chains.play")}
        </Button>
      </div>
      {/* One live region, which stays mounted, announces how many moments a play has. */}
      <div role="status" aria-live="polite" className="sr-only">
        {shown !== null &&
          t("destinationTest.chains.moments", { count: shown.play.moments.length })}
      </div>
      {problem !== null && (
        <div
          className="rounded-lg border border-destructive/40 px-4 py-2.5 text-sm wrap-anywhere text-destructive"
          role="alert"
          data-testid="chain-play-error"
        >
          {problem}
        </div>
      )}
      {shown !== null && (
        <ChainPlayTimeline
          play={shown.play}
          source={shown.source}
          level={shown.level}
          type={destination.type}
        />
      )}
    </div>
  );
}
