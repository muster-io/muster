// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
)

// The rules of the outcomes of an adapter call (C-11.FR-8, FR-10), for a delivery and for a Thread reply alike:
//
//   - ok: delivered; a Broken Destination it reaches, which only a probe does, is healthy again.
//   - retry_after: wait exactly as asked, not an attempt.
//   - transient: an attempt of the budget, retried after delivery.transient_backoff; when the attempt or the time
//     budget of delivery.transient_budget runs out, the Destination becomes Broken as unavailable and the row waits.
//   - fatal: the Destination becomes Broken at once and the row waits.
//   - unknown, and a type no adapter serves: the row ends Not delivered with the error; the Destination stays healthy.
//   - markup_rejected: the same text is sent again without markup in the same attempt.
//   - gone: the deleted Root message flow (publication.go); a Publication cannot be gone and is Not delivered; a final
//     edit that finds its Root message gone retires the delivery all the same.
//   - edit_window_closed: an edit a bridge refused only because of the Root message's age marks it past its edit
//     window, due at once, so that the rules of the window decide the Desired state it carried (editwindow.go); no
//     error class, no attempt counted. Any other call answered so is Not delivered.
//   - thread_lost: a Thread reply whose Thread the messenger lost (the copy of a Telegram post was deleted, F-008) is
//     sent again at once without its reply link, as the first reply of an unattached chain (threads.go); one refused
//     even so is retried after TransientFirstStep. The Destination stays healthy.
//
// A failure of a call to a Destination that is Broken already, which only a probe makes, keeps it Broken with that
// error as the reason.
//
// For an Idempotent adapter (C-22.FR-6) a failed Publication that may have reached the messenger keeps its start for
// the retry (keepStarted), and an ok one decides the possible duplicate: a retry after a started Publication records
// one unless its answer was replayed. A republication past a bridge's edit window does the same (editwindow.go). A
// replayed Publication is dated from its first attempt and stays pending, so the next call edits it to the latest
// Desired state — or to the final edit, when the retry carried it because the Destination left meanwhile; a final edit
// posted as a Publication that was not replayed is the final message itself.

// outcomeQueries are the queries of the outcome rules, the late Publication, the possible duplicate and the deleted
// Root message.
type outcomeQueries interface {
	RecordNotDelivered(ctx context.Context, arg dbgen.RecordNotDeliveredParams) (int64, error)
	RecordReplyNotDelivered(ctx context.Context, arg dbgen.RecordReplyNotDeliveredParams) (int64, error)
	MarkPossibleDuplicate(ctx context.Context, arg dbgen.MarkPossibleDuplicateParams) error
	GetLatestRepublishedAt(ctx context.Context, arg dbgen.GetLatestRepublishedAtParams) (time.Time, error)
	ResetForRepublish(ctx context.Context, arg dbgen.ResetForRepublishParams) (int64, error)
	MarkDeletedInMessenger(ctx context.Context, arg dbgen.MarkDeletedInMessengerParams) (int64, error)
	DropPendingReplies(ctx context.Context, arg dbgen.DropPendingRepliesParams) error
	DropPageReplies(ctx context.Context, arg dbgen.DropPageRepliesParams) ([]int64, error)
	SettleResolvedPublication(ctx context.Context, arg dbgen.SettleResolvedPublicationParams) error
	ReminderReached(ctx context.Context, arg dbgen.ReminderReachedParams) (bool, error)
	RecordThreadRef(ctx context.Context, arg dbgen.RecordThreadRefParams) error
}

// The texts an outcome without an error of its own records.
const (
	unknownText    = "unknown response"
	plainRejected  = "the messenger rejected the text without markup"
	repeatedPrefix = "unavailable after repeated failures: "
)

// after are the lines to log, and the Pages to settle, once the transaction that recorded them commits.
type after []func(ctx context.Context, log *logging.Logger)

func (a *after) add(f func(ctx context.Context, log *logging.Logger)) { *a = append(*a, f) }

func (a *after) run(ctx context.Context, log *logging.Logger) {
	for _, f := range *a {
		f(ctx, log)
	}
}

// failure is the masked error text of an outcome, or fallback when the adapter gave none.
func failure(out Outcome, fallback string) string {
	if out.Error == "" {
		return fallback
	}
	return string(out.Error)
}

// exhausted reports whether the Transient budget of delivery.transient_budget ran out: the attempts reached the
// attempt budget, or the first failure lies more than the time budget before now.
func exhausted(attempts int64, firstFailed pgtype.Timestamptz, now time.Time) bool {
	return attempts >= TransientBudgetAttempts || (firstFailed.Valid && now.Sub(firstFailed.Time) > TransientBudgetTime)
}

// TransientExhausted reports whether the Transient budget of delivery.transient_budget ran out after attempts failed
// attempts, the first of them at firstFailed, at now: the rule of the worker, which the gateway sender applies to calls
// (C-30.FR-4).
func TransientExhausted(attempts int64, firstFailed pgtype.Timestamptz, now time.Time) bool {
	return exhausted(attempts, firstFailed, now)
}

