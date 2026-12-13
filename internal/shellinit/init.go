package shellinit

import (
	"fmt"
	"strings"

	"github.com/Canepro/labrig"
)

// Render emits shell initialization code for bash, zsh, or pwsh that registers
// short labrig aliases and optionally the embedded kubectl shortcuts.
func Render(shell string, binName string, includeKube bool) (string, error) {
	sh := strings.ToLower(strings.TrimSpace(shell))
	if binName == "" {
		binName = "labrig"
	}

	var b strings.Builder
	switch sh {
	case "bash", "zsh":
		qBin := posixQuote(binName)
		b.WriteString("# labrig shell integration\n")
		fmt.Fprintf(&b, "alias lup='%s up'\n", qBin)
		fmt.Fprintf(&b, "alias lequip='%s equip'\n", qBin)
		fmt.Fprintf(&b, "alias lssh='%s ssh'\n", qBin)
		fmt.Fprintf(&b, "alias lls='%s ls'\n", qBin)
		fmt.Fprintf(&b, "alias ldown='%s down'\n", qBin)
		fmt.Fprintf(&b, "alias lcat='%s catalog'\n", qBin)
		if includeKube {
			b.WriteByte('\n')
			b.WriteString(strings.TrimRight(labrig.BashAliases, "\r\n"))
			b.WriteByte('\n')
		}
		return b.String(), nil

	case "pwsh", "powershell":
		qBin := pwshQuote(binName)
		b.WriteString("# labrig PowerShell integration\n")
		fmt.Fprintf(&b, "function lup    { & %s up @args }\n", qBin)
		fmt.Fprintf(&b, "function lequip { & %s equip @args }\n", qBin)
		fmt.Fprintf(&b, "function lssh   { & %s ssh @args }\n", qBin)
		fmt.Fprintf(&b, "function lls    { & %s ls @args }\n", qBin)
		fmt.Fprintf(&b, "function ldown  { & %s down @args }\n", qBin)
		fmt.Fprintf(&b, "function lcat   { & %s catalog @args }\n", qBin)
		if includeKube {
			b.WriteByte('\n')
			b.WriteString(strings.TrimRight(labrig.PwshAliases, "\r\n"))
			b.WriteByte('\n')
		}
		return b.String(), nil

	default:
		return "", fmt.Errorf("unsupported shell %q (supported: bash, zsh, pwsh)", shell)
	}
}

func posixQuote(s string) string {
	// Inside single-quoted alias bodies, escape single quotes safely.
	return strings.ReplaceAll(s, "'", `'\''`)
}

func pwshQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
