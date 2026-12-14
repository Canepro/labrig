package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Canepro/labrig/internal/labctl"
	"github.com/Canepro/labrig/internal/profiles"
)

type fakeClient struct {
	mu                 sync.Mutex
	sessions           []labctl.Session
	listAfterDelete    []labctl.Session
	listAfterDeleteSeq [][]labctl.Session
	startID            string
	startAppends       bool
	startDelay         time.Duration
	startedOpts        []labctl.StartOptions
	sshRunCalls        []sshRunCall
	sshRunErr          error
	sshRunStdout       string
	sshRunStderr       string
	sshInteractive     []string
	destroyedIDs       []string
	destroyCount       int
	postDeleteReads    int
}

type sshRunCall struct {
	id         string
	machine    string
	remoteArgs []string
	stdin      string
}

func (f *fakeClient) List(_ context.Context, all bool) ([]labctl.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	filter := func(in []labctl.Session) []labctl.Session {
		if all {
			return append([]labctl.Session(nil), in...)
		}
		var out []labctl.Session
		for _, s := range in {
			if !s.IsTerminal() {
				out = append(out, s)
			}
		}
		return out
	}
	if f.destroyCount > 0 {
		if len(f.listAfterDeleteSeq) > 0 {
			idx := f.postDeleteReads
			if idx >= len(f.listAfterDeleteSeq) {
				idx = len(f.listAfterDeleteSeq) - 1
			}
			f.postDeleteReads++
			return filter(f.listAfterDeleteSeq[idx]), nil
		}
		if f.listAfterDelete != nil {
			return filter(f.listAfterDelete), nil
		}
	}
	return filter(f.sessions), nil
}

