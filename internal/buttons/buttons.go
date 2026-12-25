// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package buttons holds the Command buttons of messages (C-12.FR-1, reference.md "Buttons and links by status") and
// their signed action ids (ADR-0011). An action id is opaque: a version, the kind of its subject, the subject's
// public_id, the Command and its argument, the first bytes of the id of the key that signed it, and an HMAC-SHA256 with
// the button-signature sub-key of that key truncated to 128 bits — at most 64 bytes in its compact base64url form, so
// that Telegram's callback_data holds it. Verification finds the key in the Keyring by its id, which may be any key
// of the Keyring, and compares the HMAC in constant time. An action id whose key prefix names no key of the Keyring is
// expired (C-17.FR-6): its key left the Keyring, which a Reminder button, never re-rendered, outlives.
package buttons

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/publicid"
)

// The Commands a button carries.
const (
	CommandAcknowledge   = "acknowledge"
	CommandUnacknowledge = "unacknowledge"
	CommandResolve       = "resolve"
	CommandSnooze        = "snooze"
	CommandUnsnooze      = "unsnooze"
	CommandStillOnIt     = "still_on_it"
)

// commandCodes are the one-byte codes of the Commands in an action id.
var commandCodes = map[string]byte{CommandAcknowledge: 'a', CommandUnacknowledge: 'u', CommandResolve: 'r',
	CommandSnooze: 's', CommandUnsnooze: 'n', CommandStillOnIt: 'k'}

// Style is the style hint of a button, named as the ButtonStyle of the Bridge protocol; each adapter maps it to the
// closest style of its messenger, neutral being a plain button.
type Style string

// The style hints Muster uses (D329); the Bridge protocol's danger is not one of them.
const (
	StyleNeutral Style = "neutral"
	StylePrimary Style = "primary"
	StyleSuccess Style = "success"
)

// StyleOf is the style hint of a button of the command: Acknowledge and "Still on it" primary, Resolve success, and
// every other button, Unacknowledge, Snooze and Unsnooze included, neutral.
func StyleOf(command string) Style {
	switch command {
	case CommandAcknowledge, CommandStillOnIt:
		return StylePrimary
	case CommandResolve:
		return StyleSuccess
	}
	return StyleNeutral
}

// Subject is what a button is about: the Root message of an Alert Group, a Thread reply of one, or the test message
// of a Destination; or what the action data of a call through a Notification gateway names, the call (C-30.FR-2).
type Subject string

// The subjects of action ids. A call's public_id stands for every Alert Group the call is about, so that its action
// data stays within MaxLen however many there are.
const (
	SubjectRoot   Subject = "root"
	SubjectReply  Subject = "reply"
	SubjectTest   Subject = "test"
	SubjectCall   Subject = "call"
	SubjectDirect Subject = "direct_message"
)

var subjectCodes = map[Subject]byte{SubjectRoot: 'r', SubjectReply: 'p', SubjectTest: 't', SubjectCall: 'c', SubjectDirect: 'd'}

// Button is a button before it is signed: its Command and the argument of a Snooze button, the index of a Snooze
// duration or the argument of a Snooze preset.
type Button struct {
	Command  string
	Argument int
}

// The arguments of the Snooze buttons of the two Snooze presets (C-10.FR-18), "Until tomorrow {start}" and "Until
// {day} {start}", in the order of groups.PresetOrder; the arguments below them are the indices of Snooze durations.
const (
	ArgumentTomorrow  = 254
	ArgumentWeekStart = 255
)

// MaxSnoozeDurations is the most Snooze durations a Root message offers as buttons: the indices below the arguments
// of the Snooze presets.
const MaxSnoozeDurations = ArgumentTomorrow

// IsPreset reports whether the argument of a Snooze button names a Snooze preset rather than the index of a duration.
func IsPreset(argument int) bool {
	return argument == ArgumentTomorrow || argument == ArgumentWeekStart
}