// backoff is the wait after the n-th Transient attempt: delivery.transient_backoff, exponential with equal jitter. The
// step doubles from TransientFirstStep up to TransientBackoffMax; the wait is half the step plus a random part of the
// other half, and never shorter than TransientFirstStep.
func (w *Worker) backoff(n int64) time.Duration {
	return TransientBackoff(n, w.Random)
}

// TransientBackoff is the wait after the n-th Transient attempt, delivery.transient_backoff, as the worker's backoff
// computes it; random is uniform in [0, 1), nil math/rand/v2. The gateway sender retries calls with it (C-30.FR-4).
func TransientBackoff(n int64, random func() float64) time.Duration {
	if random == nil {
		random = rand.Float64
	}
	step := TransientFirstStep
	for i := int64(1); i < n && step < TransientBackoffMax; i++ {
		step *= 2
	}
	step = min(step, TransientBackoffMax)
	return max(step/2+time.Duration(random()*float64(step/2)), TransientFirstStep)
}

// retryAfterEnd is the end of the wait a RetryAfter asks for from now, or, in a round, the end of the hold its gate
// keeps, as it was measured when the answer arrived, the same for the row that got the answer and for the rows it held.
func retryAfterEnd(out Outcome, now time.Time) time.Time {
	if !out.heldUntil.IsZero() {
		return out.heldUntil
	}
	return now.Add(out.RetryAfter)
}

// raiser is the Raiser of the Internal alerts of the Organization org.
func (w *Worker) raiser(org int64) *internalalerts.Raiser {
	return internalalerts.NewRaiser(org, w.RunbookBase)
}

// plain handles the outcome of a resend without markup. A second rejection is an unknown response.
func plain(out Outcome) Outcome {
	if out.Kind == OutcomeMarkupRejected {
		return Outcome{Kind: OutcomeUnknown, Error: outbound.Untrusted(failure(out, plainRejected)), Status: out.Status}
	}
	return out
}

// record records the outcome of a delivery's call in the transaction of q; recorded is false when the lease went to
// another replica meanwhile. rejected is the first answer of a call whose markup the messenger rejected.
//
// After every recorded outcome the secrets of the Destination are wiped when it is deleted and nothing of it is pending
// any more: the Destination may have been deleted while the call was in flight, whatever the call was, and the query
// changes nothing otherwise.
func (w *Worker) record(ctx context.Context, q queries, org int64, a attempt, c Call, out Outcome, rejected *Outcome,
	logs *after) (bool, error) {
	recorded, err := w.recordOutcome(ctx, q, org, a, c, out, logs)
	if err != nil || !recorded {
		return recorded, err
	}
	if sendsRequests(a.destination.Type) {
		if err := w.settleRequest(ctx, q, org, a.destination, a.group(), a.row.AlertGroupPublicID, out,
			w.Lease.Clocks.Business.Now().UTC(), logs); err != nil {
			return true, err
		}
	}
	if err := w.recordMarkup(ctx, q, org, a, rejected); err != nil {
		return true, err
	}
	return true, wipeSecrets(ctx, q, org, a.destination.ID, w.Lease.Clocks.Real.Now().UTC())
}

func (w *Worker) recordMarkup(ctx context.Context, q queries, org int64, a attempt, rejected *Outcome) error {
	if rejected == nil {
		return nil
	}
	return RecordEvent(ctx, q, org, Event{At: w.Lease.Clocks.Business.Now().UTC(),
		DestinationID: a.destination.ID, AlertGroupID: a.group(), StormID: a.storm(), Kind: EventMarkupRejected,
		Error: rejected.Error})
}

