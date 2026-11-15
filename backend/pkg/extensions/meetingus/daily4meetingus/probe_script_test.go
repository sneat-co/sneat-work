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
	for _, sess := range []string{"a/../b", "a b", ""} {
		r := runProbe(t, nil, "CALL_ROOM=grouptest-call-1", "SESSION_A="+sess, "SESSION_B=b1")
		if r.code != 2 {
			t.Errorf("session %q: exit %d\n%s", sess, r.code, r.out)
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
