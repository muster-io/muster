// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package cli

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// secretFile writes content to a file of the test and returns its path.
func secretFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestBridgeCheckUsage: a broken invocation exits 2 with the usage before any request, and never shows what a secret
// file holds.
func TestBridgeCheckUsage(t *testing.T) {
	token := secretFile(t, "token", fakebridge.SecondToken+"\n")
	malformed := "whsec_not-base64-" + fakebridge.SecondToken
	missing := filepath.Join(t.TempDir(), "none")
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"no URL", "the bridge URL is required", []string{"--token-file", token, "--channel", "c"}},
		{"two URLs", "give exactly one bridge URL", []string{"http://a", "--token-file", token, "http://b"}},
		{"ftp", "the bridge URL is not an absolute http", []string{"ftp://a", "--token-file", token, "--channel", "c"}},
		{"query", "the bridge URL is not an absolute http", []string{"http://a/?x=1", "--token-file", token}},
		{"no token file", "--token-file is required", []string{"http://a", "--channel", "c"}},
		{"long contact", "--contact is longer than 200 characters", []string{"http://a", "--token-file", token,
			"--contact", strings.Repeat("1", 201)}},
		{"unknown flag", "flag provided but not defined: -nope", []string{"http://a", "--nope"}},
		{"push URL", "--push-url is not an absolute http or https URL", []string{"http://a", "--token-file", token,
			"--channel", "c", "--push-url", "localhost:1"}},
		{"push listen", "--push-listen is not a host and port", []string{"http://a", "--token-file", token,
			"--channel", "c", "--push-listen", "127.0.0.1"}},
		{"missing token file", "--token-file: open " + missing + ": ", []string{"http://a", "--token-file", missing,
			"--channel", "c"}},
		{"empty token file", "--token-file: the file is empty", []string{"http://a", "--token-file",
			secretFile(t, "empty", " \n"), "--channel", "c"}},
		{"two lines", "--token-file: the file holds more than the secret alone on one line", []string{"http://a",
			"--token-file", secretFile(t, "two", "a\nb\n"), "--channel", "c"}},
		{"large token file", "--token-file: the file is larger than 64 KiB", []string{"http://a", "--token-file",
			secretFile(t, "large", strings.Repeat("x", maxSecretFile+1)), "--channel", "c"}},
		{"directory", "--token-file: read ", []string{"http://a", "--token-file", t.TempDir(), "--channel", "c"}},
		{"malformed push secret", "--push-secret-file does not hold whsec_ followed by base64 of at least 24 bytes",
			[]string{"http://a", "--token-file", token, "--channel", "c", "--push-secret-file",
				secretFile(t, "push", malformed)}},
		{"short push secret", "--push-secret-file does not hold whsec_ followed by base64 of at least 24 bytes",
			[]string{"http://a", "--token-file", token, "--channel", "c", "--push-secret-file",
				secretFile(t, "short", "whsec_dHdlbnR5LXRocmVlLWJ5dGUta2V5ISE=\n")}},
		{"unreadable push secret", "--push-secret-file: open ", []string{"http://a", "--token-file", token,
			"--channel", "c", "--push-secret-file", missing}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := BridgeCheckCommand(t.Context(), tc.args, &stdout, &stderr)
			if code != exitUsage || stdout.Len() != 0 ||
				!strings.HasPrefix(stderr.String(), "muster bridge check: "+tc.want) ||
				!strings.HasSuffix(stderr.String(), "\n\n"+bridgeUsage) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			if strings.Contains(stderr.String(), fakebridge.SecondToken) {
				t.Fatalf("a secret reached standard error: %q", stderr.String())
			}
		})
	}
}

