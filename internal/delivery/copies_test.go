// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
)

// The copy buffer of the fake database: telegram_post_copies by Connection, channel and post.
type (
	copyKey  struct{ conn, channel, post int64 }
	fakeCopy struct {
		org, discussion, copyID int64
		learnedFrom             string
		received                time.Time
	}
)

func (f *fakeDB) LockPostCopy(_ context.Context, arg dbgen.LockPostCopyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockPostCopy"); err != nil {
		return err
	}
	if arg.LockClass != 0x6d75_0003 {
		return errors.New("wrong lock class")
	}
	f.postLocks = append(f.postLocks, copyKey{arg.ConnectionID, arg.ChannelChatID, arg.ChannelMessageID})
	return nil
}

func (f *fakeDB) InsertPostCopy(_ context.Context, arg dbgen.InsertPostCopyParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertPostCopy"); err != nil {
		return err
	}
	var matched bool
	for _, ds := range f.dests {
		if ds.typ == delivery.TypeTelegram && ds.connection != nil && *ds.connection == arg.ConnectionID && ds.tgChannel != nil && *ds.tgChannel == arg.ChannelChatID && ds.tgGroup != nil && *ds.tgGroup == arg.DiscussionChatID {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	k := copyKey{arg.ConnectionID, arg.ChannelChatID, arg.ChannelMessageID}
	if old := f.copies[k]; old == nil || old.org == arg.OrgID && old.discussion != arg.DiscussionChatID {
		f.copies[k] = &fakeCopy{org: arg.OrgID, discussion: arg.DiscussionChatID, copyID: arg.CopyMessageID,
			learnedFrom: arg.LearnedFrom, received: arg.Now}
	}
	return nil
}

func (f *fakeDB) GetPostCopy(_ context.Context, arg dbgen.GetPostCopyParams) (dbgen.GetPostCopyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetPostCopy"); err != nil {
		return dbgen.GetPostCopyRow{}, err
	}
	c := f.copies[copyKey{arg.ConnectionID, arg.ChannelChatID, arg.ChannelMessageID}]
	if c == nil || c.org != arg.OrgID {
		return dbgen.GetPostCopyRow{}, pgx.ErrNoRows
	}
	return dbgen.GetPostCopyRow{DiscussionChatID: c.discussion, CopyMessageID: c.copyID}, nil
}

// telegramPostOf reports whether the delivery d is to a Telegram Destination of the Connection with the channel and
// whose Root message is the post; f.mu is held.
func (f *fakeDB) telegramPostOf(d *fakeDelivery, conn, channel int64, post string) (*fakeDest, bool) {
	ds := f.dests[d.dest]
	return ds, !d.wrongChannel(ds) && ds.typ == delivery.TypeTelegram && ds.connection != nil && *ds.connection == conn &&
		ds.tgChannel != nil && *ds.tgChannel == channel && d.messageID != nil && *d.messageID == post
}

func (f *fakeDB) AttachCopy(_ context.Context, arg dbgen.AttachCopyParams) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("AttachCopy"); err != nil {
		return nil, err
	}
	var out []string
	for _, d := range f.deliveries {
		ds, ok := f.telegramPostOf(d, arg.ConnectionID, arg.ChannelChatID, arg.MessageID)
		if !ok || ds.tgGroup == nil || *ds.tgGroup != arg.DiscussionChatID || d.group == 0 ||
			!d.changedDiscussion(ds) && (d.threadState == "attached" || (d.anchorID != nil && *d.anchorID == arg.CopyMessageID)) {
			continue
		}
		d.tgPostChannel, d.tgThreadGroup = arg.ChannelChatID, arg.DiscussionChatID
		d.threadState, d.anchorID, d.chainLastID, d.updated = "attached", at2(arg.CopyMessageID), nil, arg.Now
		out = append(out, f.groups[d.group].publicID)
	}
	return out, nil
}

func (f *fakeDB) WakeCopyReplies(_ context.Context, arg dbgen.WakeCopyRepliesParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("WakeCopyReplies"); err != nil {
		return 0, err
	}
	var n int64
	for _, r := range f.replies {
		d := f.delivery(r.delivery)
		if ds, ok := f.telegramPostOf(d, arg.ConnectionID, arg.ChannelChatID, arg.MessageID); !ok || ds.tgGroup == nil || *ds.tgGroup != arg.DiscussionChatID ||
			d.threadState != "attached" || r.state != "pending" || !r.next.After(arg.Now) || r.errorClass != nil {
			continue
		}
		r.next = arg.Now
		n++
	}
	return n, nil
}

