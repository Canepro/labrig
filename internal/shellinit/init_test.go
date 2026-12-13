package shellinit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Canepro/labrig"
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
}
