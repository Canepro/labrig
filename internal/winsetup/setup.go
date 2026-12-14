package winsetup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Canepro/labrig/internal/profiles"
)

// PortableTool describes a Windows-only tool that can be placed under ~/Tools
// when Scoop is unavailable on a locked-down corporate workstation.
type PortableTool struct {
	Name       string
	ScoopPkg   string
	RelBins    []string // Relative paths checked under ~/Tools/<Name>
	ExtraPaths []string // Extra relative directories needed on PATH (e.g. PortableGit DLLs)
	GUIOnly    bool     // Skip PATH registration for GUI apps like MobaXterm
}

// WindowsOnlyTools lists the tools that mise does not natively replace on
// locked-down Windows workstations.
func WindowsOnlyTools() []PortableTool {
	return []PortableTool{
		{Name: "pwsh", ScoopPkg: "pwsh", RelBins: []string{"pwsh.exe"}},
		{Name: "git", ScoopPkg: "git", RelBins: []string{`cmd\git.exe`, `bin\git.exe`, `mingw64\bin\git.exe`}, ExtraPaths: []string{`mingw64\bin`, `usr\bin`}},
		{Name: "azure-cli", ScoopPkg: "azure-cli", RelBins: []string{`bin\az.cmd`, `az.cmd`}},
		{Name: "MobaXterm", ScoopPkg: "extras/mobaxterm", RelBins: []string{"MobaXterm.exe", "MobaXterm_Personal_*.exe"}, GUIOnly: true},
	}
}

// FoundPortableTool records a discovered portable binary under ~/Tools.
type FoundPortableTool struct {
	Name       string
	BinaryPath string
	PathDirs   []string
	GUIOnly    bool
}

// MergeUserPath appends any missing directories to a Windows User PATH string
// using case-insensitive, trailing-slash-normalized deduplication.
// It operates strictly on the User PATH (never merging Machine PATH).
func MergeUserPath(existingUserPath string, dirsToAdd []string) (merged string, added []string) {
	seen := make(map[string]bool)
	var parts []string

	for _, raw := range strings.Split(existingUserPath, ";") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		norm := normalizeWinDir(entry)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		parts = append(parts, entry)
	}

	for _, raw := range dirsToAdd {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		norm := normalizeWinDir(entry)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		parts = append(parts, entry)
		added = append(added, entry)
	}

	return strings.Join(parts, ";"), added
}