func (w *Worker) recordOutcome(ctx context.Context, q queries, org int64, a attempt, c Call, out Outcome,
	logs *after) (bool, error) {
	now := w.Lease.Clocks.Business.Now().UTC()
	id := a.row.ID
	if out.NotSent && out.TelegramAddressChanged {
		refresh, err := refreshTelegramAddress(ctx, q, org, id, a.destination)
		if err != nil {
			return false, err
		}
		if refresh {
			return w.retry(ctx, q, org, a, now.Add(TransientFirstStep), Outcome{}, now)
		}
		out.Kind = OutcomeUnknown
	}
	switch out.Kind {
	case OutcomeOK:
		if a.republish {
			return w.republished(ctx, q, org, a, out, now, logs)
		}
		if a.row.DesiredRetire && !a.replayed(out) {
			return w.retired(ctx, q, org, a, now, true, a.duplicate(out), nil, logs)
		}
		return w.delivered(ctx, q, org, a, c, out, now, logs)
	case OutcomeRetryAfter:
		until := retryAfterEnd(out, now)
		ok, err := w.retry(ctx, q, org, a, until.Add(TokenMargin), out, now)
		if err != nil || !ok {
			return ok, err
		}
		return true, holdBucket(ctx, q, org, a.destination, out, until)
	case OutcomeTransient:
		r, err := q.RecordDeliveryRetry(ctx, dbgen.RecordDeliveryRetryParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
			At: now.Add(w.backoff(a.row.Attempts + 1)), Counted: true, KeepStarted: a.keepStarted(out),
			ErrorClass: nonEmpty(errorClass(out.Kind)), Error: nonEmpty(string(out.Error)), Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("record the transient error: %w", err)
		}
		return true, w.transient(ctx, q, org, a.destination, a.row.DestinationHealth == healthBroken, r.Attempts,
			r.FirstFailedAt, out, now, logs)
	case OutcomeFatal:
		ok, err := w.retry(ctx, q, org, a, now, out, now)
		if err != nil || !ok {
			return ok, err
		}
		return true, breakDestination(ctx, q, w.raiser(org), org, a.destination, causeFatal,
			failure(out, "fatal error"), now, logs)
	case OutcomeGone:
		switch {
		case a.row.DesiredRetire:
			return w.retired(ctx, q, org, a, now, false, false, nil, logs)
		case a.publication, a.republish:
			return w.notDelivered(ctx, q, org, a, out, now, logs)
		}
		return true, rootGone(ctx, q, org, rootOf{delivery: id, group: a.group(), storm: a.storm(),
			destination: a.destination.ID, groupPublicID: a.row.AlertGroupPublicID,
			resolved:    a.row.GroupStatus == string(groups.StatusResolved),
			republished: a.row.RepublishedAfterDelete}, now)
	case OutcomeThreadLost:
		return w.retry(ctx, q, org, a, now.Add(TransientFirstStep), out, now)
	case OutcomeEditWindowClosed:
		if a.publication || a.republish || a.finalReply {
			return w.notDelivered(ctx, q, org, a, out, now, logs)
		}
		return w.editWindowClosed(ctx, q, org, a, now)
	default:
		return w.notDelivered(ctx, q, org, a, out, now, logs)
	}
}

// retired records the final edit of a delivery, made or found gone: the row is retired, with the final_edit delivery
// event when the edit was made, and a Broken Destination that a probe reached is healthy again. A final edit posted
// as a Publication that may show twice records the possible duplicate (duplicate), as delivered does. first, when
// set, records what the final edit came with before its delivery event: the republication past the edit window that
// posted it.
func (w *Worker) retired(ctx context.Context, q queries, org int64, a attempt, now time.Time, edited, duplicate bool,
	first func() error, logs *after) (bool, error) {
	if duplicate {
		// Before the row is retired, while the lease is still held.
		if err := q.MarkPossibleDuplicate(ctx, dbgen.MarkPossibleDuplicateParams{OrgID: org, ID: a.row.ID,
			Owner: w.Lease.Owner, Now: now}); err != nil {
			return false, fmt.Errorf("mark the possible duplicate: %w", err)
		}
	}
	_, err := q.RecordRetired(ctx, dbgen.RecordRetiredParams{OrgID: org, ID: a.row.ID, Owner: w.Lease.Owner, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the final edit: %w", err)
	}
	if err := hintGroup(ctx, q, org, a.row.AlertGroupPublicID); err != nil {
		return false, err
	}
	if duplicate {
		if err := duplicateRecorded(ctx, q, org, a.row, now, logs); err != nil {
			return false, err
		}
	}
	if err := released(ctx, q, org, a.row.ActualButtonKeyID.String, ""); err != nil {
		return false, err
	}
	if first != nil {
		if err := first(); err != nil {
			return false, err
		}
	}
	if edited {
		r := deliveryEvent(DeliveryFinalEdit)
		if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: a.destination.ID, AlertGroupID: a.group(),
			Kind: EventFinalEdit, Loudness: r.Loudness, Mentions: r.Mentions}); err != nil {
			return false, err
		}
	}
	if edited && a.row.DestinationHealth == healthBroken {
		return true, markBoundHealthy(ctx, q, w.raiser(org), org, a.destination, now, logs)
	}
	return true, nil
}