func (f *fakeDB) LockDeliveryThread(_ context.Context, arg dbgen.LockDeliveryThreadParams) (
	dbgen.LockDeliveryThreadRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockDeliveryThread"); err != nil {
		return dbgen.LockDeliveryThreadRow{}, err
	}
	d := f.delivery(arg.ID)
	if d == nil {
		return dbgen.LockDeliveryThreadRow{}, pgx.ErrNoRows
	}
	ds := f.dests[d.dest]
	return dbgen.LockDeliveryThreadRow{ChangedDiscussion: d.changedDiscussion(ds), WrongTelegramChannel: d.wrongChannel(ds), ConnectionID: nullInt(ds.connection), TelegramChannelChatID: nullInt(ds.tgChannel), TelegramDiscussionChatID: nullInt(ds.tgGroup), ThreadState: d.threadState, ThreadAnchorID: txt(d.anchorID),
		ThreadChainLastID: txt(d.chainLastID), MessageID: txt(d.messageID)}, nil
}

func (f *fakeDB) SetThread(_ context.Context, arg dbgen.SetThreadParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetThread"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d != nil {
		d.tgThreadGroup = arg.DiscussionChatID
		d.threadState, d.anchorID, d.chainLastID, d.updated = arg.ThreadState, strOf(arg.AnchorID),
			strOf(arg.ChainLastID), arg.Now
	}
	return nil
}

func (f *fakeDB) PrunePostCopies(_ context.Context, arg dbgen.PrunePostCopiesParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("PrunePostCopies"); err != nil {
		return 0, err
	}
	var n int64
	for k, c := range f.copies {
		if n < int64(arg.BatchSize) && c.org == arg.OrgID && c.received.Before(arg.Before) {
			delete(f.copies, k)
			n++
		}
	}
	return n, nil
}

// The Telegram fixtures: Destination 13 through Connection 5, its channel and discussion group, the post that its
// Publication creates and the post's automatic copy.
const (
	destTG    = 13
	tgChannel = int64(-1001000000001)
	tgGroup   = int64(-1001000000002)
	tgPost    = "501"
	tgCopy    = int64(9001)
)

// telegramEnv is an env whose Route delivers to the Telegram Destination only, whose Publications answer the post
// tgPost.
func telegramEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	conn, channel, group := int64(connID), tgChannel, tgGroup
	e.db.dests[destTG] = &fakeDest{id: destTG, publicID: "DSAAAAAAAAAA13", name: "alerts", typ: delivery.TypeTelegram,
		connection: &conn, health: "healthy", limit: 600, per: 60, tgChannel: &channel, tgGroup: &group}
	e.db.routeDests[routeID] = []int64{destTG}
	e.w.Adapters[delivery.TypeTelegram] = e.rec
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK,
		MessageID: tgPost}})
	return e
}

// publish publishes the Alert Group in the Telegram Destination and forgets the calls.
func (e *env) publish(t *testing.T) *fakeDelivery {
	t.Helper()
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.round(t)
	d := e.only(t)
	if d.messageID == nil || *d.messageID != tgPost {
		t.Fatalf("publication %+v", d)
	}
	e.rec.Reset()
	return d
}

// learn is LearnCopy of the copy of tgPost.
func (e *env) learn(t *testing.T, copyID int64, from string) {
	t.Helper()
	if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel,
		PostID: 501, DiscussionChatID: tgGroup, CopyID: copyID, LearnedFrom: from}); err != nil {
		t.Fatal(err)
	}
}

// newAlerts queues the Thread reply of new Alerts in the firing Alert Group.
func (e *env) newAlerts(t *testing.T, seq int64, fp string) {
	t.Helper()
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, alertsAdded(seq, groups.StatusFiring, fp))
}

