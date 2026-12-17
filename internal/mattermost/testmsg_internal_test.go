// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/muster-io/muster/internal/delivery"
)

// TestMattermostDelayedReceipt simulates a callback on another replica. Its notification arrives after
// the action response is lost and the caller leaves, but before the original budget expires.
func TestMattermostDelayedReceipt(t *testing.T) {
	for _, kind := range []delivery.OutcomeKind{delivery.OutcomeTransient, delivery.OutcomeUnknown, delivery.OutcomeFatal} {
		t.Run(string(kind), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkDelayedReceipt(t, kind)
			})
		})
	}
}

func checkDelayedReceipt(t *testing.T, kind delivery.OutcomeKind) {
	w := &PressWaits{}
	const nonce = "test.DTAAAAAAAAAAA1"
	arrived, forget := w.wait(nonce)
	defer forget()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	cancel()
	want := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	go func() {
		synctest.Wait()
		w.Arrived(nonce + " " + want.Format(time.RFC3339Nano))
	}()
	if got := awaitPress(ctx, arrived, forget, kind, true); got == nil || !got.Equal(want) {
		t.Errorf("received %v, want %v", got, want)
	}
}