// delivered records a call the messenger accepted: the delivery event of a first Publication — storm_summary for a
// Storm summary — and of a late one, the Thread of a Telegram post — attached to its known copy or waiting for it,
// under the lock of the post — and the end of the Broken state of a Destination that a probe reached. A Publication of
// an Alert Group not yet marked published, or any later call while it is still unmarked, marks it once committed, at
// the delivery's published_at. For an Idempotent adapter it also stores the answer's `thread_ref` and records the
// possible duplicate of a retry after a started Publication that was not replayed, before its publication event.
func (w *Worker) delivered(ctx context.Context, q queries, org int64, a attempt, c Call, out Outcome, now time.Time,
	logs *after) (bool, error) {
	p, telegramPost := publicationPost(a, out.MessageID)
	if telegramPost {
		if err := lockPost(ctx, q, p); err != nil {
			return false, err
		}
	}
	key := buttonKeyOf(a.message)
	duplicate := a.duplicate(out)
	r, err := q.RecordDelivered(ctx, dbgen.RecordDeliveredParams{OrgID: org, ID: a.row.ID, Owner: w.Lease.Owner,
		Version: a.row.DesiredVersion, Hash: a.row.DesiredHash, MessageID: nonEmpty(out.MessageID),
		PublishedProfileHash:  a.publishedHash,
		TelegramChannelChatID: a.row.TelegramChannelChatID,
		MessageUrl:            nonEmpty(out.MessageURL), ThreadRef: nonEmpty(out.ThreadRef), Published: a.publication,
		Replayed: a.replayed(out), PossibleDuplicate: duplicate, ResponseValues: valuesJSON(out.Values),
		ButtonKeyID: nonEmpty(key), ActualStatus: nonEmpty(shownStatus(a.message)), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the delivered message: %w", err)
	}
	if out.PublishedProfile != nil && r.PublishedProfilePayload != nil && !bytes.Equal(r.PublishedProfilePayload, a.row.DesiredPayload) {
		if err := a.refreshPublishedProfile(ctx, q, org, r, *out.PublishedProfile, now); err != nil {
			return false, err
		}
	}
	if err := hintGroup(ctx, q, org, a.row.AlertGroupPublicID); err != nil {
		return false, err
	}
	if err := released(ctx, q, org, a.row.ActualButtonKeyID.String, key); err != nil {
		return false, err
	}
	if telegramPost {
		if err := publishedThread(ctx, q, org, a.row.ID, p, now); err != nil {
			return false, err
		}
	}
	if a.publication {
		if duplicate {
			if err := duplicateRecorded(ctx, q, org, a.row, now, logs); err != nil {
				return false, err
			}
		}
		kind := EventPublication
		if a.row.StormID.Valid {
			kind = EventStormSummary
		}
		if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: a.destination.ID, AlertGroupID: a.group(),
			StormID: a.storm(), Kind: kind, Loudness: c.Loudness, Mentions: c.Mentions}); err != nil {
			return false, err
		}
		if a.late {
			r := deliveryEvent(DeliveryLate)
			if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: a.destination.ID,
				AlertGroupID: a.group(), Kind: EventDeliveredLate, Loudness: r.Loudness}); err != nil {
				return false, err
			}
		}
		if err := recordMentions(ctx, q, org, a.destination, a.group(), a.storm(), asDelivered(a.resolved, out),
			MentionPage{}, now); err != nil {
			return false, err
		}
	}
	if a.row.GroupUnpublished && (a.publication || a.row.PublishedAt.Valid) {
		at := now
		if r.PublishedAt.Valid {
			at = r.PublishedAt.Time
		}
		logs.add(w.markPublished(a.row.AlertGroupID, at, !a.row.PublishedByConfiguration))
	}
	if a.row.DestinationHealth == healthBroken {
		return true, markBoundHealthy(ctx, q, w.raiser(org), org, a.destination, now, logs)
	}
	return true, nil
}

// A plan refreshed before getInfo was stored can now show different
// buttons. RecordDelivered still holds the row lock. Compare both plans
// for the same Quiet edit before making a configuration change due.
func (a attempt) refreshPublishedProfile(ctx context.Context, q queries, org int64, r dbgen.RecordDeliveredRow,
	target messages.ProfileRequest, now time.Time) error {
	shown, hash, changed := a.changedPublishedProfile(r.PublishedProfilePayload, target)
	if !changed {
		return nil
	}
	_, err := q.SetDesired(ctx, dbgen.SetDesiredParams{OrgID: org, ID: a.row.ID, DesiredText: shown.Text(),
		DesiredPayload: shown.StoredMessage(), DesiredHash: hash, ButtonKeyID: nonEmpty(buttonKeyOf(shown)),
		Urgent: r.Urgent, Quiet: true, ConfigurationOnly: true, Now: now})
	if err != nil {
		return fmt.Errorf("queue the refreshed Bridge profile: %w", err)
	}
	return nil
}

// Only a visible difference warrants an edit. If the refreshed plan
// cannot be read or projected, keep the successful POST and let the
// next render reconcile it.
func (a attempt) changedPublishedProfile(payload []byte, target messages.ProfileRequest) (Message, []byte, bool) {
	m, err := decode(payload)
	if err != nil || !m.HasProfile() || m.Kind != messages.KindRoot {
		return Message{}, nil, false
	}
	shown, hash, err := projectProfile(m, target)
	return shown, hash, err == nil && !bytes.Equal(hash, a.publishedHash)
}

// buttonKeyLockClass is the first key of the transaction advisory lock of a key that signed buttons (LockButtonKey).
const buttonKeyLockClass int32 = 0x6d75_0006

