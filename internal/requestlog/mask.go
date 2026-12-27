// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package requestlog

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// redacted stands for what the masking removed, as the outbound package writes it.
const redacted = "[redacted]"

// startRe finds the token of a Telegram deep link, `/start <token>` or `/start@<bot> <token>`, the slash escaped as
// some JSON encoders write it, the space possibly an escaped one: the token is the group, and only a run of exactly 43
// base64url characters is one.
var startRe = regexp.MustCompile(`\\?/start(?:@[A-Za-z0-9_]{1,64})?(?:[ \t\r\n]|\\[tnr])+([A-Za-z0-9_-]{43,})`)

// tokenLen is the length of an Account link token: 32 random bytes in base64url.
const tokenLen = 43

// slash is a slash of a URL as it may stand: plain, escaped in JSON, percent-encoded, or both, as a form-encoded JSON
// payload of Slack carries it.
const slash = `(?:/|\\/|%2[Ff]|%5[Cc]%2[Ff])`

const (
	// addrChar is a character of a Socket Mode address before the value of its ticket, within the text it stands in:
	// anything but a blank, a quote, <, > and a backslash, which ends a JSON string, except the backslash of a
	// JSON-escaped slash or &, and anything percent-encoded but a quote.
	addrChar = `(?:[^\s"'<>%\\]|\\/|\\u0026|%(?:[013-9A-Fa-f][0-9A-Fa-f]|2[013-9A-Fa-f]))`
	// ticketChar is a character of the value of a ticket: as addrChar, without & and #, which end a query value, nor
	// their percent-encoded forms or those of a blank, a quote, <, > and a backslash.
	ticketChar = `(?:[^\s"'<>&#%\\]|\\/|%(?:[0146-9A-Fa-f][0-9A-Fa-f]|2[14589A-Fa-f]|3[0-9ABDFabdf]|5[0-9ABD-Fabd-f]))`
)

var (
	// slackSignatureRe is a value of X-Slack-Signature wherever it stands: `v0=` and the 64 hex digits of the HMAC.
	slackSignatureRe = regexp.MustCompile(`v0(?:=|%3[Dd])[0-9A-Fa-f]{64}`)
	// hooksRe is an address on hooks.slack.com — a press's response_url, a slash command's, an incoming webhook — in
	// any of the forms of slash.
	hooksRe = regexp.MustCompile(`(?i)https?(?::|%3A)` + slash + slash + `hooks\.slack\.com(?:` + slash +
		`[A-Za-z0-9_.~-]+)*`)
	// actionsRe is the path of a press's response_url on any host, /actions/<team>/<n>/<token>, as the fake Slack
	// server of `muster dev` serves it, in any of the forms of slash. The path is matched in its case and only with a
	// Slack team id, T or E and capitals or digits, so that other links with an /actions/ path, such as those of
	// GitHub Actions in an annotation, are kept.
	actionsRe = regexp.MustCompile(slash + `actions` + slash + `[TE][A-Z0-9]+` + slash + `[0-9]+` + slash +
		`[A-Za-z0-9]+`)
	// responseURLRes and slackTokenRes find the value of the member response_url, whatever its address, and of the
	// member token of a Slack payload: in JSON, and in JSON that a form carries percent-encoded.
	responseURLRes = memberRes("response_url")
	slackTokenRes  = memberRes("token")
	// notificationRes and notificationMembers find the values of the members contact and text of a notification
	// through a Notification gateway (C-23.FR-3 revised for L2, C-30.FR-10): in JSON and in a form, and in JSON inside
	// a JSON string, as a bridge's problem may quote the request.
	notificationRes     = slices.Concat(memberRes("contact"), memberRes("text"))
	notificationMembers = outbound.NewMemberMasker("contact", "text")
	// callbackContextRes and callbackContextMembers find the values of the members key_id and secret of the context of
	// a Mattermost button, in the posts Muster sends, in the answers that echo them and in the presses it receives:
	// the id of the key that signed the action id and the button's callback secret, which only the Mattermost server
	// may know. They are found in JSON and in a form, and in JSON inside a JSON string.
	callbackContextRes     = slices.Concat(memberRes("key_id"), memberRes("secret"))
	callbackContextMembers = outbound.NewMemberMasker("key_id", "secret")
	// ticketRe finds the single-use ticket of a Socket Mode address (F-100): the value of the query parameter ticket of
	// a ws or wss address whose scheme follows no letter — plain, with JSON-escaped or percent-encoded slashes, its ?
	// and = percent-encoded too, the & before it JSON-escaped or percent-encoded too. The first group ends right before
	// the value. Neither the address nor the value crosses the end of the text or JSON string they stand in, so that a
	// ticket= elsewhere, such as an alert label or the query of an https address, is kept.
	ticketRe = regexp.MustCompile(`(?i)((?:^|[^a-z])wss?(?::|%3A)` + slash + slash + addrChar + `*?(?:\?|%3F)(?:` +
		addrChar + `*?(?:&|\\u0026|%26))?ticket(?:=|%3D))` + ticketChar + `+`)
)

