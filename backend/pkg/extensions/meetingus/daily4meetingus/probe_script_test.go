package daily4meetingus

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The probe script (testdata/live-stream-probe.sh) is run here only against
// a fake curl on PATH: no network, no account. These tests pin its guards
// (sneat-work#87 review: room-name whitelist, xtrace refusal, secret shape,
// error-code allowlist).

const (
	probeKey     = "probe-test-api-key-0123456789abcdef"
	probeRTMPKey = "probe-test-stream-key-fedcba9876543210"
)

// fakeCurl records only request paths and body shapes. It checks the curl
// bounds and produces static failures without invoking any HTTP client.
const fakeCurl = `#!/usr/bin/env bash
set -eu
[[ $1 == --disable ]] || exit 91
cfg=""
connect_timeout="" max_time=""
while [ $# -gt 0 ]; do
	case $1 in
	--config) cfg=$2; shift ;;
	--connect-timeout) connect_timeout=$2; shift ;;
	--max-time) max_time=$2; shift ;;
	esac
	[[ $1 != *"$DAILY_API_KEY"* && $1 != *"$RTMP_KEY"* ]] || exit 92
	shift
done
[[ $connect_timeout == 3 && $max_time == 8 ]] || exit 93
config=$(cat "$cfg")
method=$(sed -n 's/^request = "\([A-Z]*\)"$/\1/p' <<<"$config")
path=$(sed -n 's|^url = "https://api\.daily\.co/v1\(.*\)"$|\1|p' <<<"$config")
[[ -n $method && -n $path ]] || exit 94
body=$(cat)
shape=empty
if [[ -n $body ]]; then
	shape=json
	if [[ $body == *probe-invalid-key-* ]]; then
		shape=bad-key
		[[ $body != *"$RTMP_KEY"* ]] || shape=good-and-bad-keys
	fi
fi
printf '%s %s %s\n' "$method" "$path" "$shape" >>"$FAKE_LOG"

status=${FAKE_STATUS:-200}
error=${FAKE_ERR:-}
case "${FAKE_SCENARIO:-}:$method:$path:$shape" in
malformed:*:*/start:*) printf '<html>%s</html>\n200' "$RTMP_KEY"; exit 0 ;;
multiple-bodies:*:*/start:*) printf '{}{}\n200'; exit 0 ;;
missing-body:*:*/start:*) printf '\n200'; exit 0 ;;
missing-status:*:*/start:*) printf '200'; exit 0 ;;
bad-status:*:*/start:*) printf '{}\nnot-a-status'; exit 0 ;;
no-response:*:*/start:*) exit 7 ;;
timeout:*:*/grouptest-call-1/live-streaming/update:*) printf '{}\n200'; exit 28 ;;
http-500:*:*/grouptest-call-1/live-streaming/update:*) status=503; error=server-error ;;
update-refused:*:*/grouptest-call-1/live-streaming/update:*) status=400; error=invalid-request-error ;;
stop-refused:*:*/grouptest-call-1/live-streaming/stop:*) status=400; error=invalid-request-error ;;
cleanup-fallback:*:*/grouptest-call-1/live-streaming/start:*) exit 56 ;;
cleanup-fallback:*:*/grouptest-call-1/live-streaming/stop:json) status=400; error=invalid-request-error ;;
cleanup-fallback:*:*/grouptest-call-1/live-streaming/stop:empty) status=404; error=not-found ;;
partial-start:*:*/grouptest-call-1/live-streaming/start:good-and-bad-keys) exit 56 ;;
missing-active-call:*:*/grouptest-call-1/live-streaming/start:good-and-bad-keys) status=404; error=not-found ;;
interrupt:*:*/grouptest-call-1/live-streaming/start:*) kill -TERM "$FAKE_PROBE_PID" ;;
cleanup-delete:DELETE:*) status=500; error=server-error ;;
no-call:*:*/start:* | no-call:*:*/update:*) status=400; error=invalid-request-error ;;
no-call:*:*/stop:*) status=404; error=not-found ;;
echo-keys:*:*/start:*)
	printf 'echoed config: %s, body: %s\n' "$config" "$body" >&2
	printf '{"error":"%s","info":"%s/%s"}\n200' "$DAILY_API_KEY" "$RTMP_URL" "$RTMP_KEY"
	exit 0 ;;
esac
if [[ $method == DELETE && $status == 200 ]]; then printf '\n204'; exit 0; fi
if [[ -n $error ]]; then printf '{"error":"%s"}' "$error"; else printf '{}'; fi
printf '\n%s' "$status"
`