// released sends the organization hint when the outcome just recorded replaced the key old, which signed the buttons
// of the Root message before, with another one — after a rotation, the last re-signed message of the old key — and
// no delivery of an open Alert Group that is not deleted in the messenger, retired or withheld still carries old: the
// Keyring page then shows old as removable without a reload (C-20.FR-6). It takes the key's lock first, after the
// delivery row, so that of two outcomes that replace its last two carriers concurrently the later one sees the other
// committed.
func released(ctx context.Context, q queries, org int64, old, key string) error {
	if old == "" || old == key {
		return nil
	}
	if err := q.LockButtonKey(ctx, dbgen.LockButtonKeyParams{LockClass: buttonKeyLockClass, KeyID: old}); err != nil {
		return fmt.Errorf("lock the key %s: %w", old, err)
	}
	used, err := q.ButtonKeyInUse(ctx, dbgen.ButtonKeyInUseParams{OrgID: org, KeyID: old})
	if err != nil {
		return fmt.Errorf("look for the buttons of key %s: %w", old, err)
	}
	if used {
		return nil
	}
	return q.Notify(ctx, db.Hint{OrgID: org, Type: live.HintOrganization})
}

// markPublished marks, once the transaction that recorded a Publication of the Alert Group groupID at at committed,
// its first Publication, with whether it starts the Escalation chains — every Publication but one that a change of
// configuration released (published_by_configuration) — (C-17.FR-1, C-32.FR-5, D298): through the dispatcher in a
// transaction of its own, never inside the
// outcome's, which locks deliveries before alert_groups while the dispatcher locks them the other way round. A
// failure is logged; the next delivered call or event of the Alert Group marks it again while it is unmarked. The marks
// of the first Publications of one Alert Group in two Destinations may run at once, on two replicas or in one round's
// attempts: the first to lock the Alert Group dates the mark, by its Publication, and the other changes nothing.
func (w *Worker) markPublished(groupID int64, at time.Time, startsChains bool) func(ctx context.Context,
	log *logging.Logger) {
	return func(ctx context.Context, log *logging.Logger) {
		if w.Published == nil {
			return
		}
		if err := w.Published(ctx, groupID, at, startsChains); err != nil && ctx.Err() == nil {
			log.Log(ctx, logging.DeliveryWorkFailed, logging.F("work", "mark_published"),
				logging.F("error", err.Error()))
		}
	}
}

// retry schedules another attempt without charging the retry budget. An empty outcome cancels a prepared call
// and preserves any previous failure, so a later resolve still sees it. It returns false on lease loss.
func (w *Worker) retry(ctx context.Context, q queries, org int64, a attempt, at time.Time, out Outcome,
	now time.Time) (bool, error) {
	_, err := q.RecordDeliveryRetry(ctx, dbgen.RecordDeliveryRetryParams{OrgID: org, ID: a.row.ID,
		Owner: w.Lease.Owner, At: at, Cancelled: out.Kind == "", KeepStarted: a.keepStarted(out),
		ErrorClass: nonEmpty(errorClass(out.Kind)), Error: nonEmpty(string(out.Error)), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the %s outcome: %w", out.Kind, err)
	}
	return true, nil
}

// transient applies the Transient budget after a counted attempt: a Destination that is Broken already keeps the error
// as its reason; one whose budget ran out becomes Broken as unavailable.
func (w *Worker) transient(ctx context.Context, q queries, org int64, d Destination, broken bool, attempts int64,
	firstFailed pgtype.Timestamptz, out Outcome, now time.Time, logs *after) error {
	text := failure(out, "transient error")
	switch {
	case broken:
		return breakDestination(ctx, q, w.raiser(org), org, d, causeUnavailable, text, now, logs)
	case exhausted(attempts, firstFailed, now):
		return breakDestination(ctx, q, w.raiser(org), org, d, causeUnavailable, repeatedPrefix+text, now, logs)
	}
	return nil
}

// endClass is the last_error_class of an outcome that ends a delivery or a Thread reply as Not delivered: template_error
// for a request of an outgoing webhook whose template failed, unknown otherwise.
func endClass(k OutcomeKind) string {
	if k == OutcomeTemplateError {
		return string(OutcomeTemplateError)
	}
	return string(OutcomeUnknown)
}

// notDelivered ends a delivery as Not delivered with the error, records the not_delivered delivery event and logs it
// once the transaction commits (C-11.FR-10, AC-8, AC-13). A Publication of an Alert Group's Root message, a first one
// or one made again after its deletion, that ends so drops the replies of Pages that wait for it, and their Pages are
// settled once it committed (C-32.FR-10): a Page does not wait for the next change of the Alert Group.
func (w *Worker) notDelivered(ctx context.Context, q queries, org int64, a attempt, out Outcome, now time.Time,
	logs *after) (bool, error) {
	text := failure(out, unknownText)
	class := endClass(out.Kind)
	_, err := q.RecordNotDelivered(ctx, dbgen.RecordNotDeliveredParams{OrgID: org, ID: a.row.ID,
		Owner: w.Lease.Owner, ErrorClass: class, Error: text, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the delivery as not delivered: %w", err)
	}
	if err := hintGroup(ctx, q, org, a.row.AlertGroupPublicID); err != nil {
		return false, err
	}
	if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: a.destination.ID, AlertGroupID: a.group(),
		StormID: a.storm(), Kind: EventNotDelivered, ErrorClass: class,
		Error: outbound.Untrusted(text)}); err != nil {
		return false, err
	}
	logs.add(notDeliveredLine(a.destination.PublicID, a.row.AlertGroupPublicID, a.kind(), class))
	if !a.publication || a.group() == nil {
		return true, nil
	}
	pages, err := q.DropPageReplies(ctx, dbgen.DropPageRepliesParams{OrgID: org, DeliveryID: a.row.ID})
	if err != nil {
		return false, fmt.Errorf("drop the page replies of the root message not delivered: %w", err)
	}
	group := *a.group()
	logs.add(func(ctx context.Context, log *logging.Logger) {
		for _, id := range pages {
			if err := w.settlePage(ctx, org, group, id); err != nil && ctx.Err() == nil {
				log.Log(ctx, logging.DeliveryWorkFailed, logging.F("work", "page"), logging.F("error", err.Error()))
			}
		}
	})
	return true, nil
}