// ForStatus are the buttons of a Root message in a status (reference.md): firing — Ack, Resolve, Snooze;
// acknowledged — Unack, Resolve, Snooze; snoozed — Ack, Unsnooze, Resolve; resolved — none. Snooze is one button per
// duration of route.snooze_durations, at most MaxSnoozeDurations, then one per Snooze preset when there is at least
// one duration.
func ForStatus(status string, snoozeDurations int) []Button {
	snooze := make([]Button, 0, min(snoozeDurations, MaxSnoozeDurations)+2)
	for i := range min(snoozeDurations, MaxSnoozeDurations) {
		snooze = append(snooze, Button{Command: CommandSnooze, Argument: i})
	}
	if snoozeDurations > 0 {
		snooze = append(snooze, Button{Command: CommandSnooze, Argument: ArgumentTomorrow},
			Button{Command: CommandSnooze, Argument: ArgumentWeekStart})
	}
	switch status {
	case "firing":
		return append([]Button{{Command: CommandAcknowledge}, {Command: CommandResolve}}, snooze...)
	case "acknowledged":
		return append([]Button{{Command: CommandUnacknowledge}, {Command: CommandResolve}}, snooze...)
	case "snoozed":
		return []Button{{Command: CommandAcknowledge}, {Command: CommandUnsnooze}, {Command: CommandResolve}}
	}
	return []Button{}
}

// Action is what an action id says.
type Action struct {
	Subject  Subject
	PublicID string
	Command  string
	Argument int
	// Revision is zero for the original action format. Only a Root
	// Snooze whose meaning changed needs an additional signed field.
	Revision uint64
}

// The layout of an action id: version, subject, public_id, Command,
// argument, key id prefix, optional Snooze revision and MAC.
const (
	version       = 1
	revisedSnooze = 2
	revisionLen   = 8
	publicIDLen   = 14
	keyPrefixLen  = 4
	macLen        = keyring.MinSignaturePrefix
	signedLen     = 1 + 1 + publicIDLen + 1 + 1 + keyPrefixLen
	actionLen     = signedLen + macLen
	maxArgument   = 255
	keyIDHexStart = len("k-")
)

// MaxLen is the longest action id in its compact form: Telegram's callback_data takes 64 bytes.
const MaxLen = 64

// Keys are the keys that sign and verify action ids: the Keyring.
type Keys interface {
	Sign(p keyring.Purpose, msg []byte) (mac []byte, keyID string, err error)
	VerifyPrefix(p keyring.Purpose, keyID string, msg, prefix []byte) (bool, error)
	KeyIDs() []string
}

var _ Keys = (*keyring.Keyring)(nil)

// ErrInvalid is an action id that is malformed or whose signature does not match.
var ErrInvalid = errors.New("the action id is not valid")

// ErrExpired is a well-formed action id whose key prefix names no key of the Keyring (C-17.FR-6): it cannot be told
// from one signed with a key that left the Keyring. Verify returns the Action it reads alongside it, unverified: its
// Subject and PublicID may only choose an answer and the lookup of what the press is bound to, never run a Command.
var ErrExpired = errors.New("the action id names a key that is not in the keyring")

// Sign is the action id of a, signed with the active key, and the full id of that key, which Mattermost receives as
// context.key_id and deliveries.desired_button_key_id records.
func Sign(k Keys, a Action) (id, keyID string, err error) {
	msg, err := encode(a)
	if err != nil {
		return "", "", err
	}
	// The key id prefix is part of what is signed; the active key is known only once Sign returns, so the message is
	// signed after its prefix is filled from the key Sign reports, and signed again if the active key changed.
	for range 3 {
		mac, kid, err := k.Sign(keyring.PurposeButtonSignature, msg)
		if err != nil {
			return "", "", fmt.Errorf("sign the action id: %w", err)
		}
		prefix, err := keyPrefix(kid)
		if err != nil {
			return "", "", err
		}
		if string(msg[signedLen-keyPrefixLen:signedLen]) == string(prefix) {
			return base64.RawURLEncoding.EncodeToString(append(msg, mac[:macLen]...)), kid, nil
		}
		copy(msg[signedLen-keyPrefixLen:signedLen], prefix)
	}
	return "", "", errors.New("sign the action id: the active key changed while signing")
}

// encode is the signed part of an action id, with an empty key id prefix.
func encode(a Action) ([]byte, error) {
	subject, ok := subjectCodes[a.Subject]
	if !ok {
		return nil, fmt.Errorf("an action id about %q", a.Subject)
	}
	command, ok := commandCodes[a.Command]
	if !ok {
		return nil, fmt.Errorf("an action id of the command %q", a.Command)
	}
	if len(a.PublicID) != publicIDLen {
		return nil, fmt.Errorf("an action id about %q, which is not a public_id", a.PublicID)
	}
	if a.Argument < 0 || a.Argument > maxArgument {
		return nil, fmt.Errorf("an action id with the argument %d", a.Argument)
	}
	msg := make([]byte, 0, actionLen)
	msg = append(msg, version, subject)
	msg = append(msg, a.PublicID...)
	msg = append(msg, command, byte(a.Argument))
	msg = append(msg, make([]byte, keyPrefixLen)...)
	if a.Revision != 0 {
		if a.Subject != SubjectRoot || a.Command != CommandSnooze {
			return nil, ErrInvalid
		}
		msg[0] = revisedSnooze
		msg = binary.BigEndian.AppendUint64(msg, a.Revision)
	}
	return msg, nil
}

