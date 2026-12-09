// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// What the tests of a Destination share — the one-message test (C-16), its Preview and the step-by-step test (C-42):
// the text of a request's error class, whether a test was refused because its Alert Group is no longer offered, and
// the type check that a switch names every value of an enum of the API.

import type { TFunction } from "i18next";

import type { DeliveryErrorClass } from "../api/gen/model";
import { isApiError } from "./api";

/** Fails the type check when an enum of the API gains a value that a switch does not name. */
export function unreachable(value: never): string {
  return String(value);
}

/** The text of an error class; "Sent" for none. */
export function classText(t: TFunction, errorClass: DeliveryErrorClass): string {
  switch (errorClass) {
    case "none":
      return t("destinationTest.classes.none");
    case "retry_after":
      return t("destinationTest.classes.retryAfter");
    case "transient":
      return t("destinationTest.classes.transient");
    case "fatal":
      return t("destinationTest.classes.fatal");
    case "template_error":
      return t("destinationTest.classes.templateError");
    case "blocked":
      return t("destinationTest.classes.blocked");
    case "limited":
      return t("destinationTest.classes.limited");
    case "unknown":
      return t("destinationTest.classes.unknown");
    default:
      return unreachable(errorClass);
  }
}

/** Whether a test or a preview was refused because its Alert Group is no longer offered. */
export function isSourceGone(err: unknown): boolean {
  return (
    isApiError(err) &&
    err.status === 422 &&
    (err.errors ?? []).some(
      (e) => e.code === "unknown_id" && e.pointer === "/source/alert_group_id",
    )
  );
}
