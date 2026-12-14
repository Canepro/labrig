package shellinit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Canepro/labrig"
	"github.com/Canepro/labrig/internal/profiles"
)

func TestRenderBashZshAndPwsh(t *testing.T) {
	for _, sh := range []string{"bash", "zsh"} {
		out, err := Render(sh, "labrig", true)
		if err != nil {
			t.Fatalf("Render(%q) error: %v", sh, err)
		}
		if !strings.Contains(out, "alias lup='labrig up'") || !strings.Contains(out, "klogs()") {
			t.Errorf("Render(%q) missing expected shortcuts/functions", sh)
		}
	}

	noKube, err := Render("zsh", "labrig", false)
	if err != nil {
		t.Fatalf("Render(zsh, noKube) error: %v", err)
	}
	if strings.Contains(noKube, "klogs()") {
		t.Error("Render(noKube=true) unexpectedly included kubectl functions")
	}

	pwsh, err := Render("pwsh", "labrig", true)
	if err != nil {
		t.Fatalf("Render(pwsh) error: %v", err)
	}
	if !strings.Contains(pwsh, "function lup") || !strings.Contains(pwsh, "function klogs") {
		t.Errorf("Render(pwsh) missing expected functions")
	}

	if _, err := Render("fish", "labrig", true); err == nil {
		t.Error("Render(fish) = nil error, want unsupported shell error")
	}
}