func (e *env) threadEvents() int {
	n := 0
	for _, ev := range e.db.events {
		if ev.Kind == string(delivery.EventThreadNotAttached) {
			n++
		}
	}
	return n
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// TestCopyBeforePublication is C-14.FR-3: a copy learned before the Publication completes attaches the Thread when
// the Publication is recorded, under the lock of the post taken before the delivery is recorded; the reply goes to the
// copy.
func TestCopyBeforePublication(t *testing.T) {
	e := telegramEnv(t)
	e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
	if c := e.db.copies[copyKey{connID, tgChannel, 501}]; c == nil || c.copyID != tgCopy ||
		c.learnedFrom != "automatic_forward" || c.discussion != tgGroup || !c.received.Equal(business0) {
		t.Fatalf("buffered %+v", c)
	}
	d := e.publish(t)
	if d.threadState != "attached" || str(d.anchorID) != "9001" || len(e.db.postLocks) != 2 {
		t.Fatalf("thread %s %s, locks %v", d.threadState, str(d.anchorID), e.db.postLocks)
	}
	e.newAlerts(t, 2, "fp2")
	e.round(t)
	r := e.replies()
	if len(r) != 1 || r[0].Root != (delivery.Root{MessageID: tgPost, ThreadAnchorID: "9001"}) {
		t.Fatalf("replies %+v", r)
	}
	if e.threadEvents() != 0 {
		t.Errorf("a thread_not_attached event")
	}
}

// TestCopyAfterPublication is C-14.FR-3: a Publication without a known copy waits for it; the reply that comes due
// waits up to telegram.copy_wait, and the copy learned meanwhile attaches the Thread, makes the reply due at once and
// wakes the workers; the reply goes to the copy.
func TestCopyAfterPublication(t *testing.T) {
	e := telegramEnv(t)
	d := e.publish(t)
	if d.threadState != "waiting_for_copy" || d.anchorID != nil {
		t.Fatalf("thread %s", d.threadState)
	}
	e.business.Set(business0.Add(5 * time.Second))
	e.newAlerts(t, 2, "fp2")
	e.round(t)
	r := e.db.replies[0]
	if len(e.replies()) != 0 || !r.next.Equal(business0.Add(delivery.CopyWait)) || r.owner != "" {
		t.Fatalf("the reply did not wait: %+v %+v", e.replies(), r)
	}
	notified, hints := e.db.notified, len(e.db.hints)
	e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
	if d.threadState != "attached" || str(d.anchorID) != "9001" || !r.next.Equal(business0.Add(5*time.Second)) ||
		e.db.notified != notified+1 || len(e.db.hints) != hints+1 || e.db.hints[hints].ID != "AGAAAAAAAAAA21" {
		t.Fatalf("after the copy: %s %s %v notified %d hints %v", d.threadState, str(d.anchorID), r.next,
			e.db.notified, e.db.hints)
	}
	e.round(t)
	if got := e.replies(); len(got) != 1 || got[0].Root.ThreadAnchorID != "9001" {
		t.Fatalf("replies %+v", got)
	}
	// Learning it again changes nothing and wakes nobody.
	e.learn(t, tgCopy, delivery.LearnedFromComment)
	if e.db.notified != notified+1 {
		t.Errorf("a second wake")
	}
}

// TestCopyLookedUpByReply is C-14.FR-3: a copy buffered whose attachment the Publication missed is found by the due
// Thread reply, under the lock of the post, which attaches the Thread before it replies to the copy.
func TestCopyLookedUpByReply(t *testing.T) {
	e := telegramEnv(t)
	d := e.publish(t)
	e.db.copies[copyKey{connID, tgChannel, 501}] = &fakeCopy{org: orgID, discussion: tgGroup, copyID: tgCopy}
	e.newAlerts(t, 2, "fp2")
	e.round(t)
	if r := e.replies(); len(r) != 1 || r[0].Root.ThreadAnchorID != "9001" || d.threadState != "attached" {
		t.Fatalf("replies %+v, thread %s", r, d.threadState)
	}
	// A copy in another discussion group is not this Thread's.
	e2 := telegramEnv(t)
	d2 := e2.publish(t)
	e2.db.copies[copyKey{connID, tgChannel, 501}] = &fakeCopy{org: orgID, discussion: -42, copyID: tgCopy}
	e2.business.Set(business0.Add(delivery.CopyWait))
	e2.newAlerts(t, 2, "fp2")
	e2.round(t)
	if r := e2.replies(); len(r) != 1 || r[0].Root != (delivery.Root{MessageID: tgPost}) ||
		d2.threadState != "unattached" {
		t.Fatalf("replies %+v, thread %s", r, d2.threadState)
	}
}

// TestLearnCopyRules: a copy that names no post is refused; the first copy learned wins; a copy in another discussion
// group, or of a Destination whose channel is not known, attaches nothing; and a Mattermost reply is untouched.
func TestLearnCopyRules(t *testing.T) {
	e := telegramEnv(t)
	for _, c := range []delivery.Copy{
		{ChannelChatID: tgChannel, PostID: 1, DiscussionChatID: tgGroup, CopyID: 2, LearnedFrom: "comment"},
		{ConnectionID: connID, PostID: 1, DiscussionChatID: tgGroup, CopyID: 2, LearnedFrom: "comment"},
		{ConnectionID: connID, ChannelChatID: tgChannel, DiscussionChatID: tgGroup, CopyID: 2, LearnedFrom: "comment"},
		{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 1, CopyID: 2, LearnedFrom: "comment"},
		{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 1, DiscussionChatID: tgGroup, LearnedFrom: "comment"},
		{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 1, DiscussionChatID: tgGroup, CopyID: 2},
	} {
		if err := e.svc.LearnCopy(t.Context(), c); err == nil {
			t.Errorf("%+v was learned", c)
		}
	}
	d := e.publish(t)
	e.learn(t, 77, delivery.LearnedFromComment)
	e.learn(t, 78, delivery.LearnedFromAutomaticForward)
	if c := e.db.copies[copyKey{connID, tgChannel, 501}]; c.copyID != 77 || str(d.anchorID) != "77" {
		t.Fatalf("copy %+v anchor %s", c, str(d.anchorID))
	}
	other := telegramEnv(t)
	od := other.publish(t)
	if err := other.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel,
		PostID: 501, DiscussionChatID: -42, CopyID: 5, LearnedFrom: "comment"}); err != nil || od.threadState != "waiting_for_copy" {
		t.Fatalf("another group attached: %v %s", err, od.threadState)
	}
	// A Destination whose channel is not known yet publishes without a Thread state, and its replies go unattached
	// once telegram.copy_wait is over.
	unknown := telegramEnv(t)
	unknown.db.dests[destTG].tgChannel = nil
	ud := unknown.publish(t)
	if ud.threadState != "none" {
		t.Fatalf("thread %s", ud.threadState)
	}
	unknown.business.Set(business0.Add(delivery.CopyWait))
	unknown.newAlerts(t, 2, "fp2")
	unknown.round(t)
	if r := unknown.replies(); len(r) != 1 || r[0].Root != (delivery.Root{MessageID: tgPost}) ||
		ud.threadState != "unattached" {
		t.Fatalf("replies %+v thread %s", r, ud.threadState)
	}
	// Mattermost replies keep their Root message only and never touch the Thread state.
	mm := published(t)
	mm.enqueue(t, mm.group(groups.StatusFiring, "a"), groups.System, alertsAdded(2, groups.StatusFiring, "fp"))
	mm.round(t)
	if r := mm.replies(); len(r) != 1 || r[0].Root != (delivery.Root{MessageID: "m1"}) ||
		mm.only(t).threadState != "none" || mm.db.calls["LockDeliveryThread"] != 0 {
		t.Fatalf("mattermost %+v", r)
	}
}