// notDeliveredLine is the delivery_not_delivered line of a delivery or a Thread reply.
func notDeliveredLine(destination, group, kind, class string) func(ctx context.Context, log *logging.Logger) {
	return func(ctx context.Context, log *logging.Logger) {
		log.Log(ctx, logging.DeliveryNotDelivered, logging.F("destination", destination),
			logging.F("group", group), logging.F("kind", kind), logging.F("error_class", class))
	}
}

// settleRequest records, in the transaction of q, what a request of the outgoing webhook d about the Alert Group
// group (public_id groupPublicID; nil and empty for a Storm summary) came to beyond its outcome (C-15.FR-4, FR-7): a
// system entry template_value_missing per extraction rule that found nothing, written through groups; for a request
// whose template failed, the Destination's template error and MusterTemplateError when none is recorded yet and, once
// committed, muster_template_errors_total and the webhook_template_failed line; for one that rendered, the end of the
// template error and of MusterTemplateError.
func (w *Worker) settleRequest(ctx context.Context, q queries, org int64, d Destination, group *int64,
	groupPublicID string, out Outcome, now time.Time, logs *after) error {
	for _, rule := range out.Missing {
		logs.add(func(ctx context.Context, log *logging.Logger) {
			log.Log(ctx, logging.WebhookValueMissing, logging.F("destination", d.PublicID),
				logging.F("group", groupPublicID), logging.F("rule", rule))
		})
		if group == nil {
			continue // a Storm summary has no Timeline
		}
		if err := q.RecordSystemEntry(ctx, groups.SystemEntry{OrgID: org, AlertGroupID: *group, At: now,
			System: groups.SystemTemplateValueMissing, Detail: rule}); err != nil {
			return err
		}
	}
	if group != nil && len(out.Missing) > 0 {
		if err := hintGroup(ctx, q, org, groupPublicID); err != nil {
			return err
		}
	}
	raiser := w.raiser(org)
	switch {
	case out.Kind == OutcomeTemplateError:
		text := failure(out, "the request template failed")
		rows, err := q.SetDestinationTemplateError(ctx, dbgen.SetDestinationTemplateErrorParams{OrgID: org, ID: d.ID,
			Now: now, Error: text})
		if err != nil {
			return fmt.Errorf("record the template error of destination %s: %w", d.PublicID, err)
		}
		if len(rows) > 0 {
			if err := raiser.RaiseFor(ctx, q, now, internalalerts.TemplateError, internalalerts.EntityDestination,
				internalalerts.Entity{ID: rows[0].PublicID, Name: rows[0].Name},
				map[string]string{"template": messages.TemplateWebhookRequest}); err != nil {
				return fmt.Errorf("raise MusterTemplateError of %s: %w", d.PublicID, err)
			}
			if err := q.Notify(ctx, db.Hint{OrgID: org, Type: hintDestination, ID: d.PublicID}); err != nil {
				return err
			}
		}
		request := out.Request
		logs.add(func(ctx context.Context, log *logging.Logger) {
			metrics.TemplateErrors.With("", d.PublicID, messages.TemplateWebhookRequest).Inc()
			log.Log(ctx, logging.WebhookTemplateFailed, logging.F("destination", d.PublicID),
				logging.F("group", groupPublicID), logging.F("request", request), logging.F("error", text))
		})
	case out.Rendered:
		ids, err := q.ClearDestinationTemplateError(ctx, dbgen.ClearDestinationTemplateErrorParams{OrgID: org,
			ID: d.ID})
		if err != nil {
			return fmt.Errorf("clear the template error of destination %s: %w", d.PublicID, err)
		}
		if len(ids) == 0 {
			return nil
		}
		if err := raiser.ResolveFor(ctx, q, now, internalalerts.TemplateError, internalalerts.EntityDestination,
			ids[0]); err != nil {
			return fmt.Errorf("resolve MusterTemplateError of %s: %w", d.PublicID, err)
		}
		return q.Notify(ctx, db.Hint{OrgID: org, Type: hintDestination, ID: d.PublicID})
	}
	return nil
}

