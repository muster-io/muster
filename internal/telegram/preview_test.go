// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// TestPreviewMessage is C-38.FR-12 for Telegram: the preview's HTML and inline keyboard are those of an edit of the
// Root message, laid out by the adapter's message — Quiet, without Mentions — with alert data escaped for Telegram
// HTML, the fields as lines "{name}: {value}" and the buttons in their rows; a message too long for Telegram is
// shortened as delivery shortens it, and one without buttons has no rows.
func TestPreviewMessage(t *testing.T) {
	m := root(messages.ColourFiring)
	html, raw, err := PreviewMessage(m)
	if err != nil {
		t.Fatal(err)
	}
	want := new(Adapter).message(delivery.Call{}, writer{}, m, "")
	wantRaw, err := json.Marshal(want.ReplyMarkup.InlineKeyboard)
	if err != nil {
		t.Fatal(err)
	}
	if html != want.Text || string(raw) != string(wantRaw) {
		t.Errorf("preview\n%s\n%s\nwant\n%s\n%s", html, raw, want.Text, wantRaw)
	}
	var rows [][]inlineButton
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "Route: &lt;Infra&gt;") || !strings.Contains(html, "&lt;prod&gt;") ||
		strings.Contains(html, "<Infra>") || len(rows) != 3 || rows[0][0].Text != "Ack" ||
		rows[0][0].CallbackData != "a-acknowledge0" {
		t.Errorf("html\n%s\nrows %+v", html, rows)
	}
	long := m
	long.Summary = strings.Repeat("s", 2*LengthLimit)
	if html, _, err := PreviewMessage(long); err != nil || length(html) > LengthLimit || strings.Contains(html, "sss") {
		t.Errorf("long = %d, %v", length(html), err)
	}
	bare := m
	bare.Buttons = []messages.Button{}
	if _, raw, err := PreviewMessage(bare); err != nil || string(raw) != "[]" {
		t.Errorf("without buttons = %s, %v", raw, err)
	}
}

// TestPreviewFit is C-38.FR-12 for Telegram at the boundary: the fit counts UTF-16 code units, as Telegram does, so a
// description of emoji that keeps the message within 4,096 characters but takes it past 4,096 code units goes, from
// the fit and from the text, though the whole message counted in characters would have kept it; ten code units fewer
// than the limit and it stays in both. The fit's length is that of the text, in code units.
func TestPreviewFit(t *testing.T) {
	m := root(messages.ColourFiring)
	m.Description = ""
	base := PreviewFit(m).Length
	for _, tc := range []struct {
		units int
		cut   []string
	}{{LengthLimit - base - 10, nil}, {LengthLimit - base + 10, []string{messages.CutDescription}}} {
		fits := m
		fits.Description = strings.Repeat("🔥", tc.units/2)
		f := PreviewFit(fits)
		html, _, err := PreviewMessage(fits)
		kept := strings.Contains(html, "🔥🔥🔥")
		if err != nil || !slices.Equal(f.Cut, tc.cut) || f.Length != length(html) || f.Length > LengthLimit ||
			f.Shortened != (tc.cut != nil) || kept != (tc.cut == nil) {
			t.Errorf("%d units: cut %v, length %d of %d, description in the text %v", tc.units, f.Cut, f.Length,
				length(html), kept)
		}
		if whole := messages.FitTo(fits, LengthLimit, messages.MarkupHTML); tc.cut != nil && len(whole.Cut) != 0 {
			t.Errorf("the whole message counted in characters is over too, cut %v: no boundary", whole.Cut)
		}
	}
}

func TestTelegramProfileParsedBudget(t *testing.T) {
	const text = `<s><b><a href="https://example.org/?a=1&amp;b=2">🧑‍🚒é&amp;&lt;</a></b></s>`
	for _, size := range []int{4095, 4096, 4097} {
		m := messages.Message{Kind: messages.KindReply, Language: "en", Blocks: []messages.ProfileBlock{{Kind: "custom_text", Format: "html", Text: text + strings.Repeat("x", size-9)}}}
		p := ProfilePayload("-100", false)(messages.ProfilePreview{Message: m})
		b := messages.MeasureProfile(messages.MarkupHTML, 0, p)
		if b.Used != size || b.Fits != (size <= LengthLimit) || b.Unit != "utf16_after_html" || !strings.Contains(string(p.Request), `"chat_id":-100`) {
			t.Fatalf("size %d budget %+v %.150s", size, b, p.Request)
		}
	}
}

func TestTelegramProfileExpandableQuote(t *testing.T) {
	const quote = "<blockquote expandable><b>one</b></blockquote>"
	m := messages.Message{Kind: messages.KindRoot, Language: "en",
		Blocks: []messages.ProfileBlock{{Kind: "custom_text", Format: "html", Text: quote}}}
	for _, test := range []bool{false, true} {
		p := ProfilePayload("-100", test)(messages.ProfilePreview{Message: m})
		want, units := quote, 3
		if test {
			want = messages.TestMark("en") + "\n" + quote
			units += length(messages.TestMark("en")) + 1
		}
		if b := messages.MeasureProfile(messages.MarkupHTML, 0, p); p.Body != want || !b.Fits || b.Used != units {
			t.Fatalf("test %v: %+v %q", test, b, p.Body)
		}
	}
	for _, bad := range []string{"<b expandable>one</b>", "<blockquote other>one</blockquote>", "<blockquote expandable><b>one</blockquote></b>"} {
		if messages.MeasureProfile(messages.MarkupHTML, 0, messages.ProfilePayload{Body: bad}).Fits {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestSimulationPayload(t *testing.T) {
	render := SimulationPayload("-10001", "-10002")
	head := &messages.HeaderBlock{Text: "heading", URL: "https://m.example.org", Color: "#ff0000", Status: "firing"}
	p := messages.ProfilePreview{Message: messages.Message{Kind: messages.KindRoot, Colour: messages.ColourFiring, Language: "en",
		Blocks: []messages.ProfileBlock{{Kind: "heading", Header: head}, {Kind: "custom_text", Text: "body"}}}}
	got, want := render(p), ProfilePayload("-10001", false)(p)
	if string(got.Request) != string(want.Request) || !strings.Contains(got.Body, "body") {
		t.Fatalf("root differs: %s, want %s", got.Request, want.Request)
	}
	p.Message.Kind = messages.KindReply
	p.Message.Blocks = []messages.ProfileBlock{{Kind: "thread_event", Text: "reply"}}
	reply := render(p)
	var wire map[string]any
	if err := json.Unmarshal(reply.Request, &wire); err != nil || !strings.Contains(reply.Body, "reply") ||
		wire["reply_parameters"] == nil || wire["chat_id"] != float64(-10002) || wire["disable_notification"] != true {
		t.Fatalf("wrong reply request: %s, %v", reply.Request, err)
	}
}