// TestPrunePostCopies: copies received more than a day ago are deleted in batches; running it twice deletes nothing
// more.
func TestPrunePostCopies(t *testing.T) {
	e := telegramEnv(t)
	for i, age := range []time.Duration{25 * time.Hour, 24*time.Hour + time.Second, 23 * time.Hour} {
		e.db.copies[copyKey{connID, tgChannel, int64(i + 1)}] = &fakeCopy{org: orgID, received: business0.Add(-age)}
	}
	e.db.copies[copyKey{connID, tgChannel, 9}] = &fakeCopy{org: orgID + 1, received: business0.Add(-48 * time.Hour)}
	if n, err := e.svc.PrunePostCopies(t.Context(), business0, 1); err != nil || n != 1 {
		t.Fatalf("first batch %d %v", n, err)
	}
	if n, err := e.svc.PrunePostCopies(t.Context(), business0, 10); err != nil || n != 1 || len(e.db.copies) != 2 {
		t.Fatalf("second batch %d %v %d", n, err, len(e.db.copies))
	}
	if n, err := e.svc.PrunePostCopies(t.Context(), business0, 10); err != nil || n != 0 {
		t.Fatalf("again %d %v", n, err)
	}
	e.db.fail["PrunePostCopies"] = errBoom
	if _, err := e.svc.PrunePostCopies(t.Context(), business0, 10); !errors.Is(err, errBoom) {
		t.Fatalf("failure %v", err)
	}
}

