package profiles

import (
	"fmt"
	"regexp"
	"strings"
)

// ToolSpec describes one tool managed through mise.
type ToolSpec struct {
	MiseKey string // Official mise core or registry key (e.g. "ripgrep", "github-cli")
	Binary  string // Binary checked on PATH to skip already-installed tools (e.g. "rg", "gh")
	Version string // Default version spec ("latest" or "lts")
	Profile string // Owning profile name
}

var validSlugRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

var playgroundAliases = map[string]string{
	"":         "ubuntu-26-04",
	"ubuntu":   "ubuntu-26-04",
	"ubuntu26": "ubuntu-26-04",
	"ubuntu24": "ubuntu-24-04",
	"ubuntu22": "ubuntu-22-04",
	"debian":   "debian-stable",
	"node":     "nodejs",
	"go":       "golang",
	"py":       "python",
	"k8s":      "k3s",
}

var k8sPlaygrounds = map[string]bool{
	"k3s":           true,
	"k3s-bare":      true,
	"k0s":           true,
	"k8s-omni":      true,
	"k8s-client-go": true,
}

var profileOrder = []string{"core", "k8s", "dev", "iac", "ops"}

var profileCatalog = map[string][]ToolSpec{
	"core": {
		{MiseKey: "jq", Binary: "jq", Version: "latest", Profile: "core"},
		{MiseKey: "yq", Binary: "yq", Version: "latest", Profile: "core"},
		{MiseKey: "ripgrep", Binary: "rg", Version: "latest", Profile: "core"},
		{MiseKey: "fd", Binary: "fd", Version: "latest", Profile: "core"},
		{MiseKey: "bat", Binary: "bat", Version: "latest", Profile: "core"},
		{MiseKey: "eza", Binary: "eza", Version: "latest", Profile: "core"},
		{MiseKey: "fzf", Binary: "fzf", Version: "latest", Profile: "core"},
		{MiseKey: "zoxide", Binary: "zoxide", Version: "latest", Profile: "core"},
		{MiseKey: "github-cli", Binary: "gh", Version: "latest", Profile: "core"},
		{MiseKey: "starship", Binary: "starship", Version: "latest", Profile: "core"},
	},
	"k8s": {
		{MiseKey: "kubectl", Binary: "kubectl", Version: "latest", Profile: "k8s"},
		{MiseKey: "helm", Binary: "helm", Version: "latest", Profile: "k8s"},
		{MiseKey: "k9s", Binary: "k9s", Version: "latest", Profile: "k8s"},
		{MiseKey: "stern", Binary: "stern", Version: "latest", Profile: "k8s"},
	},
	"dev": {
		{MiseKey: "go", Binary: "go", Version: "latest", Profile: "dev"},
		{MiseKey: "uv", Binary: "uv", Version: "latest", Profile: "dev"},
		{MiseKey: "node", Binary: "node", Version: "lts", Profile: "dev"},
		{MiseKey: "pnpm", Binary: "pnpm", Version: "latest", Profile: "dev"},
		{MiseKey: "bun", Binary: "bun", Version: "latest", Profile: "dev"},
		{MiseKey: "shellcheck", Binary: "shellcheck", Version: "latest", Profile: "dev"},
		{MiseKey: "delta", Binary: "delta", Version: "latest", Profile: "dev"},
	},
	"iac": {
		{MiseKey: "terraform", Binary: "terraform", Version: "latest", Profile: "iac"},
		{MiseKey: "opentofu", Binary: "tofu", Version: "latest", Profile: "iac"},
	},
	"ops": {
		{MiseKey: "tmux", Binary: "tmux", Version: "latest", Profile: "ops"},
		{MiseKey: "lazydocker", Binary: "lazydocker", Version: "latest", Profile: "ops"},
		{MiseKey: "lazygit", Binary: "lazygit", Version: "latest", Profile: "ops"},
		{MiseKey: "xh", Binary: "xh", Version: "latest", Profile: "ops"},
		{MiseKey: "dive", Binary: "dive", Version: "latest", Profile: "ops"},
		{MiseKey: "trivy", Binary: "trivy", Version: "latest", Profile: "ops"},
	},
}

// ValidProfileNames returns the user-selectable profile names.
func ValidProfileNames() []string {
	return []string{"core", "k8s", "dev", "iac", "ops", "full"}
}

// ResolvePlaygroundSlug maps friendly shorthand names to official iximiuz catalog slugs
// and validates that the resulting slug is safe to pass to labctl.
func ResolvePlaygroundSlug(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if mapped, ok := playgroundAliases[strings.ToLower(trimmed)]; ok {
		return mapped, nil
	}
	if !validSlugRE.MatchString(trimmed) {
		return "", fmt.Errorf("invalid playground slug %q: use letters, digits, '.', '_' or '-'", input)
	}
	return trimmed, nil
}

