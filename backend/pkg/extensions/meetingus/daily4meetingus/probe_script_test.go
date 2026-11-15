package daily4meetingus

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The probe script (testdata/live-stream-probe.sh) is run here only against
// a fake curl on PATH: no network, no account. These tests pin its guards
// (sneat-work#87 review: room-name whitelist, xtrace refusal, secret shape,
// error-code allowlist).

const (
	probeKey     = "probe-test-api-key-0123456789abcdef"
	probeRTMPKey = "probe-test-stream-key-fedcba9876543210"
)

// fakeCurl logs each request's URL (from the --config file) to $FAKE_LOG and
// answers {"error": $FAKE_ERR} (or {}) with HTTP 200.
const fakeCurl = `#!/usr/bin/env bash
cfg=""
while [ $# -gt 0 ]; do
	case $1 in --config) cfg=$2; shift ;; esac
	shift
done
grep '^url = ' "$cfg" >>"$FAKE_LOG"
cat >/dev/null
if [ -n "${FAKE_ERR:-}" ]; then printf '{"error":"%s"}' "$FAKE_ERR"; else printf '{}'; fi
printf '\n200'
`

type probeRun struct {
	out, log string
	code     int
}

func runProbe(t *testing.T, args []string, env ...string) probeRun {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s not installed: CI must run the probe guards", tool)
			}
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fakeCurl), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "requests.log")
	cmd := exec.Command("bash", append(args, filepath.Join("testdata", "live-stream-probe.sh"))...)
	cmd.Env = append([]string{
		"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + dir,
		"FAKE_LOG=" + logPath,
		"DAILY_API_KEY=" + probeKey,
		"RTMP_URL=rtmp://ingest.invalid/live",
		"RTMP_KEY=" + probeRTMPKey,
	}, env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	logged, _ := os.ReadFile(logPath)
	return probeRun{out: string(out), log: string(logged), code: code}
}

func TestProbeRefusesUnsafeCallRoom(t *testing.T) {
	for _, room := range []string{
		"grouptest-x/../../domain-config?",
		"grouptest-x/../../webhooks?",
		"grouptest-x/../grouptest-x/recordings/start?",
		"grouptest-x#frag",
		"grouptest-x?a=b",
		"grouptest-UPPER",
		"grouptest-",
		"grouptest-" + strings.Repeat("a", 41),
		"other-room",
	} {
		r := runProbe(t, nil, "CALL_ROOM="+room, "SESSION_A=a1", "SESSION_B=b1")
		if r.code != 2 || !strings.Contains(r.out, "CALL_ROOM must match") {
			t.Errorf("%q: exit %d\n%s", room, r.code, r.out)
		}
		if strings.Contains(r.log, "..") || strings.Contains(r.log, "domain-config") || strings.Contains(r.log, "webhooks") {
			t.Errorf("%q reached a URL:\n%s", room, r.log)
		}
	}
	for _, sess := range []string{"a/../b", "a b", "", "ａ1", "é1"} {
		for _, v := range []string{"SESSION_A", "SESSION_B", "CLIP_SESSION"} {
			env := map[string]string{"SESSION_A": "a1", "SESSION_B": "b1"}
			env[v] = sess
			r := runProbe(t, nil, "LC_ALL=en_US.UTF-8", "CALL_ROOM=grouptest-call-1", "SESSION_A="+env["SESSION_A"],
				"SESSION_B="+env["SESSION_B"], "CLIP_SESSION="+env["CLIP_SESSION"])
			if v == "CLIP_SESSION" && sess == "" {
				continue // no clip step: not a refusal
			}
			if r.code != 2 || !strings.Contains(r.out, "must match") {
				t.Errorf("%s=%q: exit %d\n%s", v, sess, r.code, r.out)
			}
		}
	}
}

// Under a UTF-8 locale, bash's bracket ranges match non-ASCII letters; the
// probe pins LC_ALL=C before its checks, so these are refused too.
func TestProbeRefusesNonASCIIRoomUnderUTF8(t *testing.T) {
	for _, loc := range []string{"en_US.UTF-8", "C.UTF-8"} {
		for _, room := range []string{"grouptest-ａ", "grouptest-é", "grouptest-ı", "grouptest-ß", "grouptest-²", "grouptest-℀"} {
			r := runProbe(t, nil, "LC_ALL="+loc, "LANG="+loc, "CALL_ROOM="+room, "SESSION_A=a1", "SESSION_B=b1")
			if r.code != 2 || !strings.Contains(r.out, "CALL_ROOM must match") {
				t.Errorf("%s %q: exit %d\n%s", loc, room, r.code, r.out)
			}
		}
	}
}