func (f *fakeClient) Start(_ context.Context, opts labctl.StartOptions) (string, error) {
	if f.startDelay > 0 {
		time.Sleep(f.startDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startedOpts = append(f.startedOpts, opts)
	id := f.startID
	if f.startAppends {
		id = opts.Title + "-id"
		f.sessions = append(f.sessions, runningSession(id, opts.Title, opts.Playground))
	}
	return id, nil
}

func (f *fakeClient) SSHRun(_ context.Context, id, machine, _ string, stdin io.Reader, stdout, stderr io.Writer, remoteArgs ...string) error {
	var body string
	if stdin != nil {
		b, _ := io.ReadAll(stdin)
		body = string(b)
	}
	f.sshRunCalls = append(f.sshRunCalls, sshRunCall{
		id:         id,
		machine:    machine,
		remoteArgs: remoteArgs,
		stdin:      body,
	})
	if f.sshRunStdout != "" && stdout != nil {
		_, _ = io.WriteString(stdout, f.sshRunStdout)
	}
	if f.sshRunStderr != "" && stderr != nil {
		_, _ = io.WriteString(stderr, f.sshRunStderr)
	}
	return f.sshRunErr
}

func (f *fakeClient) SSHInteractive(_ context.Context, id, _, _ string) error {
	f.sshInteractive = append(f.sshInteractive, id)
	return nil
}

func (f *fakeClient) OpenBrowser(_ context.Context, id string) (string, error) {
	return "https://labs.iximiuz.com/playgrounds/test/" + id, nil
}

func (f *fakeClient) OpenIDE(_ context.Context, _, _, _ string) error { return nil }

func (f *fakeClient) Destroy(_ context.Context, id string) error {
	f.destroyedIDs = append(f.destroyedIDs, id)
	f.destroyCount++
	return nil
}

func (f *fakeClient) Catalog(_ context.Context, _ string) ([]string, error) {
	return []string{"docker", "k3s", "nodejs", "ubuntu-26-04"}, nil
}

func newTestApp(t *testing.T, fc *fakeClient, env map[string]string) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errBuf bytes.Buffer
	app := &App{
		Client:                 fc,
		Stdout:                 &out,
		Stderr:                 &errBuf,
		Getenv:                 func(k string) string { return env[k] },
		Now:                    func() time.Time { return time.Date(2026, 12, 13, 21, 5, 0, 0, time.UTC) },
		Sleep:                  func(context.Context, time.Duration) error { return nil },
		GOOS:                   "linux",
		BinName:                "labrig",
		LookPath:               func(string) (string, error) { return "", os.ErrNotExist },
		LockPath:               filepath.Join(t.TempDir(), "up.lock"),
		DestroyConfirmAttempts: 3,
		DestroyConfirmInterval: 0,
	}
	return app, &out, &errBuf
}

func sessionWithState(id, title, pg, state string) labctl.Session {
	return labctl.Session{
		ID:         id,
		Title:      title,
		Playground: labctl.PlaygroundRef{Name: pg},
		Status:     labctl.SessionStatus{StateEvents: []labctl.StateEvent{{State: state}}},
	}
}

func runningSession(id, title, pg string) labctl.Session {
	return sessionWithState(id, title, pg, "RUNNING")
}

func TestUpReordersFlagsAutoEquipsK3sAndUsesStdinOnly(t *testing.T) {
	fc := &fakeClient{
		sessions: []labctl.Session{runningSession("ci000001", "ci-test-abc", "docker")},
		startID:  "newpg1234567890",
	}
	app, _, stderr := newTestApp(t, fc, map[string]string{
		"LABRIG_MAX_SLOTS":          "5",
		"LABRIG_PROTECTED_PREFIXES": "ci-,repro-",
	})

	// Positional playground before flags must work cleanly.
	code := app.Run(context.Background(), []string{"up", "k3s", "--name", "cluster1", "--with", "dev"})
	if code != 0 {
		t.Fatalf("Run(up k3s) exit=%d stderr=%s", code, stderr.String())
	}
	if len(fc.startedOpts) != 1 || fc.startedOpts[0].Playground != "k3s" || fc.startedOpts[0].Title != "lab-cluster1" {
		t.Fatalf("startedOpts = %+v, want k3s / lab-cluster1", fc.startedOpts)
	}
	if len(fc.sshRunCalls) != 1 {
		t.Fatalf("sshRunCalls = %d, want 1", len(fc.sshRunCalls))
	}
	call := fc.sshRunCalls[0]
	// Remote SSH argv must stay strictly ["sh", "-s"] with zero user/tool args,
	// and the POSIX preamble must check Alpine/NixOS before invoking bash.
	if strings.Join(call.remoteArgs, " ") != "sh -s" {
		t.Errorf("remoteArgs = %v, want [sh -s]", call.remoteArgs)
	}
	if !strings.Contains(call.stdin, "/etc/alpine-release") || !strings.Contains(call.stdin, "command -v bash") {
		t.Errorf("stdin script missing POSIX Alpine/bash preflight:\n%s", call.stdin)
	}
	// Decode LABRIG_TOOL_SPECS_B64 from stdin and confirm k8s (auto) + dev tools are present.
	var encoded string
	for _, line := range strings.Split(call.stdin, "\n") {
		if strings.HasPrefix(line, "export LABRIG_TOOL_SPECS_B64='") {
			encoded = strings.TrimSuffix(strings.TrimPrefix(line, "export LABRIG_TOOL_SPECS_B64='"), "'")
			break
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode tool specs: %v", err)
	}
	specStr := string(decoded)
	if !strings.Contains(specStr, "stern|stern|latest") || !strings.Contains(specStr, "node|node|lts") {
		t.Errorf("decoded specs missing auto-k8s or dev tools:\n%s", specStr)
	}
	if len(fc.sshInteractive) != 1 || fc.sshInteractive[0] != "newpg1234567890" {
		t.Errorf("sshInteractive = %v, want [newpg1234567890]", fc.sshInteractive)
	}
}

func TestUpBlocksWhenAtSlotLimit(t *testing.T) {
	fc := &fakeClient{
		sessions: []labctl.Session{
			runningSession("s1", "ci-1", "docker"),
			runningSession("s2", "lab-2", "ubuntu-26-04"),
		},
		startID: "should-not-start",
	}
	app, _, stderr := newTestApp(t, fc, map[string]string{"LABRIG_MAX_SLOTS": "2"})

	code := app.Run(context.Background(), []string{"up", "docker"})
	if code == 0 {
		t.Fatal("expected non-zero exit when at slot limit")
	}
	if len(fc.startedOpts) != 0 {
		t.Fatalf("Start was called despite slot limit: %+v", fc.startedOpts)
	}
	if !strings.Contains(stderr.String(), "2/2") {
		t.Errorf("stderr = %q, want 2/2 slot limit message", stderr.String())
	}
}

func TestDownRefusesProtectedAndConfirmsRemoval(t *testing.T) {
	fc := &fakeClient{
		sessions: []labctl.Session{
			runningSession("prot111", "ci-runner-abc", "docker"),
			runningSession("mine222", "lab-sandbox", "ubuntu-26-04"),
		},
		listAfterDelete: []labctl.Session{
			runningSession("prot111", "ci-runner-abc", "docker"),
		},
	}
	app, stdout, stderr := newTestApp(t, fc, map[string]string{
		"LABRIG_PROTECTED_PREFIXES": "ci-,repro-",
	})

	// Must refuse destroying protected session.
	if code := app.Run(context.Background(), []string{"down", "ci-runner-abc"}); code == 0 {
		t.Fatal("down succeeded on protected session, want refusal")
	}
	if len(fc.destroyedIDs) != 0 {
		t.Fatalf("Destroy called on protected session: %v", fc.destroyedIDs)
	}

	// Destroying an unprotected session succeeds and confirms removal.
	stderr.Reset()
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"down", "sandbox"}); code != 0 {
		t.Fatalf("down sandbox exit=%d stderr=%s", code, stderr.String())
	}
	if len(fc.destroyedIDs) != 1 || fc.destroyedIDs[0] != "mine222" {
		t.Fatalf("destroyedIDs = %v, want [mine222]", fc.destroyedIDs)
	}

	// If session still appears active after destroy, down must fail loudly.
	fc2 := &fakeClient{
		sessions:        []labctl.Session{runningSession("stuck999", "lab-stuck", "ubuntu-26-04")},
		listAfterDelete: []labctl.Session{runningSession("stuck999", "lab-stuck", "ubuntu-26-04")},
	}
	app2, _, stderr2 := newTestApp(t, fc2, nil)
	if code := app2.Run(context.Background(), []string{"down", "stuck"}); code == 0 {
		t.Fatal("expected failure when session remains active after Destroy")
	}
	if !strings.Contains(stderr2.String(), "destroy not confirmed") {
		t.Errorf("stderr = %q, want destroy not confirmed", stderr2.String())
	}
}

func TestEquipRefusesProtectedSession(t *testing.T) {
	fc := &fakeClient{
		sessions: []labctl.Session{runningSession("prot111", "repro-case1", "docker")},
	}
	app, _, stderr := newTestApp(t, fc, map[string]string{
		"LABRIG_PROTECTED_PREFIXES": "ci-,repro-",
	})
	if code := app.Run(context.Background(), []string{"equip", "repro-case1"}); code == 0 {
		t.Fatal("equip succeeded on protected session, want refusal")
	}
	if len(fc.sshRunCalls) != 0 {
		t.Fatalf("SSHRun called on protected session")
	}
	if !strings.Contains(stderr.String(), "refusing to equip protected") {
		t.Errorf("stderr = %q, want refusal message", stderr.String())
	}
}

