// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package buttons_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
)

// stateStore keeps keyring_state in memory.
type stateStore struct {
	keyring.Store
	row *dbgen.GetKeyringStateRow
}

func (s *stateStore) GetKeyringState(context.Context) (dbgen.GetKeyringStateRow, error) {
	if s.row == nil {
		return dbgen.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.row, nil
}

func (s *stateStore) CreateKeyringState(_ context.Context, p dbgen.CreateKeyringStateParams) (int64, error) {
	s.row = &dbgen.GetKeyringStateRow{ActiveKeyID: p.ActiveKeyID, CanaryKeyID: p.ActiveKeyID,
		CanaryCiphertext: p.CanaryCiphertext}
	return 1, nil
}

// active is a Keyring of the materials whose first key is active, as after the canary check.
func active(t *testing.T, materials ...byte) *keyring.Keyring {
	t.Helper()
	var keys [][]byte
	for _, m := range materials {
		keys = append(keys, bytes.Repeat([]byte{m}, keyring.KeySize))
	}
	k, err := keyring.New(keys, false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := k.Establish(t.Context(), &stateStore{}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Open(t.Context(), logging.New(io.Discard, logging.LevelInfo), st); err != nil {
		t.Fatal(err)
	}
	return k
}

// TestActionIDs: an action id names its subject by public_id, its Command and argument, fits in 64 bytes, verifies
// with any key of the Keyring and refuses any changed byte, an unknown key and a wrong full key id.
func TestActionIDs(t *testing.T) {
	k := active(t, 'a', 'b')
	a := buttons.Action{Subject: buttons.SubjectRoot, PublicID: "AGK7M3QX9P2RTA", Command: buttons.CommandSnooze,
		Argument: 2}
	id, keyID, err := buttons.Sign(k, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(id) > buttons.MaxLen || keyID != k.ActiveKeyID() {
		t.Errorf("id %q (%d bytes), key %s", id, len(id), keyID)
	}
	if got, err := buttons.Verify(k, id, ""); err != nil || got != a {
		t.Errorf("Verify = %+v, %v", got, err)
	}
	if got, err := buttons.Verify(k, id, keyID); err != nil || got != a {
		t.Errorf("Verify with the key id = %+v, %v", got, err)
	}
	if _, err := buttons.Verify(k, id, k.KeyIDs()[1]); !errors.Is(err, buttons.ErrInvalid) {
		t.Errorf("Verify with another key id = %v", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(id)
	for i := range raw {
		changed := bytes.Clone(raw)
		changed[i] ^= 0x01
		// A changed key prefix names no key of the Keyring: it cannot be told from an expired key.
		_, err := buttons.Verify(k, base64.RawURLEncoding.EncodeToString(changed), "")
		if !errors.Is(err, buttons.ErrInvalid) && (i < keyPrefixAt || i >= macAt || !errors.Is(err,
			buttons.ErrExpired)) {
			t.Errorf("byte %d changed: %v", i, err)
		}
	}
	for _, bad := range []string{"", "!!", base64.RawURLEncoding.EncodeToString(raw[:10]), id + "AA"} {
		if _, err := buttons.Verify(k, bad, ""); !errors.Is(err, buttons.ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// An id signed by a key the Keyring no longer holds is expired; one signed by a key it still holds verifies.
	if _, err := buttons.Verify(active(t, 'c'), id, ""); !errors.Is(err, buttons.ErrExpired) {
		t.Errorf("unknown key: %v", err)
	}
	if _, err := buttons.Verify(active(t, 'b', 'a'), id, ""); err != nil {
		t.Errorf("an older key of the Keyring: %v", err)
	}
	for _, s := range []buttons.Subject{buttons.SubjectReply, buttons.SubjectTest, buttons.SubjectCall, buttons.SubjectDirect} {
		for _, c := range []string{buttons.CommandAcknowledge, buttons.CommandUnacknowledge, buttons.CommandResolve,
			buttons.CommandUnsnooze, buttons.CommandStillOnIt} {
			b := buttons.Action{Subject: s, PublicID: "DS4M1T6RW9KXPA", Command: c}
			id, _, err := buttons.Sign(k, b)
			if got, verr := buttons.Verify(k, id, ""); err != nil || verr != nil || got != b {
				t.Errorf("%s %s: %v %v", s, c, err, verr)
			}
		}
	}
	for _, bad := range []buttons.Action{
		{Subject: "other", PublicID: a.PublicID, Command: a.Command},
		{Subject: buttons.SubjectRoot, PublicID: "AG1", Command: a.Command},
		{Subject: buttons.SubjectRoot, PublicID: a.PublicID, Command: "delete"},
		{Subject: buttons.SubjectRoot, PublicID: a.PublicID, Command: a.Command, Argument: 256},
	} {
		if _, _, err := buttons.Sign(k, bad); err == nil {
			t.Errorf("%+v signed", bad)
		}
	}
	unopened, _ := keyring.New([][]byte{bytes.Repeat([]byte{'a'}, keyring.KeySize)}, false)
	if _, _, err := buttons.Sign(unopened, a); !errors.Is(err, keyring.ErrNoActiveKey) {
		t.Errorf("no active key: %v", err)
	}
	if _, _, err := buttons.Sign(badKeys{"x"}, a); err == nil {
		t.Error("a short key id")
	}
	if _, _, err := buttons.Sign(badKeys{"k-zzzzzzzzzz"}, a); err == nil {
		t.Error("a key id that is not hex")
	}
	if _, _, err := buttons.Sign(&rotating{}, a); err == nil {
		t.Error("an active key that keeps changing")
	}
}

// The offsets of the key prefix and the MAC in an action id.
const (
	keyPrefixAt = 18
	macAt       = 22
)

// TestExpired: an action id whose key left the Keyring is ErrExpired with what it says, unverified, and is not
// ErrInvalid; a changed MAC, a key prefix edited to name another key of the Keyring, a full key id that disagrees with
// the prefix and a malformed id stay ErrInvalid.
func TestExpired(t *testing.T) {
	signer, other := active(t, 'a'), active(t, 'b')
	a := buttons.Action{Subject: buttons.SubjectReply, PublicID: "AGK7M3QX9P2RTA", Command: buttons.CommandStillOnIt}
	id, keyID, err := buttons.Sign(signer, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, kid := range []string{"", keyID} {
		got, err := buttons.Verify(other, id, kid)
		if !errors.Is(err, buttons.ErrExpired) || errors.Is(err, buttons.ErrInvalid) || got != a {
			t.Errorf("key id %q: %+v, %v", kid, got, err)
		}
	}
	if errors.Is(buttons.ErrExpired, buttons.ErrInvalid) || errors.Is(buttons.ErrInvalid, buttons.ErrExpired) {
		t.Error("ErrExpired and ErrInvalid are one error")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(id)
	tampered := bytes.Clone(raw)
	tampered[len(tampered)-1] ^= 0x01
	both := active(t, 'a', 'b')
	if _, err := buttons.Verify(both, base64.RawURLEncoding.EncodeToString(tampered), ""); !errors.Is(err,
		buttons.ErrInvalid) {
		t.Errorf("a changed MAC: %v", err)
	}
	edited := bytes.Clone(raw)
	otherPrefix, _ := hex.DecodeString(other.ActiveKeyID()[2:10])
	copy(edited[keyPrefixAt:macAt], otherPrefix)
	if _, err := buttons.Verify(other, base64.RawURLEncoding.EncodeToString(edited), ""); !errors.Is(err,
		buttons.ErrInvalid) {
		t.Errorf("a prefix edited to name another key: %v", err)
	}
	if _, err := buttons.Verify(both, id, other.ActiveKeyID()); !errors.Is(err, buttons.ErrInvalid) {
		t.Errorf("a key id that disagrees with the prefix: %v", err)
	}
	if _, err := buttons.Verify(other, id, other.ActiveKeyID()); !errors.Is(err, buttons.ErrInvalid) {
		t.Errorf("an unknown prefix with a key id that disagrees with it: %v", err)
	}
	for _, bad := range []string{"", "!!", id[:20]} {
		if _, err := buttons.Verify(other, bad, ""); !errors.Is(err, buttons.ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// TestLooksSigned: every action id Sign makes, of every subject and Command, has the structure of one, and so has one
// whose MAC is wrong; a string of another length, not base64url, of another version, subject or Command, or naming no
// public_id, does not.
func TestLooksSigned(t *testing.T) {
	k := active(t, 'a')
	var id string
	for _, s := range []buttons.Subject{buttons.SubjectRoot, buttons.SubjectReply, buttons.SubjectTest,
		buttons.SubjectCall, buttons.SubjectDirect} {
		for _, c := range []string{buttons.CommandAcknowledge, buttons.CommandUnacknowledge, buttons.CommandResolve,
			buttons.CommandSnooze, buttons.CommandUnsnooze, buttons.CommandStillOnIt} {
			signed, _, err := buttons.Sign(k, buttons.Action{Subject: s, PublicID: "AGK7M3QX9P2RTA", Command: c,
				Argument: 255})
			if err != nil {
				t.Fatal(err)
			}
			if !buttons.LooksSigned(signed) {
				t.Errorf("%s %s: %q does not look signed", s, c, signed)
			}
			if buttons.LooksDirect(signed) != (s == buttons.SubjectDirect) {
				t.Errorf("wrong privacy for %s %s", s, c)
			}
			id = signed
		}
	}
	raw, _ := base64.RawURLEncoding.DecodeString(id)
	edit := func(i int, b ...byte) string {
		out := bytes.Clone(raw)
		copy(out[i:], b)
		return base64.RawURLEncoding.EncodeToString(out)
	}
	for _, cut := range []string{id[:3], id[:50] + "!", id + "A", " " + id[:1] + "\r\n" + id[1:]} {
		if !buttons.LooksDirect(cut) {
			t.Error("lost privacy of a damaged direct action")
		}
	}
	for _, other := range []string{"", id[:2], "!!!", edit(0, 2), edit(1, 'x')} {
		if buttons.LooksDirect(other) {
			t.Error("mistook another prefix for a direct action")
		}
	}
	if !buttons.LooksSigned(edit(len(raw)-1, raw[len(raw)-1]^0x01)) {
		t.Error("an action id with a wrong MAC does not look signed")
	}
	for name, s := range map[string]string{
		"50 characters":         id[:50],
		"52 characters":         id + "A",
		"not base64url":         id[:50] + "+",
		"padded":                id[:49] + "==",
		"version 2":             edit(0, 2),
		"an unknown subject":    edit(1, 'x'),
		"an unknown Command":    edit(16, 'x'),
		"a lower-case prefix":   edit(2, 'a'),
		"a digit in the prefix": edit(3, '1'),
		"U in the public_id":    edit(10, 'U'),
		"a byte in the id":      edit(5, 0),
		"random base64url":      strings.Repeat("Q", 51),
		"the empty string":      "",
		"a 43-character token":  base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		"38 bytes of version 1": base64.RawURLEncoding.EncodeToString(append([]byte{1}, make([]byte, 37)...)),
	} {
		if buttons.LooksSigned(s) {
			t.Errorf("%s: %q looks signed", name, s)
		}
	}
}

// badKeys sign with a malformed key id.
type badKeys struct{ id string }

func (b badKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return make([]byte, 32), b.id, nil
}
func (badKeys) VerifyPrefix(keyring.Purpose, string, []byte, []byte) (bool, error) {
	return false, nil
}
func (b badKeys) KeyIDs() []string { return []string{b.id} }

// rotating has a new active key at every signature.
type rotating struct{ n int }

func (r *rotating) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	r.n++
	return make([]byte, 32), fmt.Sprintf("k-%08d00000000", r.n), nil
}
func (*rotating) VerifyPrefix(keyring.Purpose, string, []byte, []byte) (bool, error) {
	return false, nil
}
func (*rotating) KeyIDs() []string { return nil }

// TestForStatus: the buttons of each status of reference.md, Snooze once per duration and then once per Snooze
// preset, tomorrow before week_start; without durations neither Snooze nor a preset.
func TestForStatus(t *testing.T) {
	type btn struct {
		command  string
		argument int
	}
	of := func(bs []buttons.Button) []btn {
		out := []btn{}
		for _, b := range bs {
			out = append(out, btn{b.Command, b.Argument})
		}
		return out
	}
	ack, unack, resolve := btn{command: "acknowledge"}, btn{command: "unacknowledge"}, btn{command: "resolve"}
	unsnooze := btn{command: "unsnooze"}
	snooze := func(arg int) btn { return btn{"snooze", arg} }
	tomorrow, week := snooze(buttons.ArgumentTomorrow), snooze(buttons.ArgumentWeekStart)
	for _, c := range []struct {
		status    string
		durations int
		want      []btn
	}{
		{"firing", 3, []btn{ack, resolve, snooze(0), snooze(1), snooze(2), tomorrow, week}},
		{"acknowledged", 3, []btn{unack, resolve, snooze(0), snooze(1), snooze(2), tomorrow, week}},
		{"snoozed", 3, []btn{ack, unsnooze, resolve}},
		{"resolved", 3, []btn{}},
		{"firing", 1, []btn{ack, resolve, snooze(0), tomorrow, week}},
		{"firing", 0, []btn{ack, resolve}},
		{"acknowledged", 0, []btn{unack, resolve}},
		{"snoozed", 0, []btn{ack, unsnooze, resolve}},
		{"resolved", 0, []btn{}},
	} {
		if got := of(buttons.ForStatus(c.status, c.durations)); !slices.Equal(got, c.want) {
			t.Errorf("%s with %d durations: %v", c.status, c.durations, got)
		}
	}
	// A Route offers at most its first 254 durations as buttons: the two arguments above are the presets'.
	for _, n := range []int{254, 255, 300} {
		bs := buttons.ForStatus("firing", n)
		if len(bs) != 2+254+2 || bs[255].Argument != 253 || bs[256] != (buttons.Button{Command: "snooze",
			Argument: buttons.ArgumentTomorrow}) || bs[257].Argument != buttons.ArgumentWeekStart {
			t.Errorf("%d durations: %d buttons, the last %v", n, len(bs), bs[len(bs)-3:])
		}
	}
	if buttons.MaxSnoozeDurations != 254 || buttons.ArgumentTomorrow != 254 || buttons.ArgumentWeekStart != 255 {
		t.Error("the arguments of the presets are not the last two of the one-byte argument")
	}
	for arg, want := range map[int]bool{0: false, 253: false, 254: true, 255: true, 256: false, -1: false} {
		if buttons.IsPreset(arg) != want {
			t.Errorf("IsPreset(%d) = %v", arg, !want)
		}
	}
}

// TestNoAttachButton is C-37.FR-1 for the buttons: a messenger has no button for Attach or Detach — no status offers
// one, whatever its Snooze durations, and neither Command has a code an action id could carry, so no action id names
// one.
func TestNoAttachButton(t *testing.T) {
	for _, status := range []string{"firing", "acknowledged", "snoozed", "resolved"} {
		for _, n := range []int{0, 3} {
			for _, b := range buttons.ForStatus(status, n) {
				if b.Command == "attach" || b.Command == "detach" {
					t.Errorf("%s offers %s", status, b.Command)
				}
			}
		}
	}
	k := active(t, 'a')
	for _, cmd := range []string{"attach", "detach"} {
		if id, _, err := buttons.Sign(k, buttons.Action{Subject: buttons.SubjectRoot,
			PublicID: "AGAAAAAAAAAAAA", Command: cmd}); err == nil || id != "" {
			t.Errorf("an action id of %s: %q, %v", cmd, id, err)
		}
	}
}

// TestPresetActionIDs: the action id of a preset button of a Root message and of a test message keeps the layout and
// the 64-byte bound, and verifies to the same Snooze with the preset's argument; the action ids of the two presets
// and of a duration differ.
func TestPresetActionIDs(t *testing.T) {
	k := active(t, 'a')
	seen := map[string]bool{}
	for _, s := range []buttons.Subject{buttons.SubjectRoot, buttons.SubjectTest} {
		for _, arg := range []int{0, buttons.ArgumentTomorrow, buttons.ArgumentWeekStart} {
			a := buttons.Action{Subject: s, PublicID: "AGK7M3QX9P2RTA", Command: buttons.CommandSnooze, Argument: arg}
			id, _, err := buttons.Sign(k, a)
			if err != nil {
				t.Fatal(err)
			}
			if len(id) > buttons.MaxLen || !buttons.LooksSigned(id) || seen[id] {
				t.Errorf("%s %d: %q (%d bytes)", s, arg, id, len(id))
			}
			seen[id] = true
			if got, err := buttons.Verify(k, id, ""); err != nil || got != a || buttons.IsPreset(got.Argument) !=
				(arg != 0) {
				t.Errorf("%s %d: Verify = %+v, %v", s, arg, got, err)
			}
		}
	}
}

// TestStyleOf is D329: Acknowledge and "Still on it" primary, Resolve success, every other button neutral.
func TestStyleOf(t *testing.T) {
	for command, want := range map[string]buttons.Style{
		buttons.CommandAcknowledge:   buttons.StylePrimary,
		buttons.CommandStillOnIt:     buttons.StylePrimary,
		buttons.CommandResolve:       buttons.StyleSuccess,
		buttons.CommandUnacknowledge: buttons.StyleNeutral,
		buttons.CommandSnooze:        buttons.StyleNeutral,
		buttons.CommandUnsnooze:      buttons.StyleNeutral,
		"unresolve":                  buttons.StyleNeutral,
		"":                           buttons.StyleNeutral,
	} {
		if got := buttons.StyleOf(command); got != want {
			t.Errorf("StyleOf(%q) = %q, want %q", command, got, want)
		}
	}
	if buttons.StylePrimary != "primary" || buttons.StyleSuccess != "success" || buttons.StyleNeutral != "neutral" {
		t.Error("the style hints are not named as the Bridge protocol's ButtonStyle")
	}
}

// TestCallActionData is C-30.FR-2: the action data of a call names the subject call with the call's public_id and the
// Command acknowledge, at most 64 bytes, as an action id of a button; it verifies with the button-signature key, and
// its subject tells it from an action id of the same public_id about a Root message.
func TestCallActionData(t *testing.T) {
	k := active(t, 'a')
	call := buttons.Action{Subject: buttons.SubjectCall, PublicID: "CAK7M3QX9P2RTA", Command: buttons.CommandAcknowledge}
	data, _, err := buttons.Sign(k, call)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > buttons.MaxLen || !buttons.LooksSigned(data) {
		t.Errorf("data %q, %d bytes", data, len(data))
	}
	if got, err := buttons.Verify(k, data, ""); err != nil || got != call {
		t.Errorf("Verify = %+v, %v", got, err)
	}
	root, _, err := buttons.Sign(k, buttons.Action{Subject: buttons.SubjectRoot, PublicID: call.PublicID,
		Command: buttons.CommandAcknowledge})
	if err != nil || root == data {
		t.Errorf("a Root message's action id %q, %v", root, err)
	}
}

func TestRootSnoozeRevision(t *testing.T) {
	k := active(t, 'a')
	a := buttons.Action{Subject: buttons.SubjectRoot, PublicID: "AGK7M3QX9P2RTA", Command: buttons.CommandSnooze, Argument: buttons.ArgumentWeekStart}
	for _, rev := range []uint64{0, 1, 1 << 62} {
		a.Revision = rev
		id, key, err := buttons.Sign(k, a)
		if err != nil || len(id) > buttons.MaxLen || !buttons.LooksSigned(id) || buttons.LooksDirect(id) {
			t.Fatalf("revision %d length %d: %v", rev, len(id), err)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(id)
		if rev == 0 && (raw[0] != 1 || len(id) != 51) || rev != 0 && (raw[0] != 2 || len(id) != 62) {
			t.Fatalf("wrong encoding for revision %d", rev)
		}
		if got, err := buttons.Verify(k, id, key); err != nil || got != a {
			t.Fatalf("revision %d round trip: %+v %v", rev, got, err)
		}
		if rev != 0 {
			raw[macAt+7] ^= 1
			if _, err := buttons.Verify(k, base64.RawURLEncoding.EncodeToString(raw), ""); !errors.Is(err, buttons.ErrInvalid) {
				t.Fatalf("changed signed revision: %v", err)
			}
		}
	}
	for _, subject := range []buttons.Subject{buttons.SubjectDirect, buttons.SubjectCall, buttons.SubjectTest, buttons.SubjectReply, buttons.SubjectRoot} {
		a.Subject = subject
		if subject == buttons.SubjectRoot {
			a.Command = buttons.CommandAcknowledge
		}
		if _, _, err := buttons.Sign(k, a); !errors.Is(err, buttons.ErrInvalid) {
			t.Errorf("accepted revision on %+v", a)
		}
	}
}
