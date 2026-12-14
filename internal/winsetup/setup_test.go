package winsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeUserPathDedupAndPreservation(t *testing.T) {
	// Starting from empty User PATH must not produce a leading semicolon.
	merged, added := MergeUserPath("", []string{`C:\Users\alice\Tools`, `C:\Users\alice\.local\share\mise\shims`})
	if merged != `C:\Users\alice\Tools;C:\Users\alice\.local\share\mise\shims` {
		t.Fatalf("merged empty = %q", merged)
	}
	if len(added) != 2 {
		t.Fatalf("added len = %d, want 2", len(added))
	}

	// Case-insensitive and trailing-backslash duplicates must be skipped, while
	// distinct subdirectories (Tools vs Tools\git\cmd) are kept.
	existing := `C:\Users\Alice\Tools\;C:\Existing\Bin;;`
	merged, added = MergeUserPath(existing, []string{
		`c:\users\alice\tools`,
		`C:\Users\Alice\Tools\git\cmd`,
		`C:\Users\Alice\Tools\git\cmd\`,
	})
	if len(added) != 1 || added[0] != `C:\Users\Alice\Tools\git\cmd` {
		t.Fatalf("added = %v, want [C:\\Users\\Alice\\Tools\\git\\cmd]", added)
	}
	if strings.Contains(merged, ";;") || strings.HasPrefix(merged, ";") {
		t.Errorf("merged PATH contains empty segments: %q", merged)
	}
	if strings.Count(strings.ToLower(merged), `c:\users\alice\tools\git\cmd`) != 1 {
		t.Errorf("expected single git\\cmd entry in %q", merged)
	}
}

func TestDiscoverPortableTools(t *testing.T) {
	toolsRoot := t.TempDir()

	// Create PortableGit layout with extra DLL dirs.
	for _, rel := range []string{
		"git/cmd/git.exe",
		"git/mingw64/bin/libcurl.dll",
		"git/usr/bin/env.exe",
		"MobaXterm/MobaXterm_Personal_25.3.exe",
	} {
		p := filepath.Join(toolsRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	found := DiscoverPortableTools(toolsRoot)
	if len(found) != 2 {
		t.Fatalf("found %d tools, want 2: %+v", len(found), found)
	}

	byName := map[string]FoundPortableTool{}
	for _, f := range found {
		byName[f.Name] = f
	}
	git := byName["git"]
	if len(git.PathDirs) != 3 {
		t.Errorf("git PathDirs = %v, want 3 (cmd, mingw64/bin, usr/bin)", git.PathDirs)
	}
	moba := byName["MobaXterm"]
	if !moba.GUIOnly || len(moba.PathDirs) != 0 {
		t.Errorf("MobaXterm = %+v, want GUIOnly=true and zero PathDirs", moba)
	}
}

func TestFormatPlanUsesCatalogScoopPkgsAndPwshOutString(t *testing.T) {
	home := t.TempDir()
	localAppData := filepath.Join(home, "AppData", "Local")
	xdgConfig := filepath.Join(home, "custom-xdg")

	plan, err := BuildPlan(PlanOptions{
		HomeDir:       home,
		XDGConfigHome: xdgConfig,
		LocalAppData:  localAppData,
		HasMise:       false,
		HasScoop:      true,
	})
	if err != nil {
		t.Fatalf("BuildPlan error: %v", err)
	}
	wantShims := filepath.Join(localAppData, "mise", "shims")
	foundShims := false
	for _, p := range plan.RecommendedPaths {
		if p == wantShims {
			foundShims = true
		}
	}
	if !foundShims {
		t.Errorf("RecommendedPaths = %v, want Windows LOCALAPPDATA shims %q", plan.RecommendedPaths, wantShims)
	}
	wantConf := filepath.Join(xdgConfig, "mise", "conf.d", "labrig.toml")
	if plan.MiseConfigPath != wantConf {
		t.Errorf("MiseConfigPath = %q, want %q", plan.MiseConfigPath, wantConf)
	}

	// MISE_DATA_DIR takes precedence over LOCALAPPDATA.
	customMiseData := filepath.Join(home, "mise-data")
	plan2, err := BuildPlan(PlanOptions{
		HomeDir:      home,
		LocalAppData: localAppData,
		MiseDataDir:  customMiseData,
		HasMise:      true,
		HasScoop:     true,
	})
	if err != nil {
		t.Fatalf("BuildPlan(MISE_DATA_DIR) error: %v", err)
	}
	wantCustomShims := filepath.Join(customMiseData, "shims")
	foundCustom := false
	for _, p := range plan2.RecommendedPaths {
		if p == wantCustomShims {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Errorf("RecommendedPaths with MISE_DATA_DIR = %v, want %q", plan2.RecommendedPaths, wantCustomShims)
	}

	rendered := FormatPlan(plan)
	if !strings.Contains(rendered, "irm https://mise.run/powershell | iex") {
		t.Errorf("FormatPlan missing documented mise PowerShell installer:\n%s", rendered)
	}
	if !strings.Contains(rendered, "scoop bucket add extras") {
		t.Errorf("FormatPlan missing scoop extras bucket:\n%s", rendered)
	}
	if !strings.Contains(rendered, "scoop install pwsh git azure-cli extras/mobaxterm") {
		t.Errorf("FormatPlan missing catalog-generated scoop install command:\n%s", rendered)
	}
	if !strings.Contains(rendered, "labrig init pwsh | Out-String | Invoke-Expression") {
		t.Errorf("FormatPlan missing Out-String PowerShell init pipeline:\n%s", rendered)
	}
}