// TestCopyFailures: a failed query of the copy buffer or of a Thread fails the learning, the Publication's record,
// the preparation or the record of a reply, which are retried.
func TestCopyFailures(t *testing.T) {
	for _, name := range []string{"LockPostCopy", "InsertPostCopy", "GetPostCopy", "AttachCopy", "Notify",
		"WakeCopyReplies", "NotifyDelivery"} {
		e := telegramEnv(t)
		d := e.publish(t)
		e.business.Set(business0.Add(time.Second))
		e.newAlerts(t, 2, "fp2")
		e.round(t)
		e.db.fail[name] = errBoom
		if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel,
			PostID: 501, DiscussionChatID: tgGroup, CopyID: tgCopy,
			LearnedFrom: delivery.LearnedFromComment}); !errors.Is(err, errBoom) {
			t.Errorf("%s: LearnCopy = %v (%s)", name, err, d.threadState)
		}
	}
	for _, name := range []string{"LockPostCopy", "GetPostCopy", "SetThread"} {
		e := telegramEnv(t)
		e.db.fail[name] = errBoom
		e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
		e.round(t)
		if !strings.Contains(e.log.String(), "boom") {
			t.Errorf("%s: publication %s\n%s", name, e.only(t).state, e.log)
		}
	}
	for _, name := range []string{"LockPostCopy", "LockDeliveryThread", "GetPostCopy", "SetThread"} {
		e := telegramEnv(t)
		e.publish(t)
		e.db.copies[copyKey{connID, tgChannel, 501}] = &fakeCopy{org: orgID, discussion: tgGroup, copyID: tgCopy}
		e.newAlerts(t, 2, "fp2")
		e.db.fail[name] = errBoom
		e.round(t)
		if len(e.replies()) != 0 || !strings.Contains(e.log.String(), "boom") {
			t.Errorf("%s: replies %+v", name, e.replies())
		}
	}
	for _, name := range []string{"LockDeliveryThread", "SetThread", "InsertDeliveryEvent", "Notify"} {
		e := telegramEnv(t)
		d := e.publish(t)
		e.business.Set(business0.Add(delivery.CopyWait))
		e.newAlerts(t, 2, "fp2")
		e.db.before["RenewReplyLease"] = func() { e.db.fail[name] = errBoom }
		e.round(t)
		if d.threadState == "unattached" && name != "InsertDeliveryEvent" && name != "Notify" ||
			!strings.Contains(e.log.String(), "boom") {
			t.Errorf("%s: thread %s\n%s", name, d.threadState, e.log)
		}
	}
}

func TestTelegramMatchingCopyAfterForeign(t *testing.T) {
	for _, before := range []bool{true, false} {
		e := telegramEnv(t)
		var d *fakeDelivery
		if !before {
			d = e.publish(t)
		}
		foreign := delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 501, DiscussionChatID: -42, CopyID: 501, LearnedFrom: delivery.LearnedFromAutomaticForward}
		if err := e.svc.LearnCopy(t.Context(), foreign); err != nil {
			t.Fatal(err)
		}
		e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
		if before {
			d = e.publish(t)
		}
		e.learn(t, tgCopy+1, delivery.LearnedFromComment)
		if d.threadState != "attached" || str(d.anchorID) != "9001" {
			t.Errorf("before publication %v: %s anchor %s, want first matching copy 9001", before, d.threadState, str(d.anchorID))
		}
	}
}