func TestSetupApplyWritesConfDWithoutTouchingGlobalConfig(t *testing.T) {
	tmpHome := t.TempDir()
	existingConfig := filepath.Join(tmpHome, ".config", "mise", "config.toml")
	if err := os.MkdirAll(filepath.Dir(existingConfig), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingConfig, []byte("# user owned\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fc := &fakeClient{}
	app, _, stderr := newTestApp(t, fc, nil)
	app.HomeDir = func() (string, error) { return tmpHome, nil }

	if code := app.Run(context.Background(), []string{"setup", "--with", "k8s", "--apply"}); code != 0 {
		t.Fatalf("setup --apply exit=%d stderr=%s", code, stderr.String())
	}

	// Existing config.toml must remain untouched.
	gotUser, err := os.ReadFile(existingConfig)
	if err != nil || string(gotUser) != "# user owned\n" {
		t.Fatalf("user config.toml altered: %q err=%v", gotUser, err)
	}
	// conf.d/labrig.toml must contain expected tools.
	labrigConf := filepath.Join(tmpHome, ".config", "mise", "conf.d", "labrig.toml")
	gotLabrig, err := os.ReadFile(labrigConf)
	if err != nil {
		t.Fatalf("read labrig.toml: %v", err)
	}
	if !strings.Contains(string(gotLabrig), `"kubectl" = "latest"`) {
		t.Errorf("labrig.toml missing kubectl:\n%s", gotLabrig)
	}

	// Second setup --apply with a different profile must preserve earlier managed tools.
	if code := app.Run(context.Background(), []string{"setup", "--with", "iac", "--apply"}); code != 0 {
		t.Fatalf("second setup --apply exit=%d stderr=%s", code, stderr.String())
	}
	gotMerged, err := os.ReadFile(labrigConf)
	if err != nil {
		t.Fatalf("read merged labrig.toml: %v", err)
	}
	if !strings.Contains(string(gotMerged), `"kubectl" = "latest"`) || !strings.Contains(string(gotMerged), `"terraform" = "latest"`) {
		t.Errorf("incremental setup --apply dropped earlier tools:\n%s", gotMerged)
	}

	// XDG_CONFIG_HOME must control where setup writes labrig.toml.
	customXDG := filepath.Join(tmpHome, "xdg config")
	appXDG, _, stderrXDG := newTestApp(t, fc, map[string]string{"XDG_CONFIG_HOME": customXDG})
	appXDG.HomeDir = func() (string, error) { return tmpHome, nil }
	if code := appXDG.Run(context.Background(), []string{"setup", "--with", "k8s", "--apply"}); code != 0 {
		t.Fatalf("setup with XDG_CONFIG_HOME failed: %s", stderrXDG.String())
	}
	xdgConf := filepath.Join(customXDG, "mise", "conf.d", "labrig.toml")
	fi, err := os.Stat(xdgConf)
	if err != nil {
		t.Fatalf("expected labrig.toml under XDG_CONFIG_HOME (%s): %v", xdgConf, err)
	}
	if runtime.GOOS != "windows" {
		// Newly created config must stay restrictive (0600), and existing mode must be preserved.
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Errorf("new labrig.toml mode = %o, want 0600", got)
		}
		if err := os.Chmod(xdgConf, 0o600); err != nil {
			t.Fatal(err)
		}
		if code := appXDG.Run(context.Background(), []string{"setup", "--with", "iac", "--apply"}); code != 0 {
			t.Fatalf("second setup with XDG_CONFIG_HOME failed: %s", stderrXDG.String())
		}
		fi2, err := os.Stat(xdgConf)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi2.Mode().Perm(); got != 0o600 {
			t.Errorf("rewritten labrig.toml mode = %o, want preserved 0600", got)
		}
	}
}

func TestDownIgnoresTerminatedTwinsWithReusedTitle(t *testing.T) {
	// A terminated twin with the same title must not cause ambiguity or get destroyed again.
	fc := &fakeClient{
		sessions: []labctl.Session{
			sessionWithState("old111", "lab-cluster", "k3s", "DESTROYED"),
			runningSession("new222", "lab-cluster", "k3s"),
		},
		listAfterDelete: []labctl.Session{
			sessionWithState("old111", "lab-cluster", "k3s", "DESTROYED"),
		},
	}
	app, _, stderr := newTestApp(t, fc, nil)
	if code := app.Run(context.Background(), []string{"down", "cluster"}); code != 0 {
		t.Fatalf("down cluster with destroyed twin failed: %s", stderr.String())
	}
	if len(fc.destroyedIDs) != 1 || fc.destroyedIDs[0] != "new222" {
		t.Fatalf("destroyedIDs = %v, want [new222]", fc.destroyedIDs)
	}

	// Even after destroyed "lab-cluster" ages out of provider history, `down cluster`
	// must NOT fuzzy-prefix-match live "lab-cluster-prod".
	for _, tc := range []struct {
		name     string
		sessions []labctl.Session
	}{
		{
			name: "with destroyed twin present",
			sessions: []labctl.Session{
				sessionWithState("old111", "lab-cluster", "k3s", "DESTROYED"),
				runningSession("6b1f44a2a262bea85e927d9c", "lab-cluster-prod", "k3s"),
			},
		},
		{
			name: "after destroyed twin expired from history",
			sessions: []labctl.Session{
				runningSession("6b1f44a2a262bea85e927d9c", "lab-cluster-prod", "k3s"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fcNoRedirect := &fakeClient{sessions: tc.sessions}
			appNoRedirect, _, _ := newTestApp(t, fcNoRedirect, nil)
			if code := appNoRedirect.Run(context.Background(), []string{"down", "cluster"}); code == 0 {
				t.Fatal("down cluster redirected to lab-cluster-prod")
			}
			if len(fcNoRedirect.destroyedIDs) != 0 {
				t.Fatalf("Destroy called on unrelated live session: %v", fcNoRedirect.destroyedIDs)
			}
		})
	}

	// Bare hex name (retained or expired) must NEVER redirect to an unrelated session whose ID starts with it.
	for _, tc := range []struct {
		name     string
		sessions []labctl.Session
	}{
		{
			name: "retained destroyed hex title",
			sessions: []labctl.Session{
				sessionWithState("dead00000000000000000001", "lab-6b1f44a2a2", "ubuntu-26-04", "DESTROYED"),
				runningSession("6b1f44a2a262bea85e927d9c", "lab-cluster-prod", "k3s"),
			},
		},
		{
			name: "expired destroyed hex title",
			sessions: []labctl.Session{
				runningSession("6b1f44a2a262bea85e927d9c", "lab-cluster-prod", "k3s"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fcHex := &fakeClient{sessions: tc.sessions}
			appHex, _, _ := newTestApp(t, fcHex, nil)
			if code := appHex.Run(context.Background(), []string{"down", "6b1f44a2a2"}); code == 0 {
				t.Fatal("bare down 6b1f44a2a2 redirected to unrelated session by ID prefix")
			}
			if len(fcHex.destroyedIDs) != 0 {
				t.Fatalf("Destroy called on unrelated live session: %v", fcHex.destroyedIDs)
			}
		})
	}

	// Simultaneous live ID and title collision must fail closed as ambiguous.
	fcCollide := &fakeClient{
		sessions: []labctl.Session{
			runningSession("abc123", "lab-first", "ubuntu-26-04"),
			runningSession("other999", "lab-abc123", "ubuntu-26-04"),
		},
	}
	appCollide, _, stderrCollide := newTestApp(t, fcCollide, nil)
	if code := appCollide.Run(context.Background(), []string{"down", "abc123"}); code == 0 {
		t.Fatal("down abc123 succeeded despite live ID/title collision")
	}
	if len(fcCollide.destroyedIDs) != 0 || !strings.Contains(stderrCollide.String(), "ambiguous") {
		t.Fatalf("expected ambiguity refusal with zero destroys; destroyed=%v stderr=%q", fcCollide.destroyedIDs, stderrCollide.String())
	}

	// Explicit --id <prefix> resolves the unique ID prefix cleanly.
	fcShortID := &fakeClient{
		sessions:        []labctl.Session{runningSession("6b1f44a2a262bea85e927d9c", "lab-cluster-prod", "k3s")},
		listAfterDelete: []labctl.Session{},
	}
	appShortID, _, stderrShortID := newTestApp(t, fcShortID, nil)
	if code := appShortID.Run(context.Background(), []string{"down", "--id", "6b1f44a2a2"}); code != 0 {
		t.Fatalf("down --id 6b1f44a2a2 failed: %s", stderrShortID.String())
	}
	if len(fcShortID.destroyedIDs) != 1 || fcShortID.destroyedIDs[0] != "6b1f44a2a262bea85e927d9c" {
		t.Fatalf("destroyedIDs = %v, want full ID", fcShortID.destroyedIDs)
	}

	// Only a dead session remaining must NOT be destroyed again.
	fcDead := &fakeClient{
		sessions: []labctl.Session{
			sessionWithState("old111", "lab-cluster", "k3s", "DESTROYED"),
		},
	}
	appDead, _, _ := newTestApp(t, fcDead, nil)
	if code := appDead.Run(context.Background(), []string{"down", "cluster"}); code == 0 {
		t.Fatal("down succeeded on already-DESTROYED session")
	}
	if len(fcDead.destroyedIDs) != 0 {
		t.Fatalf("Destroy called on already-DESTROYED session: %v", fcDead.destroyedIDs)
	}
}

func TestUpDistinguishesUnsupportedDistroFromGenericExit2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh exit-2 test runs on POSIX hosts")
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	exit2Err := exec.Command(shPath, "-c", "exit 2").Run()
	if exit2Err == nil {
		t.Fatal("expected exit 2 error")
	}

	// Generic labctl exit 2 (no unsupported-distro marker) must NOT report unsupported distro.
	fcGeneric := &fakeClient{
		startID:      "pg1",
		sshRunErr:    exit2Err,
		sshRunStderr: "Error: invalid machine option\n",
	}
	appGeneric, _, stderrGeneric := newTestApp(t, fcGeneric, nil)
	if code := appGeneric.Run(context.Background(), []string{"up", "ubuntu", "--no-connect"}); code == 0 {
		t.Fatal("expected non-zero exit on generic SSH exit 2")
	}
	if strings.Contains(stderrGeneric.String(), "does not support this distro") {
		t.Errorf("generic exit 2 misdiagnosed as unsupported distro: %s", stderrGeneric.String())
	}

	// Exit 2 WITH bootstrap unsupported-distro marker must give the clean distro message.
	fcAlpine := &fakeClient{
		startID:      "pg2",
		sshRunErr:    exit2Err,
		sshRunStderr: "[labrig] Unsupported distro detected: Alpine Linux (musl libc).\n",
	}
	appAlpine, _, stderrAlpine := newTestApp(t, fcAlpine, nil)
	if code := appAlpine.Run(context.Background(), []string{"up", "alpine", "--no-connect"}); code == 0 {
		t.Fatal("expected non-zero exit on Alpine exit 2")
	}
	if !strings.Contains(stderrAlpine.String(), "does not support this distro") {
		t.Errorf("Alpine exit 2 missing clean unsupported-distro message: %s", stderrAlpine.String())
	}
}

func TestCheckExecutesProbeAndRendersTable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh probe test runs on Unix hosts")
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found on PATH")
	}

	// Execute the real generated BuildCheckScript locally against a fake home/PATH
	// Run the generated probe locally with a fake HOME/PATH/mise stub to verify:
	// - POSIX sh syntax and base64 decode
	// - system vs real mise-installed binary detection
	// - stale mise shim is reported as missing (not installed)
	// - full expected tool set verification (no silent truncation)
	tmp := t.TempDir()
	sysBin := filepath.Join(tmp, "sysbin")
	miseData := filepath.Join(tmp, "home", ".local", "share", "mise")
	miseShims := filepath.Join(miseData, "shims")
	miseInstalls := filepath.Join(miseData, "installs", "tmux", "3.8a", "bin")
	localBin := filepath.Join(tmp, "home", ".local", "bin")
	for _, d := range []string{sysBin, miseShims, miseInstalls, localBin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmuxReal := filepath.Join(miseInstalls, "tmux")
	for _, bin := range []string{
		filepath.Join(sysBin, "jq"),
		filepath.Join(miseShims, "tmux"),
		filepath.Join(miseShims, "trivy"), // stale shim: no backing install in fake mise
		tmuxReal,
	} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	customShims := filepath.Join(tmp, "custom-shims")
	xdgData := filepath.Join(tmp, "xdg-data")
	xdgShims := filepath.Join(xdgData, "mise", "shims")
	for _, d := range []string{customShims, xdgShims} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(customShims, "dive"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdgShims, "xh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake mise reports a real backing install for tmux and a shim path for xh
	// so both PATH and `mise which` shim exclusion are exercised.
	fakeMise := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"which\" ] && [ \"$2\" = \"tmux\" ]; then\n  printf '%%s\\n' '%s'\n  exit 0\nfi\nif [ \"$1\" = \"which\" ] && [ \"$2\" = \"xh\" ]; then\n  printf '%%s\\n' '%s'\n  exit 0\nfi\nexit 1\n", tmuxReal, filepath.Join(xdgShims, "xh"))
	if err := os.WriteFile(filepath.Join(localBin, "mise"), []byte(fakeMise), 0o755); err != nil {
		t.Fatal(err)
	}
	confPath := filepath.Join(tmp, "home", ".config", "mise", "conf.d", "labrig.toml")
	if err := os.MkdirAll(filepath.Dir(confPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(confPath, []byte("[tools]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Hermetic PATH with only jq, base64, and head so host binaries in /usr/bin
	// (such as host tmux/rg/fzf) cannot influence the probe test.
	for _, util := range []string{"base64", "head"} {
		utilPath, err := exec.LookPath(util)
		if err != nil {
			t.Skipf("%s not found on PATH", util)
		}
		if err := os.Symlink(utilPath, filepath.Join(sysBin, util)); err != nil {
			t.Fatal(err)
		}
	}

	expectedTools, err := profiles.ResolveTools([]string{"ops"})
	if err != nil {
		t.Fatalf("ResolveTools(ops) error: %v", err)
	}
	probe := BuildCheckScript(expectedTools)
	cmd := exec.Command(shPath, "-s")
	cmd.Stdin = strings.NewReader(probe)
	// Include trailing slashes on XDG_DATA_HOME, MISE_SHIMS_DIR, and PATH entries
	// with three distinct shim roots (default HOME, XDG_DATA_HOME, MISE_SHIMS_DIR)
	// to prove all three are normalized and excluded.
	cmd.Env = []string{
		"HOME=" + filepath.Join(tmp, "home") + "/",
		"XDG_DATA_HOME=" + xdgData + "/",
		"MISE_SHIMS_DIR=" + customShims + "/",
		"PATH=" + miseShims + "/:" + xdgShims + "/:" + customShims + "/:" + sysBin,
	}
	rawOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("BuildCheckScript execution failed: %v\n%s", err, rawOut)
	}

	session := runningSession("6b1fef62a262bea85ec240e8", "lab-demo", "ubuntu-26-04")
	fc := &fakeClient{
		sessions:     []labctl.Session{session},
		sshRunStdout: string(rawOut),
	}
	app, stdout, stderr := newTestApp(t, fc, nil)
	if code := app.Run(context.Background(), []string{"check", "--with", "ops"}); code != 0 {
		t.Fatalf("labrig check --with ops failed: %s", stderr.String())
	}
	got := stdout.String()
	for _, want := range []string{
		"Playground: lab-demo (6b1fef62a2, ubuntu-26-04)",
		"jq          core     installed  system",
		"tmux        ops      installed  mise",
		tmuxReal,
		"xh          ops      missing    -       -",
		"dive        ops      missing    -       -",
		"trivy       ops      missing    -       -",
		fmt.Sprintf("Summary: 2/%d tools installed (%d missing).", len(expectedTools), len(expectedTools)-2),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("check output missing %q:\n%s", want, got)
		}
	}
	if len(fc.sshRunCalls) != 1 || strings.Join(fc.sshRunCalls[0].remoteArgs, " ") != "sh -s" {
		t.Errorf("sshRunCalls = %+v, want single [sh -s]", fc.sshRunCalls)
	}

	// Truncated, duplicate, unexpected, and malformed remote check outputs must fail closed.
	badOutputs := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "truncated single row",
			raw:  "META|mise|/home/u/.local/bin/mise\nTOOL|jq|core|installed|system|/usr/bin/jq\n",
			want: "incomplete check output",
		},
		{
			name: "duplicate row",
			raw:  "TOOL|jq|core|installed|system|/usr/bin/jq\nTOOL|jq|core|installed|system|/usr/bin/jq\n",
			want: "duplicate tool record",
		},
		{
			name: "unexpected tool",
			raw:  "TOOL|bogus|core|installed|system|/usr/bin/bogus\n",
			want: "unexpected tool",
		},
		{
			name: "malformed tool line",
			raw:  "TOOL|jq|core|installed\n",
			want: "malformed check tool line",
		},
		{
			name: "extra trailing pipe field",
			raw:  "TOOL|jq|core|installed|system|/usr/bin/jq|extra\n",
			want: "malformed check tool line",
		},
		{
			name: "invalid status",
			raw:  "TOOL|jq|core|maybe|system|/usr/bin/jq\n",
			want: "invalid check status",
		},
	}
	for _, tc := range badOutputs {
		fcBad := &fakeClient{sessions: []labctl.Session{session}, sshRunStdout: tc.raw}
		appBad, _, stderrBad := newTestApp(t, fcBad, nil)
		if code := appBad.Run(context.Background(), []string{"check", "--with", "ops"}); code == 0 {
			t.Errorf("%s: unexpectedly exited 0", tc.name)
		}
		if !strings.Contains(stderrBad.String(), tc.want) {
			t.Errorf("%s: stderr = %q, want %q", tc.name, stderrBad.String(), tc.want)
		}
	}
}

func TestProtectPrefixFlagCombinesWithEnv(t *testing.T) {
	sessions := []labctl.Session{
		runningSession("id1", "ci-build", "docker"),
		runningSession("id2", "team-demo", "docker"),
		runningSession("id3", "ops-run", "docker"),
	}
	env := map[string]string{"LABRIG_PROTECTED_PREFIXES": "ci-"}

	// Passing --protect-prefix team- must NOT drop LABRIG_PROTECTED_PREFIXES=ci-.
	for _, argv := range [][]string{
		{"down", "id1", "--protect-prefix", "team-"},
		{"down", "--protect-prefix", "team-", "id1"},
		{"down", "id1", "--protect-prefix", ""},
		{"down", "id2", "--protect-prefix", "team-", "--protect-prefix", "ops-"},
		{"down", "id3", "--protect-prefix", "team-", "--protect-prefix", "ops-"},
	} {
		fc := &fakeClient{sessions: sessions}
		app, _, _ := newTestApp(t, fc, env)
		if code := app.Run(context.Background(), argv); code == 0 {
			t.Errorf("argv %v unexpectedly succeeded on protected session", argv)
		}
		if len(fc.destroyedIDs) != 0 {
			t.Errorf("argv %v called Destroy: %v", argv, fc.destroyedIDs)
		}
	}

	// Same additive rule for equip and up.
	fcEquip := &fakeClient{sessions: sessions}
	appEquip, _, _ := newTestApp(t, fcEquip, env)
	if code := appEquip.Run(context.Background(), []string{"equip", "id1", "--protect-prefix", "team-"}); code == 0 {
		t.Fatal("equip with --protect-prefix team- bypassed env ci- prefix")
	}
	if len(fcEquip.sshRunCalls) != 0 {
		t.Fatal("SSHRun called on env-protected session")
	}

	fcUp := &fakeClient{startID: "new1"}
	appUp, _, _ := newTestApp(t, fcUp, map[string]string{"LABRIG_PROTECTED_PREFIXES": "lab-ci-"})
	if code := appUp.Run(context.Background(), []string{"up", "--name", "lab-ci-1", "--protect-prefix", "lab-team-", "--no-connect", "--no-equip"}); code == 0 {
		t.Fatal("up with --protect-prefix bypassed env protected prefix")
	}
	if len(fcUp.startedOpts) != 0 {
		t.Fatal("Start called despite env protected prefix")
	}
}

func TestDownRejectsTransitionalAndUnknownStatesAndRetries(t *testing.T) {
	// Remaining in STOPPING across all retry attempts must fail loudly.
	fcStopping := &fakeClient{
		sessions:        []labctl.Session{runningSession("id1", "lab-box", "ubuntu-26-04")},
		listAfterDelete: []labctl.Session{sessionWithState("id1", "lab-box", "ubuntu-26-04", "STOPPING")},
	}
	appStopping, _, stderrStopping := newTestApp(t, fcStopping, nil)
	if code := appStopping.Run(context.Background(), []string{"down", "id1"}); code == 0 {
		t.Fatal("down succeeded while session remained STOPPING")
	}
	if !strings.Contains(stderrStopping.String(), "STOPPING") {
		t.Errorf("stderr = %q, want STOPPING state in error", stderrStopping.String())
	}

	// Remaining in UNKNOWN state must also fail loudly.
	fcUnknown := &fakeClient{
		sessions:        []labctl.Session{runningSession("id2", "lab-box2", "ubuntu-26-04")},
		listAfterDelete: []labctl.Session{{ID: "id2", Title: "lab-box2"}},
	}
	appUnknown, _, stderrUnknown := newTestApp(t, fcUnknown, nil)
	if code := appUnknown.Run(context.Background(), []string{"down", "id2"}); code == 0 {
		t.Fatal("down succeeded while session remained UNKNOWN")
	}
	if !strings.Contains(stderrUnknown.String(), "UNKNOWN") {
		t.Errorf("stderr = %q, want UNKNOWN state in error", stderrUnknown.String())
	}

	// STOPPING on first check followed by disappearance on second check must succeed.
	fcRetry := &fakeClient{
		sessions: []labctl.Session{runningSession("id3", "lab-box3", "ubuntu-26-04")},
		listAfterDeleteSeq: [][]labctl.Session{
			{sessionWithState("id3", "lab-box3", "ubuntu-26-04", "STOPPING")},
			{},
		},
	}
	appRetry, stdoutRetry, stderrRetry := newTestApp(t, fcRetry, nil)
	if code := appRetry.Run(context.Background(), []string{"down", "id3"}); code != 0 {
		t.Fatalf("down failed despite session disappearing on retry: stderr=%s", stderrRetry.String())
	}
	if !strings.Contains(stdoutRetry.String(), "Destroyed lab-box3 (id3).") {
		t.Errorf("stdout = %q, want Destroyed confirmation", stdoutRetry.String())
	}
}

func TestInvalidMaxSlotsRejectedAndZeroExplicitlyDisables(t *testing.T) {
	badCases := []struct {
		name string
		env  map[string]string
		args []string
	}{
		{name: "negative flag", args: []string{"up", "--no-connect", "--no-equip", "--max-slots", "-1"}},
		{name: "malformed flag", args: []string{"up", "--no-connect", "--no-equip", "--max-slots", "abc"}},
		{name: "negative env", env: map[string]string{"LABRIG_MAX_SLOTS": "-2"}, args: []string{"up", "--no-connect", "--no-equip"}},
		{name: "malformed env", env: map[string]string{"LABRIG_MAX_SLOTS": "five"}, args: []string{"up", "--no-connect", "--no-equip"}},
		{name: "ls malformed env", env: map[string]string{"LABRIG_MAX_SLOTS": "bad"}, args: []string{"ls"}},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{startID: "should-not-start"}
			app, _, stderr := newTestApp(t, fc, tc.env)
			if code := app.Run(context.Background(), tc.args); code == 0 {
				t.Fatalf("case %s exited 0, want non-zero error", tc.name)
			}
			if len(fc.startedOpts) != 0 {
				t.Fatalf("case %s called Start despite invalid max-slots", tc.name)
			}
			if !strings.Contains(stderr.String(), "non-negative integer") {
				t.Errorf("stderr = %q, want validation error", stderr.String())
			}
		})
	}

	// --max-slots 0 explicitly disables slot checking even when env sets 1.
	fc := &fakeClient{
		sessions: []labctl.Session{runningSession("s1", "lab-1", "ubuntu-26-04")},
		startID:  "allowed-id",
	}
	app, _, stderr := newTestApp(t, fc, map[string]string{"LABRIG_MAX_SLOTS": "1"})
	if code := app.Run(context.Background(), []string{"up", "--no-connect", "--no-equip", "--max-slots", "0"}); code != 0 {
		t.Fatalf("--max-slots 0 failed: %s", stderr.String())
	}
	if len(fc.startedOpts) != 1 {
		t.Fatalf("startedOpts = %d, want 1", len(fc.startedOpts))
	}
}