func TestBashKubeAliasesBehavior(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash behavior test runs on POSIX hosts")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found on PATH")
	}

	tmp := t.TempDir()

	// Verify both generated bash init and canonical bootstrap.sh pass bash -n.
	bashInit, err := Render("bash", "labrig", true)
	if err != nil {
		t.Fatalf("Render(bash) error: %v", err)
	}
	initFile := filepath.Join(tmp, "init.sh")
	if err := os.WriteFile(initFile, []byte(bashInit), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bashPath, "-n", initFile).CombinedOutput(); err != nil {
		t.Fatalf("bash -n init.sh failed: %v\n%s", err, out)
	}
	bootFile := filepath.Join(tmp, "bootstrap.sh")
	if err := os.WriteFile(bootFile, []byte(labrig.BootstrapScript), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bashPath, "-n", bootFile).CombinedOutput(); err != nil {
		t.Fatalf("bash -n bootstrap.sh failed: %v\n%s", err, out)
	}

	// Stub kubectl to print each received argument separated by '|' so we prove
	// real argument binding and quoting (including the 1-arg klogs/kexec fixes).
	stubDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(stubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stubKubectl := filepath.Join(stubDir, "kubectl")
	if err := os.WriteFile(stubKubectl, []byte("#!/usr/bin/env bash\nIFS='|'; printf '%s\\n' \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		call string
		want string
	}{
		{call: `klogs my-pod`, want: "logs|-f|my-pod"},
		{call: `klogs my-pod --tail=50`, want: "logs|-f|my-pod|--tail=50"},
		{call: `klogs prod my-pod --tail=50`, want: "logs|-n|prod|-f|my-pod|--tail=50"},
		{call: `klogs -n prod my-pod --since=5m`, want: "logs|-n|prod|-f|my-pod|--since=5m"},
		{call: `kexec my-pod`, want: "exec|-it|my-pod|--|sh"},
		{call: `kexec my-pod bash`, want: "exec|-it|my-pod|--|bash"},
		{call: `kexec prod my-pod bash`, want: "exec|-it|-n|prod|my-pod|--|bash"},
		{call: `kexec prod my-pod -- sh -c "echo hi there"`, want: "exec|-it|-n|prod|my-pod|--|sh|-c|echo hi there"},
		{call: `kexec -n prod my-pod`, want: "exec|-it|-n|prod|my-pod|--|sh"},
		{call: `kexec -n prod my-pod --`, want: "exec|-it|-n|prod|my-pod|--|sh"},
		{call: `kexec -n prod my-pod sh -c "echo hi there"`, want: "exec|-it|-n|prod|my-pod|--|sh|-c|echo hi there"},
		{call: `kexec my-pod -- sh -c "echo hi there"`, want: "exec|-it|my-pod|--|sh|-c|echo hi there"},
	}

	for _, tc := range cases {
		cmd := exec.Command(bashPath, "-c", "source "+initFile+" && "+tc.call)
		cmd.Env = append(os.Environ(), "PATH="+stubDir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%s failed: %v (%s)", tc.call, err, out)
			continue
		}
		got := strings.TrimSpace(string(out))
		if got != tc.want {
			t.Errorf("%s -> %q, want %q", tc.call, got, tc.want)
		}
	}

	// Interactive bash with `set -eu` must source cleanly even when `complete`
	// is disabled or kubectl completion emits failing code.
	compStubDir := t.TempDir()
	compKubectl := filepath.Join(compStubDir, "kubectl")
	if err := os.WriteFile(compKubectl, []byte("#!/usr/bin/env bash\nif [ \"$1\" = \"completion\" ]; then echo 'complete -F __start_kubectl kubectl; __start_kubectl() { :; }'; exit 0; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmdNoComplete := exec.Command(bashPath, "-ic", "set -eu; enable -n complete; source "+initFile+"; echo ok")
	cmdNoComplete.Env = append(os.Environ(), "PATH="+compStubDir+":"+os.Getenv("PATH"))
	if out, err := cmdNoComplete.CombinedOutput(); err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("interactive bash without complete under set -eu failed: %v (%s)", err, out)
	}
}

func TestPwshKubeAliasesBehavior(t *testing.T) {
	pwshPath, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not found on PATH")
	}

	pwshInit, err := Render("pwsh", "labrig", true)
	if err != nil {
		t.Fatalf("Render(pwsh) error: %v", err)
	}
	tmp := t.TempDir()
	initFile := filepath.Join(tmp, "init.ps1")
	if err := os.WriteFile(initFile, []byte(pwshInit), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		call string
		want string
	}{
		{call: `klogs my-pod`, want: "logs|-f|my-pod"},
		{call: `klogs my-pod --tail=50`, want: "logs|-f|my-pod|--tail=50"},
		{call: `klogs prod my-pod --tail=50`, want: "logs|-n|prod|-f|my-pod|--tail=50"},
		{call: `klogs -n prod my-pod --since=5m`, want: "logs|-n|prod|-f|my-pod|--since=5m"},
		{call: `kexec my-pod`, want: "exec|-it|my-pod|--|sh"},
		{call: `kexec my-pod bash`, want: "exec|-it|my-pod|--|bash"},
		{call: `kexec -n prod my-pod bash`, want: "exec|-it|-n|prod|my-pod|--|bash"},
		{call: `kexec -n prod my-pod -- sh -c 'echo hi there'`, want: "exec|-it|-n|prod|my-pod|--|sh|-c|echo hi there"},
		{call: `kexec -n prod my-pod`, want: "exec|-it|-n|prod|my-pod|--|sh"},
		{call: `kexec -n prod my-pod --`, want: "exec|-it|-n|prod|my-pod|--|sh"},
		{call: `kexec -n prod my-pod sh -c 'echo hi there'`, want: "exec|-it|-n|prod|my-pod|--|sh|-c|echo hi there"},
		{call: `kexec my-pod -- sh -c 'echo hi there'`, want: "exec|-it|my-pod|--|sh|-c|echo hi there"},
	}

	for _, tc := range cases {
		script := "Get-Content -Path '" + strings.ReplaceAll(initFile, "'", "''") + "' | Out-String | Invoke-Expression; " +
			"function kubectl { ($args -join '|') }; " + tc.call
		out, err := exec.Command(pwshPath, "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		if err != nil {
			t.Errorf("%s failed: %v (%s)", tc.call, err, out)
			continue
		}
		got := strings.TrimSpace(string(out))
		if got != tc.want {
			t.Errorf("%s -> %q, want %q", tc.call, got, tc.want)
		}
	}
}

func TestBootstrapIncrementalToolsMarkersAndSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bootstrap.sh test runs on POSIX hosts")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found on PATH")
	}

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	xdgConfig := filepath.Join(tmp, "config dir with spaces")
	xdgData := filepath.Join(tmp, "data dir with spaces")
	localBin := filepath.Join(homeDir, ".local", "bin")
	shimsDir := filepath.Join(xdgData, "mise", "shims")
	for _, d := range []string{localBin, shimsDir, xdgConfig} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Create a symlinked .bashrc pointing to a real dotfiles target.
	realBashrc := filepath.Join(tmp, "dotfiles-bashrc")
	if err := os.WriteFile(realBashrc, []byte("# existing user config\nexport FOO=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkBashrc := filepath.Join(homeDir, ".bashrc")
	if err := os.Symlink(realBashrc, symlinkBashrc); err != nil {
		t.Fatal(err)
	}

	// Simulate mise: `mise install` logs each invocation and creates executable shims
	// for every key in labrig.toml.
	miseLog := filepath.Join(tmp, "mise-install.log")
	fakeMise := filepath.Join(localBin, "mise")
	miseScript := `#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "install" ]; then
  echo "install" >> "` + miseLog + `"
  conf="${XDG_CONFIG_HOME}/mise/conf.d/labrig.toml"
  shims="${XDG_DATA_HOME}/mise/shims"
  mkdir -p "$shims"
  while IFS= read -r line; do
    case "$line" in
      \"*\"*=*\"*\")
        key="${line#\"}"
        key="${key%%\"*}"
        printf '#!/usr/bin/env bash\necho %s\n' "$key" > "$shims/$key"
        chmod +x "$shims/$key"
        ;;
    esac
  done < "$conf"
fi
`
	if err := os.WriteFile(fakeMise, []byte(miseScript), 0o755); err != nil {
		t.Fatal(err)
	}

	bootFile := filepath.Join(tmp, "bootstrap.sh")
	if err := os.WriteFile(bootFile, []byte(labrig.BootstrapScript), 0o755); err != nil {
		t.Fatal(err)
	}

	runBoot := func(specs string) ([]byte, error) {
		cmd := exec.Command(bashPath, bootFile)
		cmd.Env = []string{
			"HOME=" + homeDir,
			"XDG_CONFIG_HOME=" + xdgConfig,
			"XDG_DATA_HOME=" + xdgData,
			"PATH=" + localBin + ":/usr/bin:/bin",
			"LABRIG_TOOL_SPECS=" + specs,
			"LABRIG_ALIASES_B64=IyBhbGlhc2VzCg==",
		}
		return cmd.CombinedOutput()
	}

	// Run 1: install alpha.
	if out, err := runBoot("alpha|alpha|latest\n"); err != nil {
		t.Fatalf("bootstrap run 1 failed: %v\n%s", err, out)
	}
	confPath := filepath.Join(xdgConfig, "mise", "conf.d", "labrig.toml")
	conf1, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatalf("read conf after run 1: %v", err)
	}
	if !strings.Contains(string(conf1), `"alpha" = "latest"`) {
		t.Fatalf("run 1 conf missing alpha:\n%s", conf1)
	}

	// Run 2: request alpha + beta after alpha shim already exists; alpha must stay in labrig.toml.
	if out, err := runBoot("alpha|alpha|latest\nbeta|beta|latest\n"); err != nil {
		t.Fatalf("bootstrap run 2 failed: %v\n%s", err, out)
	}
	conf2, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatalf("read conf after run 2: %v", err)
	}
	if !strings.Contains(string(conf2), `"alpha" = "latest"`) || !strings.Contains(string(conf2), `"beta" = "latest"`) {
		t.Fatalf("run 2 dropped previously managed tool:\n%s", conf2)
	}

	// Stale/broken mise shim must still invoke `mise install` to reconcile rather than skipping.
	staleShim := filepath.Join(shimsDir, "gamma")
	if err := os.WriteFile(staleShim, []byte("#!/usr/bin/env bash\nexit 127\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	beforeLog, _ := os.ReadFile(miseLog)
	if out, err := runBoot("gamma|gamma|latest\n"); err != nil {
		t.Fatalf("bootstrap stale-shim run failed: %v\n%s", err, out)
	}
	afterLog, _ := os.ReadFile(miseLog)
	if len(afterLog) <= len(beforeLog) {
		t.Fatalf("stale mise shim prevented mise install reconciliation (log unchanged: %q)", string(afterLog))
	}
	conf3, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf3), `"gamma" = "latest"`) {
		t.Fatalf("stale-shim run omitted gamma from labrig.toml:\n%s", conf3)
	}

	// Symlinked .bashrc must remain a symlink and update the real target.
	fi, err := os.Lstat(symlinkBashrc)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf(".bashrc symlink was broken: mode=%v err=%v", fi.Mode(), err)
	}
	rcContent, err := os.ReadFile(realBashrc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rcContent), "export FOO=bar") || !strings.Contains(string(rcContent), "# >>> labrig >>>") {
		t.Fatalf("real bashrc missing user config or labrig block:\n%s", rcContent)
	}

	// Unbalanced opening marker must fail closed and leave the file untouched.
	brokenContent := "# top\n# >>> labrig >>>\nexport KEEP_ME=1\n"
	if err := os.WriteFile(realBashrc, []byte(brokenContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runBoot("alpha|alpha|latest\n"); err == nil {
		t.Fatalf("expected failure on unbalanced markers, got success:\n%s", out)
	}
	afterBroken, err := os.ReadFile(realBashrc)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBroken) != brokenContent {
		t.Fatalf("unbalanced marker run modified user bashrc:\ngot:  %q\nwant: %q", string(afterBroken), brokenContent)
	}
}

func TestBootstrapCatalogMatchesGoProfiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bootstrap.sh catalog test runs on POSIX hosts")
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found on PATH")
	}

	tmp := t.TempDir()
	bootFile := filepath.Join(tmp, "bootstrap.sh")
	// Strip final `main "$@"` so sourcing bootstrap.sh exposes default_tool_specs cleanly.
	src := strings.Replace(labrig.BootstrapScript, "\nmain \"$@\"", "\n", 1)
	if err := os.WriteFile(bootFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bashPath, "-c", `source "`+bootFile+`" && LABRIG_WITH=full default_tool_specs`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("default_tool_specs failed: %v\n%s", err, out)
	}

	fullTools, err := profiles.ResolveTools([]string{"full"})
	if err != nil {
		t.Fatalf("ResolveTools(full): %v", err)
	}
	want := profiles.FormatToolSpecs(fullTools)
	if string(out) != want {
		t.Fatalf("bootstrap.sh catalog drifted from profiles.go:\ngot:\n%s\nwant:\n%s", string(out), want)
	}
}