// TestBridgeCommand: muster bridge without a command or with an unknown one exits 2, and help prints the usage.
func TestBridgeCommand(t *testing.T) {
	for _, tc := range []struct {
		args               []string
		code               int
		stdout, stderrHead string
	}{
		{[]string{"bridge"}, exitUsage, "", bridgeUsage},
		{[]string{"bridge", "frobnicate"}, exitUsage, "", "muster bridge: unknown command \"frobnicate\"\n\n"},
		{[]string{"bridge", "help"}, exitOK, bridgeUsage, ""},
		{[]string{"bridge", "--help"}, exitOK, bridgeUsage, ""},
		{[]string{"bridge", "check", "--help"}, exitOK, bridgeUsage, ""},
		{[]string{"bridge", "check"}, exitUsage, "", "muster bridge check: the bridge URL is required\n\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(tc.args, &stdout, &stderr)
		if code != tc.code || stdout.String() != tc.stdout || !strings.HasPrefix(stderr.String(), tc.stderrHead) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.args, code, stdout.String(), stderr.String())
		}
	}
	if !strings.Contains(usage, "  bridge    bridge check <url>") {
		t.Error("the usage does not name muster bridge")
	}
}

// TestBridgeCheckAgainstTheFake is C-22.FR-21 through the command: flags before or after the URL, every step against
// the fake with every feature, exit 1 when a step fails, and the token in no output.
func TestBridgeCheckAgainstTheFake(t *testing.T) {
	f := fakebridge.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
	token := secretFile(t, "token", fakebridge.SecondToken+"\n")
	flags := []string{"--token-file", token, "--channel", "ch-alerts", "--forbidden-channel", "ch-nobot", "--handle",
		"alice", "--no-interactive"}
	// A code-only bridge can have its own CHAT_ID and omit the replay flag.
	if err := f.SetFault(fakeserver.Fault{Path: "/v1/direct-messages", Status: http.StatusCreated,
		Body: `{"message_id":"code","CHAT_ID":42}`, Times: 1}); err != nil {
		t.Fatal(err)
	}
	var outs []string
	for _, args := range [][]string{append([]string{f.URL()}, flags...), append(append([]string{}, flags...),
		f.URL()+"/")} {
		var stdout, stderr bytes.Buffer
		if code := BridgeCheckCommand(t.Context(), args, &stdout, &stderr); code != exitOK || stderr.Len() != 0 {
			t.Fatalf("%v: exit %d, stdout %s, stderr %s", args, code, stdout.String(), stderr.String())
		}
		outs = append(outs, stdout.String())
	}
	want := "PASS info\nROLES messenger\nPASS channel_check\nPASS post\nPASS replayed_key\nPASS buttons\nPASS edit\n" +
		"PASS thread_reply\n" +
		"PASS thread_ref\nPASS forbidden_channel\nPASS user_lookup\nPASS direct_message\nSKIP direct_message_page: the bridge does not offer direct_messages.pages\n" +
		"SKIP structured_blocks: the bridge does not offer structured_blocks\nSKIP edit_thread_reply: the bridge does not offer edit_thread_replies\nPASS delete\nPASS poll\n" +
		"SKIP press: --no-interactive\nSKIP push: --no-interactive\nPASS answer\n" +
		"SKIP notification: the bridge is not in the role gateway\n" +
		"SKIP notification_acknowledged: the bridge is not in the role gateway\n"
	if outs[0] != want || outs[1] != want {
		t.Fatalf("stdout\n%s\n%s", outs[0], outs[1])
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, f.URL()+"/_fake/config",
		strings.NewReader(`{"replays":false}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var stdout, stderr bytes.Buffer
	code := BridgeCheckCommand(t.Context(), append([]string{f.URL()}, flags...), &stdout, &stderr)
	if code != exitFailure || !strings.Contains(stdout.String(), "\nFAIL replayed_key: ") || stderr.Len() != 0 ||
		strings.Contains(stdout.String()+stderr.String(), fakebridge.SecondToken) {
		t.Fatalf("exit %d, stdout %s, stderr %s", code, stdout.String(), stderr.String())
	}
}

// TestBridgeCheckInterrupted: a check whose context ended says so and exits 1.
func TestBridgeCheckInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer
	code := BridgeCheckCommand(ctx, []string{"http://127.0.0.1:1", "--token-file",
		secretFile(t, "token", "t"), "--channel", "c", "--push-secret-file",
		secretFile(t, "push", "whsec_aW50ZXJydXB0ZWQtY2hlY2stcHVzaC1zZWNyZXQtMzI=\n")}, &stdout, &stderr)
	if code != exitFailure || stdout.Len() != 0 || stderr.String() != "muster bridge check: interrupted\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

// waitWriter is the standard output of an interactive check: it hands each line to on as soon as it is written.
type waitWriter struct {
	mu      sync.Mutex
	pending string
	out     strings.Builder
	on      func(line string)
}

func (w *waitWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.out.Write(p)
	w.pending += string(p)
	for {
		line, rest, ok := strings.Cut(w.pending, "\n")
		if !ok {
			return len(p), nil
		}
		w.pending = rest
		w.on(line)
	}
}

// TestBridgeCheckGateway is C-22.FR-21 as revised and C-30.FR-2 through the command: against the fake's gateway bot,
// without --channel, the output names the roles, skips the messenger's steps, sends a notification to --contact and,
// interactively, passes notification_acknowledged once the fake acknowledges it; a check without --contact skips both
// gateway steps; a check of a messenger without --channel is a usage error once info named the role, exit 2, before any
// step of the messenger.
func TestBridgeCheckGateway(t *testing.T) {
	f := fakebridge.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
	token := secretFile(t, "token", fakebridge.GatewayToken+"\n")
	stdout := &waitWriter{on: func(line string) {
		if _, id, ok := strings.Cut(line, ", notification_id "); ok && strings.HasPrefix(line, "WAIT ") {
			if _, err := f.Acknowledge(t.Context(), fakebridge.Acknowledge{NotificationID: id}); err != nil {
				t.Error(err)
			}
		}
	}}
	var stderr bytes.Buffer
	code := BridgeCheckCommand(t.Context(), []string{f.URL(), "--token-file", token, "--contact", " +10000000001 "},
		stdout, &stderr)
	out := stdout.out.String()
	if code != exitOK || stderr.Len() != 0 || !strings.HasPrefix(out, "PASS info\nROLES gateway\n"+
		"SKIP channel_check: the bridge is not in the role messenger\n") ||
		!strings.HasSuffix(out, "PASS answer\nPASS notification\nWAIT notification_acknowledged: acknowledge the "+
			"notification sent to the contact within 5m0s, notification_id n1\nPASS notification_acknowledged\n") ||
		strings.Contains(out, fakebridge.GatewayToken) {
		t.Fatalf("exit %d, stdout\n%s\nstderr %s", code, out, stderr.String())
	}
	if ns := f.Notifications(); len(ns) != 1 || ns[0].Contact != "+10000000001" {
		t.Errorf("notifications %+v", ns)
	}

	var plain bytes.Buffer
	if code := BridgeCheckCommand(t.Context(), []string{f.URL(), "--token-file", token}, &plain, &stderr); code !=
		exitOK || !strings.HasSuffix(plain.String(), "SKIP notification: no --contact\n"+
		"SKIP notification_acknowledged: no --contact\n") {
		t.Fatalf("without --contact: exit %d, stdout\n%s", code, plain.String())
	}
	plain.Reset()
	stderr.Reset()
	messenger := secretFile(t, "messenger", fakebridge.SecondToken)
	if code := BridgeCheckCommand(t.Context(), []string{f.URL(), "--token-file", messenger}, &plain, &stderr); code !=
		exitUsage || plain.String() != "PASS info\nROLES messenger\n" || stderr.String() != "muster bridge check: "+
		"--channel is required for a bridge in the role messenger\n\n"+bridgeUsage {
		t.Fatalf("a messenger without --channel: exit %d, stdout\n%s\nstderr\n%s", code, plain.String(),
			stderr.String())
	}
	if ms := f.Messages(); len(ms) != 0 {
		t.Errorf("a messenger step ran without --channel: %+v", ms)
	}
}