func normalizeWinDir(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	// Keep drive root like C:\ intact while trimming trailing slashes on normal dirs.
	for len(s) > 3 && strings.HasSuffix(s, `\`) {
		s = strings.TrimSuffix(s, `\`)
	}
	return strings.ToLower(s)
}

// DiscoverPortableTools scans toolsRoot (typically ~/Tools) for manually
// extracted Windows-only portable tools.
func DiscoverPortableTools(toolsRoot string) []FoundPortableTool {
	var found []FoundPortableTool
	for _, tool := range WindowsOnlyTools() {
		base := filepath.Join(toolsRoot, tool.Name)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		bin := findFirstMatchingBinary(base, tool.RelBins)
		if bin == "" {
			continue
		}
		item := FoundPortableTool{
			Name:       tool.Name,
			BinaryPath: bin,
			GUIOnly:    tool.GUIOnly,
		}
		if !tool.GUIOnly {
			item.PathDirs = append(item.PathDirs, filepath.Dir(bin))
			for _, extra := range tool.ExtraPaths {
				full := filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(extra, `\`, "/")))
				if info, err := os.Stat(full); err == nil && info.IsDir() {
					item.PathDirs = append(item.PathDirs, full)
				}
			}
		}
		found = append(found, item)
	}
	return found
}

func findFirstMatchingBinary(base string, relPatterns []string) string {
	for _, pat := range relPatterns {
		joined := filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(pat, `\`, "/")))
		if strings.ContainsAny(pat, "*?[") {
			matches, err := filepath.Glob(joined)
			if err == nil && len(matches) > 0 {
				return matches[0]
			}
			continue
		}
		if info, err := os.Stat(joined); err == nil && !info.IsDir() {
			return joined
		}
	}
	return ""
}

// SetupPlan describes the non-admin workstation setup steps for the user.
type SetupPlan struct {
	HomeDir          string
	ToolsRoot        string
	MiseConfigPath   string
	HasMise          bool
	HasScoop         bool
	Tools            []profiles.ToolSpec
	PortableFound    []FoundPortableTool
	RecommendedPaths []string
}

// PlanOptions configures workstation environment paths for BuildPlan.
type PlanOptions struct {
	HomeDir       string
	XDGConfigHome string
	LocalAppData  string
	MiseDataDir   string
	HasMise       bool
	HasScoop      bool
	ExtraProfiles []string
}

// BuildPlan prepares a deterministic no-admin setup plan for Windows (or POSIX
// hosts via the shared mise config path).
func BuildPlan(opts PlanOptions) (SetupPlan, error) {
	tools, err := profiles.ResolveTools(opts.ExtraProfiles)
	if err != nil {
		return SetupPlan{}, err
	}
	toolsRoot := filepath.Join(opts.HomeDir, "Tools")
	configBase := strings.TrimSpace(opts.XDGConfigHome)
	if configBase == "" {
		configBase = filepath.Join(opts.HomeDir, ".config")
	}
	miseConf := filepath.Join(configBase, "mise", "conf.d", "labrig.toml")
	found := DiscoverPortableTools(toolsRoot)

	// mise stores Windows shims under %MISE_DATA_DIR%\shims or %LOCALAPPDATA%\mise\shims.
	var shimsDir string
	if md := strings.TrimSpace(opts.MiseDataDir); md != "" {
		shimsDir = filepath.Join(md, "shims")
	} else if lad := strings.TrimSpace(opts.LocalAppData); lad != "" {
		shimsDir = filepath.Join(lad, "mise", "shims")
	} else {
		shimsDir = filepath.Join(opts.HomeDir, "AppData", "Local", "mise", "shims")
	}

	var dirs []string
	dirs = append(dirs, toolsRoot)
	dirs = append(dirs, shimsDir)
	for _, f := range found {
		dirs = append(dirs, f.PathDirs...)
	}

	return SetupPlan{
		HomeDir:          opts.HomeDir,
		ToolsRoot:        toolsRoot,
		MiseConfigPath:   miseConf,
		HasMise:          opts.HasMise,
		HasScoop:         opts.HasScoop,
		Tools:            tools,
		PortableFound:    found,
		RecommendedPaths: dirs,
	}, nil
}

// FormatPlan renders a concise human-readable plan without mutating the machine.
func FormatPlan(plan SetupPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "No-admin Windows setup plan\n")
	fmt.Fprintf(&b, "  Tools root:  %s\n", plan.ToolsRoot)
	fmt.Fprintf(&b, "  mise config: %s\n", plan.MiseConfigPath)
	fmt.Fprintf(&b, "  mise found:  %v\n", plan.HasMise)
	fmt.Fprintf(&b, "  Scoop found: %v\n\n", plan.HasScoop)

	if !plan.HasMise {
		b.WriteString("1. Install mise in user space (no admin):\n")
		b.WriteString("   irm https://mise.run/powershell | iex\n")
		b.WriteString("   # or: winget install jdx.mise --scope user\n\n")
	}
	fmt.Fprintf(&b, "2. Shared CLI tools (%d tools in %s):\n   ", len(plan.Tools), plan.MiseConfigPath)
	names := make([]string, 0, len(plan.Tools))
	for _, t := range plan.Tools {
		names = append(names, fmt.Sprintf("%s@%s", t.MiseKey, t.Version))
	}
	b.WriteString(strings.Join(names, ", "))
	b.WriteString("\n   mise install\n\n")

	if plan.HasScoop {
		b.WriteString("3. Windows-only extras via Scoop (no admin):\n")
		var scoopPkgs []string
		needsExtras := false
		for _, tool := range WindowsOnlyTools() {
			if tool.ScoopPkg == "" {
				continue
			}
			scoopPkgs = append(scoopPkgs, tool.ScoopPkg)
			if strings.HasPrefix(tool.ScoopPkg, "extras/") {
				needsExtras = true
			}
		}
		if needsExtras {
			b.WriteString("   scoop bucket add extras\n")
		}
		fmt.Fprintf(&b, "   scoop install %s\n\n", strings.Join(scoopPkgs, " "))
	} else {
		b.WriteString("3. Windows-only extras (Scoop not found; portable fallback under ~/Tools):\n")
		if len(plan.PortableFound) == 0 {
			b.WriteString("   No portable binaries detected yet under Tools\\{pwsh,git,azure-cli,MobaXterm}.\n")
		} else {
			for _, f := range plan.PortableFound {
				note := "PATH ready"
				if f.GUIOnly {
					note = "GUI app (PATH skipped)"
				}
				fmt.Fprintf(&b, "   [ok] %-10s %s (%s)\n", f.Name, f.BinaryPath, note)
			}
		}
		b.WriteString("   Tip: if corporate policy allows Scoop (https://scoop.sh), it installs and updates all four automatically.\n\n")
	}

	b.WriteString("4. Enable labrig + kubectl aliases in your PowerShell $PROFILE:\n")
	b.WriteString("   labrig init pwsh | Out-String | Invoke-Expression\n")
	return b.String()
}