// A real controlling terminal takes the interactive branch with fake curl
// still on PATH. A deadline kills the PTY process group if the script hangs.
const probePTY = `
import errno, os, pty, select, signal, sys, termios, time

pid, tty = pty.fork()
if pid == 0:
    mode = termios.tcgetattr(0)
    mode[3] &= ~termios.ECHO
    termios.tcsetattr(0, termios.TCSANOW, mode)
    os.environ["FAKE_PROBE_PID"] = str(os.getpid())
    os.execlp("bash", "bash", sys.argv[1])

answers = os.environ.get("FAKE_ANSWERS", "y" * 12)
os.write(tty, "".join(answer + "\n" for answer in answers).encode())
deadline = time.monotonic() + 15
try:
    while select.select([tty], [], [], max(0, deadline - time.monotonic()))[0]:
        try:
            data = os.read(tty, 4096)
        except OSError as err:
            if err.errno != errno.EIO:
                raise
            break
        if not data:
            break
        sys.stdout.buffer.write(data)
        if time.monotonic() >= deadline:
            raise TimeoutError("probe PTY deadline")
    else:
        raise TimeoutError("probe PTY deadline")
except BaseException:
    os.killpg(pid, signal.SIGKILL)
    os.waitpid(pid, 0)
    raise
finally:
    os.close(tty)
_, wait_status = os.waitpid(pid, 0)
sys.exit(os.waitstatus_to_exitcode(wait_status))
`

type probeRun struct {
	out, log string
	code     int
}

func runProbe(t *testing.T, args []string, env ...string) probeRun {
	t.Helper()
	return runProbeCommand(t, "bash", args, env...)
}

func runInCallProbe(t *testing.T, env ...string) probeRun {
	t.Helper()
	return runProbeCommand(t, "python3", []string{"-c", probePTY}, append([]string{
		"CALL_ROOM=grouptest-call-1", "SESSION_A=a1", "SESSION_B=b1",
	}, env...)...)
}

func runProbeCommand(t *testing.T, tool string, args []string, env ...string) probeRun {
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
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, append(args, filepath.Join("testdata", "live-stream-probe.sh"))...)
	cmd.Env = append([]string{
		"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + dir,
		"FAKE_LOG=" + logPath,
		"DAILY_API_KEY=" + probeKey,
		"RTMP_URL=rtmp://ingest.invalid/live",
		"RTMP_KEY=" + probeRTMPKey,
	}, env...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal("offline probe exceeded its deadline")
	}
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	logged, _ := os.ReadFile(logPath)
	for _, secret := range []string{probeKey, probeRTMPKey, "rtmp://ingest.invalid/live"} {
		if strings.Contains(string(out), secret) || strings.Contains(string(logged), secret) {
			t.Fatal("probe exposed a synthetic secret; diagnostics omitted")
		}
	}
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

// An account-level refusal anywhere must not look like a pass: exit 1.
func TestProbeExitsNonZeroOnAuthFailure(t *testing.T) {
	r := runProbe(t, nil, "FAKE_STATUS=401", "FAKE_ERR=authentication-error")
	if r.code != 1 {
		t.Errorf("401: exit %d, want 1\n%s", r.code, r.out)
	}
}

func TestProbeExitCodeOnSuccessAndFailedCreate(t *testing.T) {
	if r := runProbe(t, nil); r.code != 0 {
		t.Errorf("200: exit %d, want 0\n%s", r.code, r.out)
	}
	// A room that cannot be created stops the run: nothing after it is valid.
	if r := runProbe(t, nil, "FAKE_STATUS=404", "FAKE_ERR=not-found"); r.code != 1 {
		t.Errorf("create 404: exit %d, want 1\n%s", r.code, r.out)
	}
}

func TestProbeOfflineInCallEvidence(t *testing.T) {
	r := runInCallProbe(t)
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	for _, request := range []string{
		"POST /rooms/grouptest-call-1/live-streaming/start json",
		"POST /rooms/grouptest-call-1/live-streaming/update json",
		"POST /rooms/grouptest-call-1/live-streaming/stop json",
		"POST /rooms/grouptest-call-1/live-streaming/stop empty",
		"POST /rooms/grouptest-call-1/live-streaming/start bad-key",
		"POST /rooms/grouptest-call-1/live-streaming/start good-and-bad-keys",
	} {
		if !strings.Contains(r.log, request+"\n") {
			t.Errorf("missing request %s\n%s", request, r.log)
		}
	}
	for _, phase := range []string{"Q34-start", "Q34-update-add", "Q34-update-remove-B", "Q34-update-remove-A", "Q41-stop"} {
		if !strings.Contains(r.out, "EVIDENCE "+phase+" ") {
			t.Errorf("missing observation %s\n%s", phase, r.out)
		}
	}
	assertProbeCleanup(t, r)
}