// Crafted environments that undo the script's LC_ALL=C pin (sneat-work#87
// review 6891165709): the guards spell their classes out, so a UTF-8 locale
// still matches no non-ASCII letter.
func TestProbeGuardsHoldWhenTheLocalePinIsUndone(t *testing.T) {
	dir := t.TempDir()
	bashEnv := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return "BASH_ENV=" + p
	}
	crafted := map[string][]string{
		"readonly LC_ALL": {bashEnv("readonly.sh", "readonly LC_ALL=en_US.UTF-8\n")},
		"DEBUG trap":      {bashEnv("debug.sh", "trap 'LC_ALL=en_US.UTF-8' DEBUG\n")},
		"exported export": {"BASH_FUNC_export%%=() { :; }", "BASH_FUNC_export()=() { :; }"},
	}
	for name, env := range crafted {
		for _, room := range []string{"grouptest-é", "grouptest-ａ", "grouptest-ß"} {
			r := runProbe(t, nil, append([]string{"LC_ALL=en_US.UTF-8", "LANG=en_US.UTF-8", "CALL_ROOM=" + room, "SESSION_A=a1", "SESSION_B=b1"}, env...)...)
			if r.code != 2 || !strings.Contains(r.out, "CALL_ROOM must match") || strings.Contains(r.log, room) {
				t.Errorf("%s %q: exit %d, requests %q\n%s", name, room, r.code, r.log, r.out)
			}
		}
		r := runProbe(t, nil, append([]string{"LC_ALL=en_US.UTF-8", "CALL_ROOM=grouptest-call-1", "SESSION_A=é1", "SESSION_B=b1"}, env...)...)
		if r.code != 2 || !strings.Contains(r.out, "SESSION_A and SESSION_B must match") {
			t.Errorf("%s session: exit %d\n%s", name, r.code, r.out)
		}
	}
}

// The guards spell every character out: no range a locale could widen.
func TestProbeGuardsHaveNoRanges(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "live-stream-probe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		for _, v := range []string{"SAFE_PATH=", "ROOM_NAME=", "SESSION_ID="} {
			if strings.HasPrefix(line, v) && (strings.Contains(line, "a-z") || strings.Contains(line, "A-Z") || strings.Contains(line, "0-9")) {
				t.Errorf("range in %s", line)
			}
		}
	}
}

// The second layer: call() itself refuses a path not built from validated
// parts. Its function text is taken from the script and run alone.
func TestProbeCallRefusesUnsafePath(t *testing.T) {
	script := filepath.Join("testdata", "live-stream-probe.sh")
	for _, path := range []string{"/rooms/x/../../domain-config", "/rooms/x?a", "/rooms/x#f", "/rooms/ａ", "rooms/x", "/rooms//x"} {
		r := runProbe(t, []string{"-c", `export LC_ALL=C; eval "$(grep '^SAFE_PATH=' "$0")"; eval "$(sed -n '/^call() {/,/^}/p' "$0")"; call t POST "$1"; echo sent`, script, path})
		if r.code != 2 || !strings.Contains(r.out, "unsafe request path refused") || strings.Contains(r.out, "sent") || r.log != "" {
			t.Errorf("%q: exit %d, requests %q\n%s", path, r.code, r.log, r.out)
		}
	}
}

func TestProbeRefusesXtrace(t *testing.T) {
	for name, run := range map[string]probeRun{
		"bash -x":        runProbe(t, []string{"-x"}),
		"SHELLOPTS":      runProbe(t, nil, "SHELLOPTS=xtrace"),
		"bash -o xtrace": runProbe(t, []string{"-o", "xtrace"}),
	} {
		if run.code != 2 || !strings.Contains(run.out, "xtrace") {
			t.Errorf("%s: exit %d\n%s", name, run.code, run.out)
		}
		if strings.Contains(run.out, probeKey) || strings.Contains(run.out, probeRTMPKey) || run.log != "" {
			t.Errorf("%s: secret printed or request sent\n%s\n%s", name, run.out, run.log)
		}
	}
}

func TestProbeRefusesMultiLineSecrets(t *testing.T) {
	for _, v := range []string{"DAILY_API_KEY=a\nurl = x", "RTMP_URL=rtmp://x\r", "RTMP_KEY=k\nk"} {
		r := runProbe(t, nil, v)
		if r.code != 2 || r.log != "" {
			t.Errorf("%q: exit %d, requests %q\n%s", v, r.code, r.log, r.out)
		}
	}
}

func TestProbeErrorCodesAreAllowListed(t *testing.T) {
	r := runProbe(t, nil, "FAKE_ERR="+probeKey[:12])
	if r.code != 0 || strings.Contains(r.out, probeKey[:12]) || !strings.Contains(r.out, "error=unlisted") {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	r = runProbe(t, nil, "FAKE_ERR=invalid-request-error")
	if r.code != 0 || !strings.Contains(r.out, "HTTP 200 error=invalid-request-error") {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	if !strings.Contains(r.out, "skipped in-call steps") || strings.Contains(r.out, probeKey) {
		t.Fatal(r.out)
	}
}