func TestTelegramChangedDiscussion(t *testing.T) {
	e := telegramEnv(t)
	d := e.publish(t)
	e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
	// A save invalidates the anchors at read time, with the old automatic
	// forward still buffered. A reply starts a chain in the new chat.
	change := func(id int64) {
		e.db.mu.Lock()
		defer e.db.mu.Unlock()
		e.db.dests[destTG].tgGroup = &id

	}
	change(-42)
	e.business.Set(business0.Add(delivery.CopyWait))
	e.newAlerts(t, 2, "fp2")
	e.rec.Script(deliverytest.MethodReply, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "72"}, Then: func() { change(-43) }})
	e.round(t)
	if r := e.replies(); len(r) != 1 || r[0].Destination.TelegramDiscussion != -42 || r[0].Root != (delivery.Root{MessageID: tgPost}) || d.chainLastID != nil || str(d.anchorID) != "9001" {
		t.Fatalf("late reply %+v thread %+v", r, d)
	}
	e.learn(t, tgCopy, delivery.LearnedFromComment)
	if str(d.anchorID) != "9001" || !d.changedDiscussion(e.db.dests[destTG]) {
		t.Fatal("stale reply attached")
	}
	if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 501, DiscussionChatID: -43, CopyID: 72, LearnedFrom: delivery.LearnedFromComment}); err != nil || str(d.anchorID) != "72" {
		t.Fatalf("late association %v %+v", err, d)
	}
}

func (d *fakeDelivery) wrongChannel(ds *fakeDest) bool {
	return d.tgPostChannel != 0 && (ds.tgChannel == nil || *ds.tgChannel != d.tgPostChannel)
}
func (d *fakeDelivery) changedDiscussion(ds *fakeDest) bool {
	return d.tgThreadGroup != 0 && (ds.tgGroup == nil || *ds.tgGroup != d.tgThreadGroup)
}

func TestTelegramChannelMove(t *testing.T) {
	for _, before := range []bool{true, false} {
		e := telegramEnv(t)
		d := e.publish(t)
		e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
		target := e.db.dests[destTG]
		second := int64(-100991)
		learn := func() {
			if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: second, PostID: 501, DiscussionChatID: tgGroup, CopyID: 501, LearnedFrom: delivery.LearnedFromComment}); err != nil {
				t.Fatal(err)
			}
		}
		if before {
			learn()
		}
		target.tgChannel = &second
		learn()
		if str(d.anchorID) != "9001" || !d.wrongChannel(target) {
			t.Fatalf("foreign post attached %+v", d)
		}
		e.newAlerts(t, 2, "fp2")
		e.round(t)
		if len(e.rec.Calls()) != 0 || target.health != "healthy" || len(e.db.replies) != 1 || e.db.replies[0].state != "not_delivered" {
			t.Fatalf("before=%t calls %+v replies %+v health %s", before, e.rec.Calls(), e.db.replies, target.health)
		}
	}
}

func TestTelegramLatePublicationAfterMove(t *testing.T) {
	e := telegramEnv(t)
	target := e.db.dests[destTG]
	next := int64(-100991)
	e.rec.Reset()
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: tgPost}, Then: func() {
		e.db.mu.Lock()
		defer e.db.mu.Unlock()
		target.tgChannel = &next
	}})
	d := e.publish(t)
	if d.tgPostChannel != tgChannel || !d.wrongChannel(target) || d.anchorID != nil || d.tgThreadGroup != 0 || d.state != "delivered" {
		t.Fatalf("late answer overwrote the new channel %+v", d)
	}
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Fatalf("published a second time %+v", e.rec.Calls())
	}
}