// memberRes are the expressions of the string value of the member name: in JSON, `"name":"…"`, and percent-encoded in
// a form, `%22name%22%3A%22…%22` with spaces as `+` or `%20`, a JSON escape such as `%5C%22` within it. The value lies
// between the two groups.
func memberRes(name string) []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`("` + name + `"\s*:\s*")(?:[^"\\]|\\.)*(")`),
		regexp.MustCompile(`(?i)(%22` + name + `%22(?:\+|%20)*%3A(?:\+|%20)*%22)` +
			`(?:[^%&]|%5C%[0-9A-F]{2}|%(?:[013-9A-F][0-9A-F]|2[013-9A-F]))*(%22)`),
	}
}

// maskShape replaces with [redacted], in s, what the shape of a value tells is a secret, whichever Secrets its request
// had (C-23.FR-3): every maximal run of base64url characters that buttons.LooksSigned recognizes as a signed action
// id, alone or right after a percent-encoded character; the values of the members key_id and secret, which the
// context of a Mattermost button carries; Slack's secrets (maskSlack); every token of a `/start` deep link; and, in
// JSON, every token member of an object whose type is account_link and every string that holds one of these behind
// escapes.
func maskShape(s string) string {
	s = maskActionIDs(s)
	if strings.Contains(s, "key_id") || strings.Contains(s, "secret") {
		s = callbackContextMembers.Mask(maskMembers(s, callbackContextRes))
	}
	s = maskSlack(s)
	if strings.Contains(s, "/start") {
		s = maskStart(s)
	}
	if strings.Contains(s, "account_link") || strings.Contains(s, `\u`) {
		s = maskJSON(s)
	}
	return s
}

// maskSlack masks what Slack's requests carry (C-24.FR-14): a value of X-Slack-Signature; the value of the member
// response_url, whatever its address, and, in a Slack payload — one that names block_actions or api_app_id — that of
// its legacy verification token, in JSON and in a form; any address on hooks.slack.com and any path of a
// response_url, plain, with JSON-escaped slashes or percent-encoded; and the ticket of a Socket Mode address in the
// same forms, so that the answer of apps.connections.open is masked whichever Secrets its request had.
func maskSlack(s string) string {
	if strings.Contains(s, "v0") {
		s = slackSignatureRe.ReplaceAllLiteralString(s, redacted)
	}
	if containsFold(s, "response_url") {
		s = maskMembers(s, responseURLRes)
	}
	if strings.Contains(s, "token") && (strings.Contains(s, "block_actions") || strings.Contains(s, "api_app_id")) {
		s = maskMembers(s, slackTokenRes)
	}
	if containsFold(s, "hooks.slack.com") {
		s = hooksRe.ReplaceAllLiteralString(s, redacted)
	}
	if strings.Contains(s, "actions") {
		s = actionsRe.ReplaceAllLiteralString(s, redacted)
	}
	if containsFold(s, "ticket") {
		s = ticketRe.ReplaceAllString(s, "${1}"+redacted)
	}
	return s
}

// maskMembers replaces the value of each match of res in s with [redacted].
func maskMembers(s string, res []*regexp.Regexp) string {
	for _, re := range res {
		s = re.ReplaceAllString(s, "${1}"+redacted+"${2}")
	}
	return s
}

