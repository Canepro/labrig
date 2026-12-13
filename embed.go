package labrig

import _ "embed"

// Embedded canonical assets so the compiled binary and raw repository files
// share one source of truth with zero drift.

//go:embed bootstrap.sh
var BootstrapScript string

//go:embed aliases/bash.sh
var BashAliases string

//go:embed aliases/pwsh.ps1
var PwshAliases string