// A save between preparation and the adapter's address check is not
// the last Transient failure, even if both budgets are about to expire.
func TestTelegramRefusedAddressAtBudget(t *testing.T) {
	for _, tc := range []struct {
		name, method        string
		channel, discussion int64
		retry               bool
	}{
		{"unpublished", deliverytest.MethodPublish, -100811, -100812, true},
		{"discussion", deliverytest.MethodReply, tgChannel, -100812, true},
		{"different_post", deliverytest.MethodReply, -100811, -100812, false},
		{"no_new_address", deliverytest.MethodPublish, tgChannel, tgGroup, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := telegramEnv(t)
			ds := e.db.dests[destTG]
			expired := business0.Add(-delivery.TransientBudgetTime - time.Second)
			const attempts = delivery.TransientBudgetAttempts - 1
			var state *string
			var budgetKept func() bool
			want := "delivered"
			if tc.method == deliverytest.MethodPublish {
				e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
				d := e.only(t)
				d.attempts, d.firstFailed, state = attempts, at(expired), &d.state
				budgetKept = func() bool { return d.attempts == attempts && d.firstFailed != nil && d.firstFailed.Equal(expired) }
			} else {
				e.publish(t)
				e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
				e.newAlerts(t, 2, "fp2")
				r := e.db.replies[0]
				r.attempts, r.firstFailed, state = attempts, at(expired), &r.state
				budgetKept = func() bool { return r.attempts == attempts && r.firstFailed != nil && r.firstFailed.Equal(expired) }
				want = "sent"
			}
			e.rec.Reset()
			e.rec.Script(tc.method, deliverytest.Answer{Outcome: delivery.Outcome{
				Kind: delivery.OutcomeTransient, NotSent: true, TelegramAddressChanged: true, Error: "address changed",
			}, Then: func() {
				e.db.mu.Lock()
				defer e.db.mu.Unlock()
				ds.tgChannel, ds.tgGroup = &tc.channel, &tc.discussion
			}})
			e.round(t)
			if e.rec.Count(tc.method) != 1 || ds.health != "healthy" {
				t.Fatalf("refusal broke the replacement: %+v %+v", ds, e.rec.Calls())
			}
			if !tc.retry {
				e.business.Advance(delivery.CopyWait)
				e.round(t)
				if *state != "not_delivered" || e.rec.Count(tc.method) != 1 {
					t.Fatalf("repeated unusable address %s %+v", *state, e.rec.Calls())
				}
				return
			}
			if *state != "pending" || !budgetKept() {
				t.Fatalf("spent a failure: %s %+v", *state, e.rec.Calls())
			}
			if tc.method == deliverytest.MethodReply {
				if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel, DiscussionChatID: tc.discussion, PostID: 501, CopyID: 72, LearnedFrom: delivery.LearnedFromComment}); err != nil {
					t.Fatal(err)
				}
			}
			e.rec.Reset()
			e.rec.Script(tc.method, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "777"}})
			e.business.Advance(delivery.TransientFirstStep)
			e.round(t)
			calls := e.rec.Calls()
			if tc.method == deliverytest.MethodReply {
				calls = e.replies()
			}
			if len(calls) != 1 || calls[0].Destination.TelegramChannel != tc.channel || calls[0].Destination.TelegramDiscussion != tc.discussion ||
				tc.method == deliverytest.MethodReply && calls[0].Root.ThreadAnchorID != "72" || *state != want || ds.health != "healthy" {
				t.Fatalf("no fresh attempt: %s %+v", *state, calls)
			}
		})
	}
}

func TestTelegramLateHealthResult(t *testing.T) {
	for _, method := range []string{deliverytest.MethodPublish, deliverytest.MethodReply, deliverytest.MethodCheck} {
		for _, broken := range []bool{false, true} {
			e := telegramEnv(t)
			ds := e.db.dests[destTG]
			out := delivery.Outcome{Kind: delivery.OutcomeFatal, Error: "old failure"}
			switch method {
			case deliverytest.MethodPublish:
				e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
			case deliverytest.MethodReply:
				e.publish(t)
				e.learn(t, tgCopy, delivery.LearnedFromAutomaticForward)
				e.newAlerts(t, 2, "fp2")
			case deliverytest.MethodCheck:
				e.breakDest(destTG, "first")
				e.business.Advance(delivery.BrokenProbeInterval)
				if broken {
					out = delivery.Outcome{Kind: delivery.OutcomeOK}
				}
			}
			e.rec.Reset()
			e.rec.Script(method, deliverytest.Answer{Outcome: out, Then: func() {
				e.db.mu.Lock()
				defer e.db.mu.Unlock()
				next := int64(-100832)
				ds.tgGroup = &next
				if broken || method == deliverytest.MethodCheck {
					e.breakDest(destTG, "replacement")
				}
			}})
			e.round(t)
			if e.rec.Count(method) != 1 {
				t.Fatalf("%s calls %+v", method, e.rec.Calls())
			}
			if broken || method == deliverytest.MethodCheck {
				if ds.health != "broken" || str(ds.brokenReason) != "replacement" {
					t.Fatalf("%s overwrote the replacement %+v", method, ds)
				}
			} else if ds.health != "healthy" || ds.brokenSince != nil || ds.brokenReason != nil {
				t.Fatalf("%s broke the replacement %+v", method, ds)
			}
		}
	}
}