func TestConcurrentUpSerializedByLocalLock(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "up.lock")
	fc := &fakeClient{
		startAppends: true,
		startDelay:   40 * time.Millisecond,
	}

	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			app, _, _ := newTestApp(t, fc, map[string]string{"LABRIG_MAX_SLOTS": "1"})
			app.LockPath = lockPath
			codes[idx] = app.Run(context.Background(), []string{"up", "--name", "c" + string(rune('1'+idx)), "--no-connect", "--no-equip"})
		}(i)
	}
	wg.Wait()

	successes := 0
	for _, c := range codes {
		if c == 0 {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent up successes = %d (codes=%v), want exactly 1", successes, codes)
	}
	if len(fc.startedOpts) != 1 {
		t.Fatalf("Start called %d times, want 1", len(fc.startedOpts))
	}
}

func TestSlotLockNotBrokenByOldModTimeWhileHeld(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "up.lock")
	unlock, err := acquireSlotLock(context.Background(), lockPath, time.Second)
	if err != nil {
		t.Fatalf("initial acquireSlotLock failed: %v", err)
	}
	defer unlock()

	// Backdate mtime past any hypothetical stale threshold; a live OS lock must still hold.
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}

	if unlock2, err := acquireSlotLock(context.Background(), lockPath, 150*time.Millisecond); err == nil {
		unlock2()
		t.Fatal("second acquireSlotLock stole an actively held lock with old mtime")
	}

	unlock()

	unlock3, err := acquireSlotLock(context.Background(), lockPath, time.Second)
	if err != nil {
		t.Fatalf("acquireSlotLock after release failed: %v", err)
	}
	unlock3()
}