// recordReply records the outcome of a Thread reply's call in the transaction of q, by the rules above, then what it
// did to a Telegram Thread; lost is the first answer of a reply whose Thread was lost. The reply's delivery is locked
// first, as a Root message found deleted changes the delivery after the reply. ended says whether the reply ended,
// sent or Not delivered, under this replica's lease.
func (w *Worker) recordReply(ctx context.Context, q queries, org int64, a replyAttempt, out Outcome,
	rejected, lost *Outcome, logs *after) (bool, error) {
	if err := lockReplyDelivery(ctx, q, org, a.row.ID); err != nil {
		return false, err
	}
	thread := changesThread(a, out, lost)
	var th dbgen.LockDeliveryThreadRow
	if thread || out.ThreadOpened {
		var err error
		if th, err = lockThread(ctx, q, org, a); err != nil {
			return false, err
		}
	}
	if out.ThreadOpened {
		// "open thread" ran whatever the reply after it came to: it does not run again for this Root message.
		if err := q.RecordThreadOpened(ctx, dbgen.RecordThreadOpenedParams{OrgID: org, ID: a.row.DeliveryID,
			ResponseValues: valuesJSON(out.Values), PublishedAt: a.row.PublishedAt.Time,
			Now: w.Lease.Clocks.Business.Now().UTC()}); err != nil {
			return false, fmt.Errorf("record the opened thread: %w", err)
		}
	}
	rec, err := w.recordReplyOutcome(ctx, q, org, a, out, logs)
	if err != nil || rec == replyNotRecorded {
		return false, err
	}
	ended := rec == replyDone
	if sendsRequests(a.destination.Type) {
		group := a.row.AlertGroupID
		if err := w.settleRequest(ctx, q, org, a.destination, &group, a.row.AlertGroupPublicID, out,
			w.Lease.Clocks.Business.Now().UTC(), logs); err != nil {
			return false, err
		}
	}
	if thread {
		if err := w.recordThread(ctx, q, org, a, th, out, lost, w.Lease.Clocks.Business.Now().UTC()); err != nil {
			return false, err
		}
	}
	return ended, w.replyMarkup(ctx, q, org, a, rejected)
}

// A dropped reply cannot be sent again, but the messenger already reported these refusals.
// Leave the reply alone and only invalidate the target that actually disappeared.
func (w *Worker) recordRefusals(ctx context.Context, org int64, a replyAttempt, rejected, lost *Outcome) error {
	if lost == nil && rejected == nil {
		return nil
	}
	return w.Store.inTx(ctx, func(q queries) error {
		if lost != nil {
			th, err := lockThread(ctx, q, org, a)
			if err != nil {
				return err
			}
			if th.ThreadState == threadAttached || th.ThreadChainLastID.String == a.row.ThreadChainLastID.String {
				if err := w.recordThread(ctx, q, org, a, th, *lost, lost, w.Lease.Clocks.Business.Now().UTC()); err != nil {
					return err
				}
			}
		}
		return w.replyMarkup(ctx, q, org, a, rejected)
	})
}

func (w *Worker) replyMarkup(ctx context.Context, q queries, org int64, a replyAttempt, rejected *Outcome) error {
	if rejected == nil {
		return nil
	}
	return RecordEvent(ctx, q, org, Event{At: w.Lease.Clocks.Business.Now().UTC(),
		DestinationID: a.destination.ID, AlertGroupID: &a.row.AlertGroupID, Kind: EventMarkupRejected,
		Error: rejected.Error, Detail: map[string]any{"kind": kindReply}})
}

// replyRecord is what recordReplyOutcome did with a Thread reply.
type replyRecord int

const (
	// replyNotRecorded: the lease went to another replica, which records the reply instead.
	replyNotRecorded replyRecord = iota
	// replyAgain: the reply is attempted again, or waits for its Root message.
	replyAgain
	// replyDone: the reply ended, sent or Not delivered.
	replyDone
)

