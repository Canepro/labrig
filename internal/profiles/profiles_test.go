package profiles

import (
	"strings"
	"testing"
)

func TestResolvePlaygroundSlug(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: "ubuntu-26-04"},
		{in: "ubuntu", want: "ubuntu-26-04"},
		{in: "UBUNTU24", want: "ubuntu-24-04"},
		{in: "node", want: "nodejs"},
		{in: "go", want: "golang"},
		{in: "py", want: "python"},
		{in: "k8s", want: "k3s"},
		{in: "docker", want: "docker"},
		{in: "k8s-omni", want: "k8s-omni"},
		{in: "my_custom.lab-1", want: "my_custom.lab-1"},
		{in: "ubuntu; rm -rf /", wantErr: true},
		{in: "../escape", wantErr: true},
		{in: "-flag", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ResolvePlaygroundSlug(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolvePlaygroundSlug(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ResolvePlaygroundSlug(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ResolvePlaygroundSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAutoProfilesForPlayground(t *testing.T) {
	for _, slug := range []string{"k3s", "k3s-bare", "k3s-multi", "k0s", "k0s-cluster", "k8s-omni", "k8s-client-go", "k8s-example"} {
		got := AutoProfilesForPlayground(slug)
		if len(got) != 1 || got[0] != "k8s" {
			t.Errorf("AutoProfilesForPlayground(%q) = %v, want [k8s]", slug, got)
		}
	}
	for _, slug := range []string{"ubuntu-26-04", "docker", "nodejs"} {
		if got := AutoProfilesForPlayground(slug); len(got) != 0 {
			t.Errorf("AutoProfilesForPlayground(%q) = %v, want empty", slug, got)
		}
	}
}

func TestResolveToolsProfilesAndVersions(t *testing.T) {
	coreTools, err := ResolveTools(nil)
	if err != nil {
		t.Fatalf("ResolveTools(nil) error: %v", err)
	}
	if len(coreTools) == 0 {
		t.Fatal("core profile returned zero tools")
	}

	fullTools, err := ResolveTools([]string{"full", "k8s", "dev"})
	if err != nil {
		t.Fatalf("ResolveTools(full) error: %v", err)
	}

	seen := make(map[string]ToolSpec, len(fullTools))
	for _, tool := range fullTools {
		if _, dup := seen[tool.MiseKey]; dup {
			t.Errorf("duplicate tool key %q in resolved list", tool.MiseKey)
		}
		seen[tool.MiseKey] = tool
	}

	// Node must pin to lts (not bleeding-edge latest); CLIs default to latest.
	if node, ok := seen["node"]; !ok || node.Version != "lts" {
		t.Errorf("node spec = %+v, want Version=lts", node)
	}
	if rg, ok := seen["ripgrep"]; !ok || rg.Binary != "rg" || rg.Version != "latest" {
		t.Errorf("ripgrep spec = %+v, want Binary=rg Version=latest", rg)
	}
	if gh, ok := seen["github-cli"]; !ok || gh.Binary != "gh" {
		t.Errorf("github-cli spec = %+v, want Binary=gh", gh)
	}
	if stern, ok := seen["stern"]; !ok || stern.Profile != "k8s" {
		t.Errorf("stern spec = %+v, want Profile=k8s", stern)
	}
	for _, opsKey := range []string{"tmux", "lazydocker", "lazygit", "xh", "dive", "trivy"} {
		if spec, ok := seen[opsKey]; !ok || spec.Profile != "ops" || spec.Version != "latest" {
			t.Errorf("%s spec = %+v, want Profile=ops Version=latest", opsKey, spec)
		}
	}

	if _, err := ResolveTools([]string{"bogus"}); err == nil {
		t.Error("ResolveTools([bogus]) = nil error, want error")
	}
}

func TestRenderMiseTOMLAndSpecs(t *testing.T) {
	tools, err := ResolveTools([]string{"k8s"})
	if err != nil {
		t.Fatalf("ResolveTools error: %v", err)
	}
	toml := RenderMiseTOML(tools)
	if !strings.Contains(toml, "[tools]\n") || !strings.Contains(toml, `"kubectl" = "latest"`) {
		t.Errorf("unexpected TOML output:\n%s", toml)
	}
	specs := FormatToolSpecs(tools)
	if !strings.Contains(specs, "ripgrep|rg|latest\n") || !strings.Contains(specs, "stern|stern|latest\n") {
		t.Errorf("unexpected pipe specs:\n%s", specs)
	}
}