func TestBuildEquipScriptFailsClosedOnMissingOrFailingBase64(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh test runs on Unix hosts")
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found on PATH")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found on PATH")
	}

	tools, err := profiles.ResolveTools(nil)
	if err != nil {
		t.Fatalf("ResolveTools: %v", err)
	}
	payload := BuildEquipScript(tools, false, false)

	// Case 1: bash present, base64 missing from PATH -> must exit non-zero.
	binNoBase64 := t.TempDir()
	if err := os.Symlink(bashPath, filepath.Join(binNoBase64, "bash")); err != nil {
		t.Fatal(err)
	}
	cmd1 := exec.Command(shPath, "-s")
	cmd1.Stdin = strings.NewReader(payload)
	cmd1.Env = []string{"PATH=" + binNoBase64}
	if out, err := cmd1.CombinedOutput(); err == nil {
		t.Fatalf("BuildEquipScript exited 0 when base64 was missing:\n%s", out)
	}

	// Case 2: bash present, base64 exits non-zero -> must exit non-zero and not run bash with empty input.
	binBadBase64 := t.TempDir()
	if err := os.Symlink(bashPath, filepath.Join(binBadBase64, "bash")); err != nil {
		t.Fatal(err)
	}
	badBase64 := filepath.Join(binBadBase64, "base64")
	if err := os.WriteFile(badBase64, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(shPath, "-s")
	cmd2.Stdin = strings.NewReader(payload)
	cmd2.Env = []string{"PATH=" + binBadBase64}
	if out, err := cmd2.CombinedOutput(); err == nil {
		t.Fatalf("BuildEquipScript exited 0 when base64 failed:\n%s", out)
	}
}

