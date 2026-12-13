package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Canepro/labrig/internal/labctl"
)

type fakeClient struct {
	sessions        []labctl.Session
	listAfterDelete []labctl.Session
	startID         string
	startedOpts     []labctl.StartOptions
	sshRunCalls     []sshRunCall
	sshInteractive  []string
	destroyedIDs    []string
	destroyCount    int
}

type sshRunCall struct {
	id         string
	machine    string
	remoteArgs []string
	stdin      string
}

func (f *fakeClient) List(_ context.Context, _ bool) ([]labctl.Session, error) {
	if f.destroyCount > 0 && f.listAfterDelete != nil {
		return f.listAfterDelete, nil
	}
	return f.sessions, nil
}

func (f *fakeClient) Start(_ context.Context, opts labctl.StartOptions) (string, error) {
	f.startedOpts = append(f.startedOpts, opts)
	return f.startID, nil
}

func (f *fakeClient) SSHRun(_ context.Context, id, machine, _ string, stdin io.Reader, _, _ io.Writer, remoteArgs ...string) error {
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
	return nil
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

func newTestApp(fc *fakeClient, env map[string]string) (*App, *bytes.Buffer, *bytes.Buffer) {
	var out, errBuf bytes.Buffer
	app := &App{
		Client:   fc,
		Stdout:   &out,
		Stderr:   &errBuf,
		Getenv:   func(k string) string { return env[k] },
		Now:      func() time.Time { return time.Date(2026, 12, 13, 21, 5, 0, 0, time.UTC) },
		GOOS:     "linux",
		BinName:  "labrig",
		LookPath: func(string) (string, error) { return "", os.ErrNotExist },
	}
	return app, &out, &errBuf
}

func runningSession(id, title, pg string) labctl.Session {
	return labctl.Session{
		ID:         id,
		Title:      title,
		Playground: labctl.PlaygroundRef{Name: pg},
		Status:     labctl.SessionStatus{StateEvents: []labctl.StateEvent{{State: "RUNNING"}}},
	}
}

func TestUpReordersFlagsAutoEquipsK3sAndUsesStdinOnly(t *testing.T) {
	fc := &fakeClient{
		sessions: []labctl.Session{runningSession("ci000001", "ci-test-abc", "docker")},
		startID:  "newpg1234567890",
	}
	app, _, stderr := newTestApp(fc, map[string]string{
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
	// Remote SSH argv must stay strictly ["bash", "-s"] with zero user/tool args.
	if strings.Join(call.remoteArgs, " ") != "bash -s" {
		t.Errorf("remoteArgs = %v, want [bash -s]", call.remoteArgs)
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
	app, _, stderr := newTestApp(fc, map[string]string{"LABRIG_MAX_SLOTS": "2"})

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
	app, stdout, stderr := newTestApp(fc, map[string]string{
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
	app2, _, stderr2 := newTestApp(fc2, nil)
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
	app, _, stderr := newTestApp(fc, map[string]string{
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
	app, _, stderr := newTestApp(fc, nil)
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
}