func (w *Worker) recordReplyOutcome(ctx context.Context, q queries, org int64, a replyAttempt, out Outcome,
	logs *after) (replyRecord, error) {
	now := w.Lease.Clocks.Business.Now().UTC()
	id := a.row.ID
	if out.NotSent && out.TelegramAddressChanged {
		refresh, err := refreshTelegramAddress(ctx, q, org, a.row.DeliveryID, a.destination)
		if err != nil {
			return replyNotRecorded, err
		}
		if refresh {
			if _, ok, err := w.retryReply(ctx, q, org, id, now.Add(TransientFirstStep), false, Outcome{}, now); err != nil || !ok {
				return replyNotRecorded, err
			}
			return replyAgain, nil
		}
		out.Kind = OutcomeUnknown
	}
	switch out.Kind {
	case OutcomeOK:
		n, err := q.RecordReplySent(ctx, dbgen.RecordReplySentParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
			MessageID: nonEmpty(out.MessageID), ButtonKeyID: nonEmpty(buttonKeyOf(a.message)),
			TelegramDiscussionChatID: a.row.TelegramDiscussionChatID, PagedUserIds: a.reached(out), Now: now})
		if err != nil {
			return replyNotRecorded, fmt.Errorf("record the sent thread reply: %w", err)
		}
		// Under the lease only, so that a reply another replica sends again records its Mentions once.
		if n == 1 {
			// A Page names its Team mention or everyone by no entry of the Destination: one left out for length names
			// the Page instead (a.page).
			group := a.row.AlertGroupID
			if err := recordMentions(ctx, q, org, a.destination, &group, nil, asDelivered(a.resolved, out), a.page,
				now); err != nil {
				return replyNotRecorded, err
			}
		}
		if out.ThreadRef == "" {
			return replyDone, nil
		}
		// The bridge's thread_ref goes with the next reply under the same Root message (C-22.FR-6).
		if err := q.RecordThreadRef(ctx, dbgen.RecordThreadRefParams{OrgID: org, ID: a.row.DeliveryID,
			ThreadRef: out.ThreadRef, MessageID: a.row.MessageID.String, Now: now}); err != nil {
			return replyNotRecorded, fmt.Errorf("record the thread_ref of the thread reply: %w", err)
		}
		return replyDone, nil
	case OutcomeRetryAfter:
		until := retryAfterEnd(out, now)
		if _, ok, err := w.retryReply(ctx, q, org, id, until.Add(TokenMargin), false, out, now); err != nil || !ok {
			return replyNotRecorded, err
		}
		return replyAgain, holdBucket(ctx, q, org, a.destination, out, until)
	case OutcomeTransient:
		r, ok, err := w.retryReply(ctx, q, org, id, now.Add(w.backoff(a.row.Attempts+1)), true, out, now)
		if err != nil || !ok {
			return replyNotRecorded, err
		}
		return replyAgain, w.transient(ctx, q, org, a.destination, false, r.Attempts, r.FirstFailedAt, out, now,
			logs)
	case OutcomeFatal:
		if _, ok, err := w.retryReply(ctx, q, org, id, now, false, out, now); err != nil || !ok {
			return replyNotRecorded, err
		}
		return replyAgain, breakDestination(ctx, q, w.raiser(org), org, a.destination, causeFatal,
			failure(out, "fatal error"), now, logs)
	case OutcomeGone:
		// The reply waits for the Root message published again, or is dropped with the rest of its Thread.
		if err := q.RescheduleReply(ctx, dbgen.RescheduleReplyParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
			At: now}); err != nil {
			return replyNotRecorded, fmt.Errorf("release the thread reply: %w", err)
		}
		group := a.row.AlertGroupID
		return replyAgain, rootGone(ctx, q, org, rootOf{delivery: a.row.DeliveryID, group: &group,
			destination: a.destination.ID, groupPublicID: a.row.AlertGroupPublicID,
			resolved:    a.row.Status == string(groups.StatusResolved),
			republished: a.row.RepublishedAfterDelete}, now)
	case OutcomeThreadLost:
		if _, ok, err := w.retryReply(ctx, q, org, id, now.Add(TransientFirstStep), false, out, now); err != nil ||
			!ok {
			return replyNotRecorded, err
		}
		return replyAgain, nil
	default:
		text := failure(out, unknownText)
		class := endClass(out.Kind)
		_, err := q.RecordReplyNotDelivered(ctx, dbgen.RecordReplyNotDeliveredParams{OrgID: org, ID: id,
			Owner: w.Lease.Owner, ErrorClass: class, Error: text})
		if errors.Is(err, pgx.ErrNoRows) {
			return replyNotRecorded, nil
		}
		if err != nil {
			return replyNotRecorded, fmt.Errorf("record the thread reply as not delivered: %w", err)
		}
		if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: a.destination.ID,
			AlertGroupID: &a.row.AlertGroupID, Kind: EventNotDelivered, ErrorClass: class,
			Error: outbound.Untrusted(text), Detail: map[string]any{"kind": kindReply, "event": a.row.Event}}); err != nil {
			return replyNotRecorded, err
		}
		logs.add(notDeliveredLine(a.destination.PublicID, a.row.AlertGroupPublicID, kindReply, class))
		return replyDone, nil
	}
}

// retryReply records an outcome of a Thread reply retried at at; ok is false when the lease went to another replica.
func (w *Worker) retryReply(ctx context.Context, q queries, org, id int64, at time.Time, counted bool, out Outcome,
	now time.Time) (dbgen.RecordReplyRetryRow, bool, error) {
	r, err := q.RecordReplyRetry(ctx, dbgen.RecordReplyRetryParams{OrgID: org, ID: id, Owner: w.Lease.Owner, At: at,
		Counted: counted, ErrorClass: nonEmpty(errorClass(out.Kind)), Error: nonEmpty(string(out.Error)), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("record the %s outcome of the thread reply: %w", out.Kind, err)
	}
	return r, true, nil
}