func TestSingleAndDoubleDashFlagsAfterPositionalPreserveTargets(t *testing.T) {
	sessions := []labctl.Session{
		runningSession("aaa", "lab-demo", "ubuntu-26-04"),
		runningSession("bbb", "ci-build", "docker"),
	}

	// Both -protect-prefix and --protect-prefix after positional must destroy aaa (lab-demo), NEVER bbb (ci-build).
	for _, flagSpelling := range []string{"-protect-prefix", "--protect-prefix"} {
		fc := &fakeClient{
			sessions:        sessions,
			listAfterDelete: []labctl.Session{sessions[1]},
		}
		app, _, stderr := newTestApp(t, fc, nil)
		if code := app.Run(context.Background(), []string{"down", "demo", flagSpelling, "ci-"}); code != 0 {
			t.Fatalf("down demo %s ci- failed: %s", flagSpelling, stderr.String())
		}
		if len(fc.destroyedIDs) != 1 || fc.destroyedIDs[0] != "aaa" {
			t.Fatalf("down demo %s ci- destroyed %v, want [aaa]", flagSpelling, fc.destroyedIDs)
		}
	}

	// Same for equip: must SSH into aaa (lab-demo), NEVER bbb (ci-build).
	for _, flagSpelling := range []string{"-protect-prefix", "--protect-prefix"} {
		fc := &fakeClient{sessions: sessions}
		app, _, stderr := newTestApp(t, fc, nil)
		if code := app.Run(context.Background(), []string{"equip", "demo", flagSpelling, "ci-"}); code != 0 {
			t.Fatalf("equip demo %s ci- failed: %s", flagSpelling, stderr.String())
		}
		if len(fc.sshRunCalls) != 1 || fc.sshRunCalls[0].id != "aaa" {
			t.Fatalf("equip demo %s ci- targeted %+v, want aaa", flagSpelling, fc.sshRunCalls)
		}
	}

	// Single-dash flags after positional in up must also stay paired with their values.
	fcUp := &fakeClient{startID: "new999"}
	appUp, _, stderrUp := newTestApp(t, fcUp, nil)
	if code := appUp.Run(context.Background(), []string{"up", "k3s", "-name", "box1", "-max-slots", "5", "-no-connect", "-no-equip"}); code != 0 {
		t.Fatalf("up with single-dash flags failed: %s", stderrUp.String())
	}
	if len(fcUp.startedOpts) != 1 || fcUp.startedOpts[0].Playground != "k3s" || fcUp.startedOpts[0].Title != "lab-box1" {
		t.Fatalf("startedOpts = %+v, want k3s/lab-box1", fcUp.startedOpts)
	}
}