// keyPrefix is the first bytes of a key id: its hex digits after "k-", decoded.
func keyPrefix(keyID string) ([]byte, error) {
	if len(keyID) < keyIDHexStart+2*keyPrefixLen {
		return nil, fmt.Errorf("the key id %q is too short", keyID)
	}
	b, err := hex.DecodeString(keyID[keyIDHexStart : keyIDHexStart+2*keyPrefixLen])
	if err != nil {
		return nil, fmt.Errorf("the key id %q is not hex: %w", keyID, err)
	}
	return b, nil
}

func actionShape(raw []byte) bool {
	return len(raw) == actionLen && raw[0] == version ||
		len(raw) == actionLen+revisionLen && raw[0] == revisedSnooze &&
			raw[1] == subjectCodes[SubjectRoot] && raw[2+publicIDLen] == commandCodes[CommandSnooze]
}

// LooksSigned reports whether s has the structure of an action id — its length in the compact form, the version, a
// known subject and Command, and a public_id of the right alphabet — without its signature, which needs the key: the
// Request log masks every such string, a forged one too (C-23.FR-3).
func LooksSigned(s string) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(actionLen) && len(s) != base64.RawURLEncoding.EncodedLen(actionLen+revisionLen) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || !actionShape(raw) {
		return false
	}
	subject, command := false, false
	for _, c := range subjectCodes {
		subject = subject || c == raw[1]
	}
	for _, c := range commandCodes {
		command = command || c == raw[2+publicIDLen]
	}
	if !subject || !command {
		return false
	}
	id := raw[2 : 2+publicIDLen]
	for i, c := range id {
		if i < 2 && (c < 'A' || c > 'Z') || i >= 2 && !strings.ContainsRune(publicid.Alphabet, rune(c)) {
			return false
		}
	}
	return true
}

// LooksDirect recognises a direct message action by its version and
// subject for log masking only. Even a cut or corrupt action can expose
// its presser. Only Verify can authenticate the action.
func LooksDirect(s string) bool {
	// The base64 decoder used by Verify ignores CR and LF.
	s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), "\r", ""), "\n", "")
	n := base64.RawURLEncoding.EncodedLen(2)
	if len(s) < n {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s[:n])
	return err == nil && raw[0] == version && raw[1] == subjectCodes[SubjectDirect]
}

// Verify reads an action id and checks its signature with the key of the Keyring its prefix names; keyID, when
// given, is the full key id Mattermost returns, which must agree with the prefix. A prefix that names no key of the
// Keyring is ErrExpired, with the unverified Action; anything else is ErrInvalid.
func Verify(k Keys, id, keyID string) (Action, error) {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || !actionShape(raw) {
		return Action{}, ErrInvalid
	}
	msg, mac := raw[:len(raw)-macLen], raw[len(raw)-macLen:]
	a := Action{PublicID: string(msg[2 : 2+publicIDLen]), Argument: int(msg[signedLen-keyPrefixLen-1])}
	if raw[0] == revisedSnooze {
		a.Revision = binary.BigEndian.Uint64(msg[signedLen:])
		if a.Revision == 0 {
			return Action{}, ErrInvalid
		}
	}
	for s, c := range subjectCodes {
		if c == msg[1] {
			a.Subject = s
		}
	}
	for cmd, c := range commandCodes {
		if c == msg[2+publicIDLen] {
			a.Command = cmd
		}
	}
	if a.Subject == "" || a.Command == "" {
		return Action{}, ErrInvalid
	}
	prefix := hex.EncodeToString(msg[signedLen-keyPrefixLen : signedLen])
	named := func(kid string) bool { return strings.HasPrefix(kid[min(keyIDHexStart, len(kid)):], prefix) }
	if keyID != "" && !named(keyID) {
		return Action{}, ErrInvalid
	}
	candidates := slices.DeleteFunc(k.KeyIDs(), func(kid string) bool { return !named(kid) })
	if len(candidates) == 0 {
		return a, ErrExpired
	}
	for _, kid := range candidates {
		if keyID != "" && kid != keyID {
			continue
		}
		if ok, err := k.VerifyPrefix(keyring.PurposeButtonSignature, kid, msg, mac); err == nil && ok {
			return a, nil
		}
	}
	return Action{}, ErrInvalid
}