func TestProbeOfflineExpectedRefusals(t *testing.T) {
	noCall := runProbe(t, nil, "FAKE_SCENARIO=no-call")
	if noCall.code != 0 || !strings.Contains(noCall.out, "HTTP 400 error=invalid-request-error") || !strings.Contains(noCall.out, "HTTP 404 error=not-found") {
		t.Errorf("no-call observations: exit %d\n%s", noCall.code, noCall.out)
	}
	fallback := runInCallProbe(t, "FAKE_SCENARIO=cleanup-fallback")
	if fallback.code != 1 || !strings.Contains(fallback.out, "HTTP 404 error=not-found") || strings.Contains(fallback.out, "cleanup could not be confirmed") {
		t.Errorf("stop fallback: exit %d\n%s", fallback.code, fallback.out)
	}
	assertProbeCleanup(t, fallback)
}

func TestProbeOfflineInvalidResponses(t *testing.T) {
	for _, scenario := range []string{"malformed", "multiple-bodies", "missing-body", "missing-status", "bad-status", "no-response"} {
		t.Run(scenario, func(t *testing.T) {
			r := runProbe(t, nil, "FAKE_SCENARIO="+scenario)
			if r.code != 1 || strings.Contains(r.out, "Q37 update, no call") || !strings.Contains(r.out, "trap: delete") {
				t.Fatalf("exit %d\n%s", r.code, r.out)
			}
		})
	}
	if r := runProbe(t, nil, "FAKE_STATUS=403", "FAKE_ERR=authorization-error"); r.code != 1 || !strings.Contains(r.out, "HTTP 403 error=authorization-error") {
		t.Fatalf("403: exit %d\n%s", r.code, r.out)
	}
}

func TestProbeOfflineActiveFailures(t *testing.T) {
	for _, tc := range []struct {
		scenario, diagnostic, observationOmitted string
		code                                     int
	}{
		{"timeout", "HTTP 000 error=- (no complete response)", "Q34-update-add", 1},
		{"http-500", "HTTP 503 error=server-error", "Q34-update-add", 1},
		{"update-refused", "successful response required before observation", "Q34-update-add", 1},
		{"stop-refused", "FAILED: cleanup could not be confirmed", "Q41-stop", 1},
		{"partial-start", "Q38 start, good + bad key -> HTTP 000", "", 1},
		{"missing-active-call", "active-call start outcome cannot be observed", "", 1},
		{"interrupt", "trap: delete", "Q34-start", 143},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			r := runInCallProbe(t, "FAKE_SCENARIO="+tc.scenario)
			if r.code != tc.code || !strings.Contains(r.out, tc.diagnostic) {
				t.Fatalf("exit %d, want %d and %q\n%s", r.code, tc.code, tc.diagnostic, r.out)
			}
			if tc.observationOmitted != "" && strings.Contains(r.out, "EVIDENCE "+tc.observationOmitted+" ") {
				t.Errorf("unexpected observation for %s\n%s", tc.scenario, r.out)
			}
			assertProbeCleanup(t, r)
		})
	}
}

func TestProbeOfflineFailedDeleteAndNegativeObservation(t *testing.T) {
	deleteFailure := runProbe(t, nil, "FAKE_SCENARIO=cleanup-delete")
	if deleteFailure.code != 1 || !strings.Contains(deleteFailure.out, "FAILED: cleanup could not be confirmed") {
		t.Errorf("delete: exit %d\n%s", deleteFailure.code, deleteFailure.out)
	}
	negative := runInCallProbe(t, "FAKE_ANSWERS=nyyyyyyyyyyyy")
	if negative.code != 1 || !strings.Contains(negative.out, "FAILED: an operator observation was negative") {
		t.Errorf("negative observation: exit %d\n%s", negative.code, negative.out)
	}
	assertProbeCleanup(t, negative)
}

func TestProbeOfflineSuppressesEchoedKeys(t *testing.T) {
	r := runProbe(t, nil, "FAKE_SCENARIO=echo-keys")
	if r.code != 0 || !strings.Contains(r.out, "error=unlisted") || strings.Contains(r.out, "echoed config") {
		t.Errorf("redaction failed: exit %d\n%s", r.code, r.out)
	}
}

func assertProbeCleanup(t *testing.T, r probeRun) {
	t.Helper()
	requests := strings.Split(strings.TrimSpace(r.log), "\n")
	if len(requests) < 3 || requests[len(requests)-3] != "POST /rooms/grouptest-call-1/live-streaming/stop json" ||
		requests[len(requests)-2] != "POST /rooms/grouptest-call-1/live-streaming/stop empty" ||
		!strings.HasPrefix(requests[len(requests)-1], "DELETE /rooms/grouptest-probe-") {
		t.Errorf("expected both stop forms and probe room deletion in order\n%s", r.log)
	}
}