// containsFold reports whether s holds sub, an ASCII text, in any case.
func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i]|0x20 == sub[0]|0x20 && strings.EqualFold(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func base64URL(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func hexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f'
}

// maskActionIDs masks each maximal run of base64url characters that is a signed action id, and the rest of a run after
// a percent-encoded character when that is one: a form joins the two hex digits of `%22` to the id after them.
func maskActionIDs(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if !base64URL(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && base64URL(s[j]) {
			j++
		}
		from := -1
		switch {
		case buttons.LooksSigned(s[i:j]):
			from = i
		case i > 0 && s[i-1] == '%' && j-i > 2 && hexDigit(s[i]) && hexDigit(s[i+1]) && buttons.LooksSigned(s[i+2:j]):
			from = i + 2
		}
		if from >= 0 {
			b.WriteString(s[last:from])
			b.WriteString(redacted)
			last = j
		}
		i = j
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func maskStart(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range startRe.FindAllStringSubmatchIndex(s, -1) {
		if m[3]-m[2] != tokenLen {
			continue
		}
		b.WriteString(s[last:m[2]])
		b.WriteString(redacted)
		last = m[3]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// maskJSON masks the JSON s string by string, as decoded, so that no escape hides a secret: a string that is the
// token of an account_link event becomes [redacted], and a string that holds a signed action id or a `/start` token is
// written again with it masked; a token of an account_link event is also replaced wherever else it stands, when it
// has the length of a token. s that is no JSON is returned as it is.
func maskJSON(s string) string {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return s
	}
	tokens := linkTokens(v, nil)
	d = json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var b strings.Builder
	var last, prev int64
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		end := d.InputOffset()
		if str, ok := tok.(string); ok {
			masked := redacted
			if !slices.Contains(tokens, str) {
				masked = maskActionIDs(str)
				if strings.Contains(masked, "/start") {
					masked = maskStart(masked)
				}
			}
			if masked != str {
				start := prev + int64(strings.IndexByte(s[prev:end], '"'))
				b.WriteString(s[last:start])
				b.WriteString(quote(masked))
				last = end
			}
		}
		prev = end
	}
	b.WriteString(s[last:])
	s = b.String()
	for _, t := range tokens {
		if len(t) >= tokenLen {
			s = strings.ReplaceAll(s, t, redacted)
		}
	}
	return s
}

func linkTokens(v any, out []string) []string {
	switch x := v.(type) {
	case map[string]any:
		if t, ok := x["token"].(string); ok && x["type"] == "account_link" && t != "" {
			out = append(out, t)
		}
		for _, e := range x {
			out = linkTokens(e, out)
		}
	case []any:
		for _, e := range x {
			out = linkTokens(e, out)
		}
	}
	return out
}

// quote is s as a JSON string, without the escapes of HTML.
func quote(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// sanitize replaces the bytes of s that are not UTF-8, and NUL, which PostgreSQL stores in neither text nor jsonb,
// with U+FFFD.
func sanitize(s string) string {
	if utf8.ValidString(s) && !strings.ContainsRune(s, 0) {
		return s
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, string(utf8.RuneError)), "\x00", string(utf8.RuneError))
}

// clean is s as a record stores a URL, a header or an error: shape-masked and sanitized.
func clean(s string) string { return sanitize(maskShape(s)) }

// NotificationOperation and NotificationPath are sendNotification of the Bridge protocol (C-30.FR-2), whose records
// mask the contact and the text of every notification, the code of a contact included, whatever the request's
// Secrets held: the contact is personal data and the text names Alert Groups or carries a code (C-23.FR-3 revised
// for L2).
const (
	NotificationOperation = "sendNotification"
	NotificationPath      = "/v1/notifications"
)

// notification reports whether the record of operation to rawURL is one of sendNotification.
func notification(operation, rawURL string) bool {
	if operation == NotificationOperation {
		return true
	}
	path, _, _ := strings.Cut(rawURL, "?")
	return strings.HasSuffix(path, NotificationPath)
}

// maskNotification replaces the values of the members contact and text in s with [redacted], in JSON, in JSON a form
// carries and in JSON inside a JSON string. A contact in free text outside a JSON member is masked only when it has
// bridge.MinMaskedLength characters or more, as a secret of its request (docs/operations/request-log.md).
func maskNotification(s string) string {
	if !strings.Contains(s, "contact") && !strings.Contains(s, "text") {
		return s
	}
	return notificationMembers.Mask(maskMembers(s, notificationRes))
}

// A positive chat_id names a private Telegram chat. Outbound has already
// redacted that value throughout a normal request and its answer. Also recognize
// its marker and mask other user and chat ids, including a partial answer. Keep
// the text and message_id as for a channel post.
var (
	callbackKey   = regexp.MustCompile(`(?i)"callback_query"\s*:`)
	memberKey     = regexp.MustCompile(`("(?:[^"\\]|\\.)*")\s*:`)
	privateFields = []string{"id", "user_id", "chat_id", "first_name", "last_name", "username", "chat_instance", "data", "callback_data"}
	privateChat   = regexp.MustCompile(`\"chat_id\"\s*:\s*\"?([1-9][0-9]*|\[redacted\])`)
	privateID     = regexp.MustCompile(`("(?:chat_id|id|user_id)"\s*:\s*)\"?(?:[0-9]+|\[redacted\])\"?`)
)

func telegramAccount(operation string, request []byte) string {
	if operation == "sendMessage" || operation == "editMessageText" {
		if m := privateChat.FindSubmatch(request); m != nil {
			return string(m[1])
		}
	}
	return ""
}

// textOf is body as a record stores it (C-23.FR-2, FR-3): shape-masked, sanitized and cut to at most BodyMax bytes at
// a character boundary, the masking first so that no part of a secret survives the cut; full is the size of body and
// cut whether the text was cut.
func textOf(body []byte) (text string, full int64, cut bool) {
	return maskedTextOf(body, false)
}

// maskedTextOf is textOf, with the members of a notification masked too when notification is set.
func maskedTextOf(body []byte, notification bool) (text string, full int64, cut bool) {
	return recordTextOf(body, notification, "", 0)
}

func recordTextOf(body []byte, notification bool, account string, original int64) (text string, full int64, cut bool) {
	text = string(body)
	// An operation mask supplies the original size. It already inspected
	// the JSON before secret substitution, which can split even a number.
	// On a webhook inspect the original here, before any shape masking.
	if original == 0 && account == "" {
		text = maskTelegramUpdates(text)
	}
	text = clean(text)
	if account != "" {
		text = privateID.ReplaceAllString(text, `${1}"[redacted]"`)
		if account != redacted {
			text = strings.ReplaceAll(text, account, redacted)
		}
	}
	if notification {
		text = maskNotification(text)
	}
	full = original
	if full == 0 {
		full = int64(len(body))
	}
	if len(text) <= BodyMax {
		return text, full, original > BodyMax
	}
	i := BodyMax
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	return text[:i], full, true
}

// MaskTelegramPoll protects private callbacks, signed actions and /start
// tokens before general Secrets can overwrite part of the original JSON.
func MaskTelegramPoll(r *outbound.Record) {
	if len(r.ResponseBody) != 0 {
		r.ResponseBody = []byte(maskShape(maskTelegramUpdates(string(r.ResponseBody))))
	}
}

// A copy may arrive before the send response and a button press can
// include the original post long after the session expired. Match the
// mark on each message. Keep the original update and all addresses.
func maskTelegramUpdates(s string) string {
	s = maskPrivatePresses(s)
	if !strings.Contains(s, "🧪") && !strings.Contains(s, `\u`) {
		return s
	}
	if !json.Valid([]byte(s)) {
		if strings.Contains(s, "🧪") || strings.Contains(strings.ToLower(s), `\ud83e\uddea`) {
			return privateBody
		}
		return s
	}

	// Group the fields by their containing message, including nested
	// reply_to_message copies. Keep other updates byte for byte.
	type message struct{ identified, marked bool }
	type field struct {
		parent   *message
		from, to int
	}
	var stack []*message
	var fields []field
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	for {
		token, err := d.Token()
		if err != nil {
			break
		}
		switch token {
		case json.Delim('{'):
			stack = append(stack, &message{})
		case json.Delim('}'):
			stack = stack[:len(stack)-1]
		case "message_id", "is_automatic_forward", "text", "caption", "entities", "caption_entities", "reply_markup":
			const space = " \t\r\n"
			rest := strings.TrimLeft(s[d.InputOffset():], space)
			if !strings.HasPrefix(rest, ":") {
				continue
			}
			m := stack[len(stack)-1]
			start := len(s) - len(strings.TrimLeft(rest[1:], space))
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				return privateBody
			}
			if token == "message_id" || token == "is_automatic_forward" {
				m.identified = m.identified || token == "message_id" || string(raw) == "true"
				continue
			}
			if token == "text" || token == "caption" {
				var text string
				if json.Unmarshal(raw, &text) == nil {
					mark, _, _ := strings.Cut(text, "\n")
					m.marked = m.marked || mark == messages.TestMark("en") || mark == messages.TestMark("ru")
				}
			}
			fields = append(fields, field{m, start, int(d.InputOffset())})
		}
	}
	var out strings.Builder
	last := 0
	for _, f := range fields {
		if f.parent.identified && f.parent.marked {
			out.WriteString(s[last:f.from])
			out.WriteString(privateBody)
			last = f.to
		}
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

// Inspect decoded keys, chat types and actions in both webhook updates and
// getUpdates. Replace only the private callback object. Neighbouring channel
// updates, whitespace, numeric ids and message text keep their original bytes.
func maskPrivatePresses(s string) string {
	if !strings.Contains(s, `\u`) && !callbackKey.MatchString(s) {
		return s
	}
	if !json.Valid([]byte(s)) {
		return maskIncompleteCallback(s)
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	// A Telegram update may split a single press across repeated members.
	// Group them by the opening brace of their enclosing object. A private
	// chat or direct action protects all parts, including earlier ones.
	type part struct {
		update   int64
		from, to int
		data     any
	}
	var parts []part
	var objects []int64
	private := make(map[int64]bool)
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch tok {
		case json.Delim('{'):
			objects = append(objects, d.InputOffset())
		case json.Delim('}'):
			objects = objects[:len(objects)-1]
		}
		if key, ok := tok.(string); !ok || !strings.EqualFold(key, "callback_query") {
			continue
		}
		const space = " \t\r\n"
		rest := strings.TrimLeft(s[d.InputOffset():], space)
		if !strings.HasPrefix(rest, ":") {
			continue // The string was a value.
		}
		start := len(s) - len(strings.TrimLeft(rest[1:], space))
		var v any
		if d.Decode(&v) != nil {
			break
		}
		update := objects[len(objects)-1]
		if !private[update] && privateCallbackMarker(s[start:d.InputOffset()]) {
			private[update] = true
		}
		parts = append(parts, part{update: update, from: start, to: int(d.InputOffset()), data: v})
	}
	var out strings.Builder
	last := 0
	for _, p := range parts {
		if !private[p.update] {
			continue
		}
		maskPrivateFields(p.data)
		out.WriteString(s[last:p.from])
		masked, _ := json.Marshal(p.data) // The value came from JSON with UseNumber.
		out.Write(masked)
		last = p.to
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

// PrivateTelegramPress checks one original update with the same rule
// as the Request log, even if the final message is missing.
func PrivateTelegramPress(update []byte) bool {
	var u struct {
		Press privateCallback `json:"callback_query"`
	}
	return len(update) > 0 && json.Unmarshal(update, &u) == nil && bool(u.Press)
}

type privateCallback bool

// UnmarshalJSON sees each callback_query member in order, even null.
func (p *privateCallback) UnmarshalJSON(raw []byte) error {
	if !bool(*p) && privateCallbackMarker(string(raw)) {
		*p = true
	}
	return nil
}

// Scan the original callback tokens, including every repeated key.
// A later member can overwrite a private marker or fail type checking
// altogether. Either way the earlier account still needs masking.
func privateCallbackMarker(s string) bool {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	for {
		tok, err := d.Token()
		if err != nil {
			return false
		}
		key, ok := tok.(string)
		if !ok {
			continue
		}
		chat := strings.EqualFold(key, "type")
		action := strings.EqualFold(key, "data") || strings.EqualFold(key, "callback_data")
		if (!chat && !action) || !strings.HasPrefix(strings.TrimLeft(s[d.InputOffset():], " \t\r\n"), ":") {
			continue
		}
		value, _ := d.Token()
		text, _ := value.(string)
		if chat && text == "private" || action && buttons.LooksDirect(text) {
			return true
		}
	}
}

func maskPrivateFields(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, field := range x {
			if slices.ContainsFunc(privateFields, func(name string) bool { return strings.EqualFold(name, k) }) {
				x[k] = redacted
			} else {
				maskPrivateFields(field)
			}
		}
	case []any:
		for _, field := range x {
			maskPrivateFields(field)
		}
	}
}

// A cut or malformed record may end before the chat type, or an upstream
// mask may already have replaced a number with an unquoted marker. Keep
// the prefix but drop the incomplete callback from its first member key.
func maskIncompleteCallback(s string) string {
	for rest := s; len(rest) > 0; {
		match := memberKey.FindStringSubmatchIndex(rest)
		if match == nil {
			break
		}
		var key string
		if json.Unmarshal([]byte(rest[match[2]:match[3]]), &key) == nil && strings.EqualFold(key, "callback_query") {
			return s[:len(s)-len(rest)+match[1]] + quote(redacted)
		}
		rest = rest[match[1]:]
	}
	return s
}

// A private chat is identifiable even when the messenger assigns an opaque
// id to it. In particular a Mattermost patch carries no channel or buttons.
type directKey struct{}

// WithDirect marks the requests of a Mattermost, Slack or Bridge direct message,
// including a private answer. The extra secrets also cover outbound's URL,
// built after the per-request mask.
func WithDirect(ctx context.Context, ids ...logging.Secret) context.Context {
	return context.WithValue(outbound.WithSecrets(ctx, ids...), directKey{}, true)
}

// DirectMask is the per-request mask for the client. It runs on copies of
// both bodies before credential redaction can change their size or syntax.
func DirectMask(ctx context.Context) func(*outbound.Record) {
	if ctx.Value(directKey{}) == true {
		return maskDirect
	}
	return nil
}

const privateBody = `"[redacted]"`

// WithEditor marks one interactive write or removal of a test post. Its URL may
// carry a message ID, its headers the operation key and either body may
// include any part of the draft or a provider's echo of private data.
func WithEditor(ctx context.Context, ids ...string) context.Context {
	secrets := make([]logging.Secret, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			secrets = append(secrets, logging.Secret(id))
		}
	}
	return outbound.WithSingleAttempt(outbound.WithSecrets(ctx, secrets...), maskEditor)
}

func maskEditor(r *outbound.Record) {
	if len(r.RequestBody) != 0 {
		r.RequestBody = []byte(privateBody)
	}
	if len(r.ResponseBody) != 0 {
		r.ResponseBody = []byte(privateBody)
	}
	r.RequestHeader, r.ResponseHeader = nil, nil
	if r.Error != "" {
		r.Error = redacted
	}
}

// A press and a provider's reply can repeat private data in any field,
// including malformed text and header names. Keep the protocol structure,
// typed results and error class. Never copy free text from a private chat.
func maskDirect(r *outbound.Record) {
	if len(r.RequestBody) > 0 {
		if r.RequestBodyBytes == 0 {
			r.RequestBodyBytes = int64(len(r.RequestBody))
		}
		if r.Operation == OperationInteractive && r.Method != MethodWebSocket && !json.Valid(r.RequestBody) {
			form, _ := url.ParseQuery(string(r.RequestBody))
			r.RequestBody = []byte("payload=" + url.QueryEscape(string(directJSON([]byte(form.Get("payload"))))))
		} else {
			r.RequestBody = directJSON(r.RequestBody)
		}
	}
	if len(r.ResponseBody) > 0 {
		if r.ResponseBodyBytes == 0 {
			r.ResponseBodyBytes = int64(len(r.ResponseBody))
		}
		r.ResponseBody = directJSON(r.ResponseBody)
	}
	r.RequestHeader, r.ResponseHeader = directHeaders(r.RequestHeader), directHeaders(r.ResponseHeader)
	if r.Error != "" {
		r.Error = redacted
	}
	if r.URL != "" {
		r.URL = directURL(*r)
	}
}

func directURL(r outbound.Record) string {
	switch r.Operation {
	case "sendDirectMessage":
		return "/v1/direct-messages"
	case "editDirectMessage":
		return "/v1/direct-messages/" + redacted
	case "answerEvent":
		return "/v1/answers"
	case "pollEvents":
		return "/v1/events"
	case OperationPush:
		return "/api/v1/callbacks/bridge/" + redacted
	case "getUser":
		return "/api/v4/users/" + redacted
	case "getMe":
		return "/api/v4/users/me"
	case "createDirectChannel":
		return "/api/v4/channels/direct"
	case "createPost":
		return "/api/v4/posts"
	case "patchPost":
		return "/api/v4/posts/" + redacted + "/patch"
	case "createPostEphemeral":
		return "/api/v4/posts/ephemeral"
	case "chat.postMessage", "chat.update", "chat.postEphemeral":
		return "/api/" + r.Operation
	case "response_url":
		return "/actions/" + redacted
	case OperationPress:
		return "/api/v1/callbacks/mattermost/" + redacted
	case OperationInteractive:
		if r.Method == MethodWebSocket {
			return "wss://" + redacted + "/link/"
		}
		return "/api/v1/callbacks/slack/" + redacted
	}
	return redacted
}

func directHeaders(h http.Header) http.Header {
	out := make(http.Header)
	for _, key := range []string{"Authorization", "Cookie", "Set-Cookie", "X-Slack-Signature"} {
		if h.Get(key) != "" {
			out.Set(key, redacted)
		}
	}
	switch ct := h.Get("Content-Type"); ct {
	case "application/json", "application/json; charset=utf-8", "application/x-www-form-urlencoded", "application/problem+json":
		out.Set("Content-Type", ct)
	}
	if n, err := strconv.ParseUint(h.Get("Retry-After"), 10, 31); err == nil {
		out.Set("Retry-After", strconv.FormatUint(n, 10))
	}
	return out
}

func directJSON(body []byte) []byte {
	var data any
	if json.Unmarshal(body, &data) != nil {
		return []byte(privateBody)
	}
	safe, _ := json.Marshal(directFields("", data, 0))
	return safe
}

// Keep only protocol field names. Neither a duplicate member nor an
// arbitrary error id may carry a private address into the record.
func directFields(key string, value any, depth int) any {
	if depth > 12 {
		return redacted
	}
	switch v := value.(type) {
	case map[string]any:
		for k, field := range v {
			switch k {
			case "chat_id", "direct_chat_id", "message_id", "user_external_id", "body", "layout", "buttons", "data", "external_id", "events", "replayed",
				"ok", "error", "status_code", "type", "channel", "channel_id", "user", "user_id", "delete_at", "id", "ts", "message_ts",
				"text", "message", "post", "post_id", "props", "attachments", "actions", "action", "action_id", "integration", "context", "key_id", "secret",
				"blocks", "elements", "options", "selected_option", "value", "response_type", "replace_original", "response_url", "ephemeral_text",
				"payload", "envelope_id", "container", "token", "is_bot", "unfurl_links", "unfurl_media", "url", "fallback":
				v[k] = directFields(k, field, depth+1)
			default:
				delete(v, k)
			}
		}
		return v
	case []any:
		for i, field := range v {
			v[i] = directFields("", field, depth+1)
		}
		return v
	case bool:
		return v
	case float64:
		if key == "status_code" && v >= 100 && v < 600 && v == float64(int(v)) {
			return v
		}
		if key == "delete_at" && v == 0 {
			return v
		}
	case string:
		// Link requests can still be distinguished from confirmations.
		// Rebuild the fixed introduction from the catalogue. Never use
		// a substring of a provider's text or the code itself.
		if key == "text" || key == "message" {
			for _, lang := range messages.Languages {
				prompt := messages.T(lang, "accountLink.code", messages.Args{"code": ""})
				if strings.HasPrefix(v, prompt) {
					return prompt + redacted
				}
			}
		}
		if key == "type" || key == "response_type" {
			switch v {
			case "D", "interactive", "block_actions", "message", "message_attachment", "ephemeral", "section", "actions", "button", "static_select", "mrkdwn", "plain_text":
				return v
			}
		}
		if key == "error" || key == "id" {
			switch v {
			case "messages_tab_disabled", "cannot_dm_bot", "channel_not_found", "user_not_found", "user_deactivated",
				"account_inactive", "invalid_auth", "not_authed", "token_revoked", "token_expired", "missing_scope", "message_not_found",
				"internal_error", "service_unavailable", "request_timeout", "ratelimited", "invalid_blocks", "msg_too_long", "invalid_attachments", "no_text", "block_mismatch",
				"api.channel.create_direct_channel.invalid_user.app_error", "api.context.permissions.app_error":
				return v
			}
		}
	}
	return redacted
}

// Recognize private records also at the writer. Code messages and presses
// can arrive without an adapter, and a rejected press without a binding.
func privateRecord(direction string, r outbound.Record) bool {
	if direction == DirectionInbound {
		switch r.Operation {
		case OperationPush:
			return PrivateBridgeEvent(r.RequestBody)
		case OperationPress:
			return privateAction(r.RequestBody, false)
		case OperationInteractive:
			if r.Method == MethodWebSocket || bytes.HasPrefix(bytes.TrimSpace(r.RequestBody), []byte("{")) {
				return PrivateSlackAction(r.RequestBody)
			}
			form, err := url.ParseQuery(string(r.RequestBody))
			if err != nil || len(form["payload"]) == 0 {
				return true
			}
			for _, payload := range form["payload"] {
				if PrivateSlackAction([]byte(payload)) {
					return true
				}
			}
		}
		return false
	}
	switch r.Operation {
	case "getUser", "createDirectChannel", "sendDirectMessage", "editDirectMessage":
		return true
	case "createPost", "patchPost", "createPostEphemeral", "response_url":
		return string(r.RequestBody) == privateBody || r.Operation == "createPost" && r.RequestBodyBytes == 0 && bytes.Contains(r.RequestBody, []byte("action")) && privateAction(r.RequestBody, false)
	case "chat.postMessage", "chat.update", "chat.postEphemeral":
		var to struct{ Channel string }
		return string(r.RequestBody) == privateBody || json.Unmarshal(r.RequestBody, &to) == nil &&
			(strings.HasPrefix(to.Channel, "U") || strings.HasPrefix(to.Channel, "W") || strings.HasPrefix(to.Channel, "D") || to.Channel == redacted)
	}
	return false
}

// PrivateSlackAction identifies private data in a Slack payload or envelope.
// Use the same decision for the inbound record, answers and press errors.
func PrivateSlackAction(body []byte) bool {
	return privateAction(body, true)
}

// Inspect every occurrence, including duplicate keys and escaped values. A
// malformed or incomplete callback cannot safely be attributed to a channel.
func privateAction(body []byte, slack bool) bool {
	if !json.Valid(body) {
		return true
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var previous string
	for {
		token, err := decoder.Token()
		if err != nil {
			return err != io.EOF
		}
		s, _ := token.(string)
		if (strings.EqualFold(previous, "action") || strings.EqualFold(previous, "value")) && buttons.LooksDirect(s) {
			return true
		}
		if slack && (strings.EqualFold(previous, "channel_id") || strings.EqualFold(previous, "id")) && strings.HasPrefix(s, "D") {
			return true
		}
		previous = s
	}
}

// MaskBridgePoll keeps the ordinary events of a batch. Even their cursors
// and headers may repeat a private identifier from a previous batch.
func MaskBridgePoll(r *outbound.Record) {
	if r.Status != http.StatusOK || r.Error != "" || r.Outcome != "" && r.Outcome != outbound.OutcomeOK {
		maskDirect(r)
		return
	}
	events := bridgePollEvents(r.ResponseBody, r.ResponseBodyBytes != 0)
	if events == nil {
		maskDirect(r)
		return
	}
	ordinary := events[:0]
	for _, event := range events {
		if len(event) == 0 || event[0] != '{' {
			maskDirect(r)
			return
		}
		if !privateBridgePollEvent(event) {
			ordinary = append(ordinary, event)
		}
	}
	if r.ResponseBodyBytes == 0 {
		r.ResponseBodyBytes = int64(len(r.ResponseBody))
	}
	r.URL, _, _ = strings.Cut(r.URL, "?")
	r.RequestHeader, r.ResponseHeader = directHeaders(r.RequestHeader), directHeaders(r.ResponseHeader)
	r.ResponseBody, _ = json.Marshal(struct {
		Events []json.RawMessage `json:"events"`
	}{ordinary})
}

// Read each envelope member once so that a duplicate cannot hide a malformed
// batch. At the writer a client mask has already removed next_cursor and
// supplied the original size.
func bridgePollEvents(body []byte, masked bool) []json.RawMessage {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if token, _ := d.Token(); token != json.Delim('{') {
		return nil
	}
	var events []json.RawMessage
	var cursor *string
	for d.More() {
		key, _ := d.Token()
		switch key {
		case "events":
			if events != nil || d.Decode(&events) != nil || events == nil {
				return nil
			}
		case "next_cursor":
			if cursor != nil || d.Decode(&cursor) != nil || cursor == nil || utf8.RuneCountInString(*cursor) > 1024 {
				return nil
			}
		default:
			// Discard extensions. Keep the full mask for case variants
			// of known names, even though the client ignores them.
			name, _ := key.(string)
			var ignored json.RawMessage
			if strings.EqualFold(name, "events") || strings.EqualFold(name, "next_cursor") || d.Decode(&ignored) != nil {
				return nil
			}
		}
	}
	if !masked && cursor == nil {
		return nil
	}
	return events
}

// In a complete poll event the name of a private field can also occur in
// ordinary Thread text. Inspect every member, including repeated names.
func privateBridgePollEvent(body []byte) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	for {
		token, err := d.Token()
		if err != nil {
			return err != io.EOF
		}
		key, ok := token.(string)
		if !ok || !bytes.HasPrefix(bytes.TrimLeft(body[d.InputOffset():], " \t\r\n"), []byte(":")) {
			continue
		}
		if strings.EqualFold(key, "direct_chat_id") {
			return true
		}
		if strings.EqualFold(key, "data") {
			value, _ := d.Token()
			if data, ok := value.(string); !ok || buttons.LooksDirect(data) {
				return true
			}
		}
	}
}

// PrivateBridgeEvent checks every occurrence, including duplicate keys and escaped field names.
// A rejected or cut-off payload cannot safely be ruled out.
func PrivateBridgeEvent(body []byte) bool {
	if !json.Valid(body) {
		return true
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	previous := ""
	for {
		token, err := d.Token()
		if err != nil {
			return err != io.EOF
		}
		value, _ := token.(string)
		if strings.Contains(strings.ToLower(value), "direct_chat_id") || strings.EqualFold(previous, "data") && buttons.LooksDirect(value) {
			return true
		}
		previous = value
	}
}