func TestTrailingMissingFlagValueFailsClosedAndTerminatorPreservesPositionals(t *testing.T) {
	sessions := []labctl.Session{
		runningSession("aaa", "lab-demo", "ubuntu-26-04"),
		runningSession("bbb", "lab-other", "docker"),
	}

	// Trailing value-taking flags missing their value must fail with zero side effects.
	badInvocations := [][]string{
		{"down", "demo", "other", "--protect-prefix"},
		{"down", "demo", "other", "-protect-prefix"},
		{"equip", "lab-demo", "--protect-prefix"},
		{"equip", "lab-demo", "-protect-prefix"},
		{"ssh", "lab-demo", "--protect-prefix"},
		{"ssh", "lab-demo", "-protect-prefix"},
		{"up", "k3s", "--no-connect", "--no-equip", "--name"},
		{"up", "k3s", "--no-connect", "--no-equip", "-name"},
	}
	for _, argv := range badInvocations {
		fc := &fakeClient{sessions: sessions, startID: "should-not-start"}
		app, _, stderr := newTestApp(t, fc, nil)
		if code := app.Run(context.Background(), argv); code == 0 {
			t.Errorf("argv %v unexpectedly exited 0", argv)
		}
		if len(fc.destroyedIDs) != 0 || len(fc.sshRunCalls) != 0 || len(fc.sshInteractive) != 0 || len(fc.startedOpts) != 0 {
			t.Errorf("argv %v performed side effect despite missing flag value", argv)
		}
		if !strings.Contains(stderr.String(), "flag needs an argument") {
			t.Errorf("argv %v stderr = %q, want missing argument error", argv, stderr.String())
		}
	}

	// Trailing `--` terminator after a positional must not become an extra positional.
	fcDown := &fakeClient{
		sessions:        sessions,
		listAfterDelete: []labctl.Session{sessions[1]},
	}
	appDown, _, stderrDown := newTestApp(t, fcDown, nil)
	if code := appDown.Run(context.Background(), []string{"down", "demo", "--"}); code != 0 {
		t.Fatalf("down demo -- failed: %s", stderrDown.String())
	}
	if len(fcDown.destroyedIDs) != 1 || fcDown.destroyedIDs[0] != "aaa" {
		t.Fatalf("down demo -- destroyed %v, want [aaa]", fcDown.destroyedIDs)
	}

	fcInit := &fakeClient{}
	appInit, stdoutInit, stderrInit := newTestApp(t, fcInit, nil)
	if code := appInit.Run(context.Background(), []string{"init", "bash", "--"}); code != 0 {
		t.Fatalf("init bash -- failed: %s", stderrInit.String())
	}
	if !strings.Contains(stdoutInit.String(), "alias lup=") {
		t.Errorf("init bash -- output missing aliases:\n%s", stdoutInit.String())
	}

	// Malformed flag syntax (e.g. ---help, --=x) before `--` must fail closed with zero destroys,
	// while explicit `-- ---help` preserves literal target resolution.
	weirdSessions := []labctl.Session{runningSession("aaa", "lab----help", "ubuntu-26-04")}
	for _, bad := range [][]string{{"down", "---help"}, {"down", "--=x"}, {"down", "---"}} {
		fcBad := &fakeClient{sessions: weirdSessions}
		appBad, _, stderrBad := newTestApp(t, fcBad, nil)
		if code := appBad.Run(context.Background(), bad); code == 0 {
			t.Errorf("%v unexpectedly exited 0", bad)
		}
		if len(fcBad.destroyedIDs) != 0 {
			t.Errorf("%v destroyed %v, want zero destroys", bad, fcBad.destroyedIDs)
		}
		if !strings.Contains(stderrBad.String(), "bad flag syntax") {
			t.Errorf("%v stderr = %q, want bad flag syntax", bad, stderrBad.String())
		}
	}

	fcLit := &fakeClient{
		sessions:        weirdSessions,
		listAfterDelete: []labctl.Session{},
	}
	appLit, _, stderrLit := newTestApp(t, fcLit, nil)
	if code := appLit.Run(context.Background(), []string{"down", "--", "---help"}); code != 0 {
		t.Fatalf("down -- ---help failed: %s", stderrLit.String())
	}
	if len(fcLit.destroyedIDs) != 1 || fcLit.destroyedIDs[0] != "aaa" {
		t.Fatalf("down -- ---help destroyed %v, want [aaa]", fcLit.destroyedIDs)
	}
}