// AutoProfilesForPlayground returns extra profiles automatically layered on
// top of core for specific playground types (e.g. k8s tools on k3s/k8s-* playgrounds).
func AutoProfilesForPlayground(slug string) []string {
	s := strings.ToLower(strings.TrimSpace(slug))
	if k8sPlaygrounds[s] || strings.HasPrefix(s, "k8s-") || strings.HasPrefix(s, "k3s-") || strings.HasPrefix(s, "k0s-") {
		return []string{"k8s"}
	}
	return nil
}

// ParseProfileCSV splits a comma-separated list of profile names.
func ParseProfileCSV(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ResolveTools composes the core profile with any requested extra profiles in
// deterministic order, deduplicating tools and rejecting unknown profiles.
func ResolveTools(extraProfiles []string) ([]ToolSpec, error) {
	selected := map[string]bool{"core": true}
	for _, raw := range extraProfiles {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || name == "core" {
			continue
		}
		if name == "full" {
			for _, p := range profileOrder {
				selected[p] = true
			}
			continue
		}
		if _, ok := profileCatalog[name]; !ok {
			return nil, fmt.Errorf("unknown profile %q (valid: %s)", raw, strings.Join(ValidProfileNames(), ", "))
		}
		selected[name] = true
	}

	seen := make(map[string]bool)
	var tools []ToolSpec
	for _, p := range profileOrder {
		if !selected[p] {
			continue
		}
		for _, t := range profileCatalog[p] {
			if seen[t.MiseKey] {
				continue
			}
			seen[t.MiseKey] = true
			tools = append(tools, t)
		}
	}
	return tools, nil
}

// FormatToolSpecs encodes tools in the pipe-delimited format expected by bootstrap.sh
// (mise_key|binary_name|version).
func FormatToolSpecs(tools []ToolSpec) string {
	var b strings.Builder
	for _, t := range tools {
		b.WriteString(t.MiseKey)
		b.WriteByte('|')
		b.WriteString(t.Binary)
		b.WriteByte('|')
		b.WriteString(t.Version)
		b.WriteByte('\n')
	}
	return b.String()
}

// RenderMiseTOML renders a clean mise.toml snippet for the given tools.
func RenderMiseTOML(tools []ToolSpec) string {
	var b strings.Builder
	b.WriteString("# Generated by labrig. Pin overrides in ~/.config/mise/conf.d/zz-local.toml\n")
	b.WriteString("[tools]\n")
	for _, t := range tools {
		fmt.Fprintf(&b, "%q = %q\n", t.MiseKey, t.Version)
	}
	return b.String()
}

// MergeMiseTOML merges newly requested tools with any previously managed
// `"key" = "ver"` entries in an existing labrig.toml so incremental runs never
// drop earlier profile selections.
func MergeMiseTOML(existing string, tools []ToolSpec) string {
	type entry struct {
		key string
		ver string
	}
	var merged []entry
	index := make(map[string]int)

	for _, line := range strings.Split(existing, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, `"`) {
			continue
		}
		kEnd := strings.Index(trimmed[1:], `"`)
		if kEnd < 0 {
			continue
		}
		key := trimmed[1 : 1+kEnd]
		rest := strings.TrimSpace(trimmed[2+kEnd:])
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		valPart := strings.TrimSpace(rest[1:])
		if len(valPart) < 2 || valPart[0] != '"' {
			continue
		}
		vEnd := strings.Index(valPart[1:], `"`)
		if vEnd < 0 {
			continue
		}
		ver := valPart[1 : 1+vEnd]
		if key == "" || ver == "" {
			continue
		}
		if _, exists := index[key]; !exists {
			index[key] = len(merged)
			merged = append(merged, entry{key: key, ver: ver})
		}
	}

	for _, t := range tools {
		if idx, exists := index[t.MiseKey]; exists {
			merged[idx].ver = t.Version
		} else {
			index[t.MiseKey] = len(merged)
			merged = append(merged, entry{key: t.MiseKey, ver: t.Version})
		}
	}

	var b strings.Builder
	b.WriteString("# Generated by labrig. Pin overrides in ~/.config/mise/conf.d/zz-local.toml\n")
	b.WriteString("[tools]\n")
	for _, e := range merged {
		fmt.Fprintf(&b, "%q = %q\n", e.key, e.ver)
	}
	return b.String()
}
