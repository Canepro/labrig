package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Canepro/labrig"
	"github.com/Canepro/labrig/internal/labctl"
	"github.com/Canepro/labrig/internal/profiles"
	"github.com/Canepro/labrig/internal/shellinit"
	"github.com/Canepro/labrig/internal/winsetup"
)

// Build metadata injected at release time via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

var validIDEs = map[string]bool{
	"antigravity": true,
	"code":        true,
	"cursor":      true,
	"windsurf":    true,
	"zed":         true,
}

// App holds injectable runtime dependencies for the CLI.
type App struct {
	Client                 labctl.Client
	Stdout                 io.Writer
	Stderr                 io.Writer
	Getenv                 func(string) string
	Now                    func() time.Time
	Sleep                  func(context.Context, time.Duration) error
	GOOS                   string
	BinName                string
	HomeDir                func() (string, error)
	LookPath               func(string) (string, error)
	LockPath               string
	DestroyConfirmAttempts int
	DestroyConfirmInterval time.Duration
}

// NewApp returns an App wired to the real environment and labctl binary.
func NewApp() *App {
	return &App{
		Client:                 labctl.NewExecClient(os.Getenv("LABRIG_LABCTL_BIN")),
		Stdout:                 os.Stdout,
		Stderr:                 os.Stderr,
		Getenv:                 os.Getenv,
		Now:                    time.Now,
		Sleep:                  contextSleep,
		GOOS:                   runtime.GOOS,
		BinName:                "labrig",
		HomeDir:                os.UserHomeDir,
		LookPath:               exec.LookPath,
		DestroyConfirmAttempts: 5,
		DestroyConfirmInterval: time.Second,
	}
}

func contextSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// csvListFlag collects repeatable comma-separated flag values so CLI flags
// extend environment defaults instead of replacing them.
type csvListFlag struct {
	values []string
}

func (f *csvListFlag) String() string {
	return strings.Join(f.values, ",")
}

func (f *csvListFlag) Set(raw string) error {
	f.values = append(f.values, labctl.ParseCSV(raw)...)
	return nil
}

// Run dispatches the CLI arguments and returns a process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.printRootHelp()
		return 0
	}

	cmd := args[0]
	rest := args[1:]

	var err error
	switch cmd {
	case "-h", "--help", "help":
		a.printRootHelp()
		return 0
	case "version", "--version", "-v":
		fmt.Fprintf(a.Stdout, "labrig %s (commit %s, built %s)\n", Version, Commit, Date)
		return 0
	case "up":
		err = a.cmdUp(ctx, rest)
	case "equip":
		err = a.cmdEquip(ctx, rest)
	case "check":
		err = a.cmdCheck(ctx, rest)
	case "ssh":
		err = a.cmdSSH(ctx, rest)
	case "ls", "list":
		err = a.cmdList(ctx, rest)
	case "down", "rm", "destroy":
		err = a.cmdDown(ctx, rest)
	case "catalog", "cat":
		err = a.cmdCatalog(ctx, rest)
	case "init":
		err = a.cmdInit(rest)
	case "mise-config":
		err = a.cmdMiseConfig(rest)
	case "setup":
		err = a.cmdSetup(rest)
	default:
		fmt.Fprintf(a.Stderr, "labrig: unknown command %q\n\n", cmd)
		a.printRootHelp()
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(a.Stderr, "labrig: %v\n", err)
		return 1
	}
	return 0
}

func (a *App) resolveMaxSlots(flagRaw string, flagSet bool) (int, error) {
	if flagSet {
		trimmed := strings.TrimSpace(flagRaw)
		n, err := strconv.Atoi(trimmed)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid --max-slots %q: must be a non-negative integer (0 disables)", flagRaw)
		}
		return n, nil
	}
	raw := strings.TrimSpace(a.Getenv("LABRIG_MAX_SLOTS"))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid LABRIG_MAX_SLOTS=%q: must be a non-negative integer (0 disables)", raw)
	}
	return n, nil
}

func (a *App) resolveProtectedPrefixes(extra []string) []string {
	var out []string
	seen := make(map[string]bool)
	addAll := func(items []string) {
		for _, item := range items {
			key := strings.ToLower(strings.TrimSpace(item))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, item)
		}
	}
	addAll(labctl.ParseCSV(a.Getenv("LABRIG_PROTECTED_PREFIXES")))
	addAll(extra)
	return out
}

func (a *App) slotLockPath() string {
	if a.LockPath != "" {
		return a.LockPath
	}
	if a.HomeDir != nil {
		if home, err := a.HomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".cache", "labrig", "up.lock")
		}
	}
	return filepath.Join(os.TempDir(), "labrig-up.lock")
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func (a *App) cmdUp(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		nameFlag     = fs.String("name", "", "session title (prefixed with 'lab-' automatically unless already prefixed)")
		withFlag     = fs.String("with", a.Getenv("LABRIG_DEFAULT_WITH"), "comma-separated extra profiles (k8s,dev,iac,ops,full)")
		machineFlag  = fs.String("machine", "", "target machine inside the playground (defaults to first machine)")
		userFlag     = fs.String("user", "", "SSH user inside the playground (defaults to playground default user)")
		openFlag     = fs.Bool("open", false, "open the playground in a browser instead of SSH")
		ideFlag      = fs.String("ide", "", "open the playground in a local IDE (antigravity|code|cursor|windsurf|zed)")
		noEquipFlag  = fs.Bool("no-equip", false, "start the playground without installing tools or aliases")
		noConnFlag   = fs.Bool("no-connect", false, "start and equip without opening SSH, browser, or IDE")
		forceFlag    = fs.Bool("force", false, "install all profile tools even if a binary is already on PATH")
		dryRunFlag   = fs.Bool("dry-run", false, "print the launch and tool plan without calling labctl")
		maxSlotsFlag = fs.String("max-slots", "", "refuse launch when active sessions >= max-slots (0 disables; env LABRIG_MAX_SLOTS)")
		protectFlag  csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.StringVar(nameFlag, "n", "", "shorthand for --name")
	fs.StringVar(machineFlag, "m", "", "shorthand for --machine")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig up [playground] [flags]\n\nStart any iximiuz playground (default: ubuntu-26-04), equip it over SSH, and connect.\nShorthands: ubuntu, ubuntu24, debian, docker, podman, k3s, node, go, py (or any of the 37 catalog slugs).\n\nFlags:\n")
		fs.PrintDefaults()
	}

	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("expected at most one playground name, got %d", fs.NArg())
	}

	maxSlots, err := a.resolveMaxSlots(*maxSlotsFlag, flagWasSet(fs, "max-slots"))
	if err != nil {
		return err
	}

	rawSlug := a.Getenv("LABRIG_DEFAULT_PLAYGROUND")
	if fs.NArg() == 1 {
		rawSlug = fs.Arg(0)
	}
	slug, err := profiles.ResolvePlaygroundSlug(rawSlug)
	if err != nil {
		return err
	}

	ide := strings.ToLower(strings.TrimSpace(*ideFlag))
	if ide != "" && !validIDEs[ide] {
		return fmt.Errorf("unsupported --ide %q (supported: antigravity, code, cursor, windsurf, zed)", ide)
	}
	connectModes := 0
	if *openFlag {
		connectModes++
	}
	if ide != "" {
		connectModes++
	}
	if *noConnFlag {
		connectModes++
	}
	if connectModes > 1 {
		return errors.New("choose at most one of --open, --ide, or --no-connect")
	}

	protected := a.resolveProtectedPrefixes(protectFlag.values)
	title, err := buildSessionTitle(*nameFlag, slug, a.Now())
	if err != nil {
		return err
	}
	if ok, matched := (labctl.Session{Title: title}).IsProtected(protected); ok {
		return fmt.Errorf("session title %q starts with protected prefix %q; choose a different --name", title, matched)
	}

	extraProfiles := append(profiles.AutoProfilesForPlayground(slug), profiles.ParseProfileCSV(*withFlag)...)
	tools, err := profiles.ResolveTools(extraProfiles)
	if err != nil {
		return err
	}

	if *dryRunFlag {
		fmt.Fprintf(a.Stdout, "Dry run:\n")
		fmt.Fprintf(a.Stdout, "  Playground: %s\n", slug)
		fmt.Fprintf(a.Stdout, "  Title:      %s\n", title)
		fmt.Fprintf(a.Stdout, "  Equip:      %v (force=%v, tools=%d)\n", !*noEquipFlag, *forceFlag, len(tools))
		if maxSlots > 0 {
			fmt.Fprintf(a.Stdout, "  Max slots:  %d\n", maxSlots)
		}
		if !*noEquipFlag {
			fmt.Fprintf(a.Stdout, "\n%s", profiles.RenderMiseTOML(tools))
		}
		return nil
	}

	id, err := a.startWithCapacityLock(ctx, slug, title, maxSlots)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Stdout, "Started playground %s (%s)\n", id, title)

	if !*noEquipFlag {
		if err := a.equipRemote(ctx, id, *machineFlag, *userFlag, tools, *forceFlag); err != nil {
			if errors.Is(err, errUnsupportedDistro) {
				return fmt.Errorf("playground %s (%s) is running, but equip does not support this distro by default (set LABRIG_ALLOW_UNSUPPORTED=1 to override).\nConnect with: labrig ssh %s  or destroy with: labrig down %s", id, title, id, id)
			}
			return fmt.Errorf("playground %s (%s) is running, but equip failed: %w\nRetry with: labrig equip %s  or destroy with: labrig down %s", id, title, err, id, id)
		}
	}

	switch {
	case *noConnFlag:
		fmt.Fprintf(a.Stdout, "Ready. Connect with: labrig ssh %s\n", title)
		return nil
	case *openFlag:
		url, err := a.Client.OpenBrowser(ctx, id)
		if err != nil {
			return err
		}
		if url != "" {
			fmt.Fprintln(a.Stdout, url)
		}
		return nil
	case ide != "":
		return a.Client.OpenIDE(ctx, ide, id, *machineFlag)
	default:
		return a.Client.SSHInteractive(ctx, id, *machineFlag, *userFlag)
	}
}

func (a *App) startWithCapacityLock(ctx context.Context, slug, title string, maxSlots int) (string, error) {
	if maxSlots > 0 {
		unlock, err := acquireSlotLock(ctx, a.slotLockPath(), defaultLockTimeout)
		if err != nil {
			return "", err
		}
		defer unlock()

		sessions, err := a.Client.List(ctx, false)
		if err != nil {
			return "", err
		}
		if err := labctl.CheckCapacity(sessions, maxSlots); err != nil {
			return "", err
		}
	}

	fmt.Fprintf(a.Stdout, "Starting %s (%s)...\n", slug, title)
	return a.Client.Start(ctx, labctl.StartOptions{
		Playground: slug,
		Title:      title,
	})
}

func (a *App) cmdEquip(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("equip", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		withFlag    = fs.String("with", a.Getenv("LABRIG_DEFAULT_WITH"), "comma-separated extra profiles (k8s,dev,iac,ops,full)")
		machineFlag = fs.String("machine", "", "target machine inside the playground (defaults to first machine)")
		userFlag    = fs.String("user", "", "SSH user inside the playground")
		forceFlag   = fs.Bool("force", false, "install all profile tools even if a binary is already on PATH")
		dryRunFlag  = fs.Bool("dry-run", false, "print the equip plan without running SSH")
		protectFlag csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.StringVar(machineFlag, "m", "", "shorthand for --machine")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig equip [session] [flags]\n\nInstall your mise tools and kubectl aliases into an already-running playground over labctl ssh.\n\nFlags:\n")
		fs.PrintDefaults()
	}

	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("expected at most one session name or ID, got %d", fs.NArg())
	}

	sessions, err := a.Client.List(ctx, false)
	if err != nil {
		return err
	}
	protected := a.resolveProtectedPrefixes(protectFlag.values)
	query := ""
	if fs.NArg() == 1 {
		query = fs.Arg(0)
	}
	session, err := labctl.ResolveSession(sessions, query, protected, true)
	if err != nil {
		return err
	}
	if ok, matched := session.IsProtected(protected); ok {
		return fmt.Errorf("refusing to equip protected session %q (%s) matching prefix %q", session.Title, session.ID, matched)
	}

	extraProfiles := append(profiles.AutoProfilesForPlayground(session.Playground.Name), profiles.ParseProfileCSV(*withFlag)...)
	tools, err := profiles.ResolveTools(extraProfiles)
	if err != nil {
		return err
	}

	if *dryRunFlag {
		fmt.Fprintf(a.Stdout, "Dry run equip:\n  Session:    %s (%s)\n  Playground: %s\n  Tools:      %d (force=%v)\n\n%s",
			session.DisplayName(), session.ID, session.Playground.Name, len(tools), *forceFlag, profiles.RenderMiseTOML(tools))
		return nil
	}

	fmt.Fprintf(a.Stdout, "Equipping %s (%s)...\n", session.DisplayName(), session.ID)
	return a.equipRemote(ctx, session.ID, *machineFlag, *userFlag, tools, *forceFlag)
}

func (a *App) cmdCheck(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		withFlag    = fs.String("with", a.Getenv("LABRIG_DEFAULT_WITH"), "comma-separated extra profiles to check (k8s,dev,iac,ops,full)")
		allFlag     = fs.Bool("all", false, "check all built-in profiles (equivalent to --with full)")
		machineFlag = fs.String("machine", "", "target machine inside the playground (defaults to first machine)")
		userFlag    = fs.String("user", "", "SSH user inside the playground")
		protectFlag csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.BoolVar(allFlag, "a", false, "shorthand for --all")
	fs.StringVar(machineFlag, "m", "", "shorthand for --machine")
	fs.StringVar(userFlag, "u", "", "shorthand for --user")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig check [session] [flags]\n\nInspect which labrig tools, mise config, and shell aliases are installed inside a running playground (read-only).\n\nFlags:\n")
		fs.PrintDefaults()
	}

	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("expected at most one session name or ID, got %d", fs.NArg())
	}

	sessions, err := a.Client.List(ctx, false)
	if err != nil {
		return err
	}
	protected := a.resolveProtectedPrefixes(protectFlag.values)
	query := ""
	if fs.NArg() == 1 {
		query = fs.Arg(0)
	}
	session, err := labctl.ResolveSession(sessions, query, protected, true)
	if err != nil {
		return err
	}

	extraProfiles := profiles.AutoProfilesForPlayground(session.Playground.Name)
	if *allFlag {
		extraProfiles = append(extraProfiles, "full")
	}
	extraProfiles = append(extraProfiles, profiles.ParseProfileCSV(*withFlag)...)
	tools, err := profiles.ResolveTools(extraProfiles)
	if err != nil {
		return err
	}

	payload := BuildCheckScript(tools)
	var outBuf bytes.Buffer
	if err := a.Client.SSHRun(ctx, session.ID, *machineFlag, *userFlag, strings.NewReader(payload), &outBuf, a.Stderr, "sh", "-s"); err != nil {
		return err
	}

	return renderCheckReport(a.Stdout, session, tools, outBuf.String())
}

// BuildCheckScript emits a read-only POSIX sh probe that reports mise, config,
// aliases, and per-tool availability on stdout in pipe-delimited lines.
func BuildCheckScript(tools []profiles.ToolSpec) string {
	var specBuf strings.Builder
	for _, t := range tools {
		fmt.Fprintf(&specBuf, "%s|%s\n", t.Binary, t.Profile)
	}
	specsB64 := base64.StdEncoding.EncodeToString([]byte(specBuf.String()))

	var b strings.Builder
	b.WriteString("set -eu\n")
	b.WriteString("if ! command -v base64 >/dev/null 2>&1; then\n")
	b.WriteString("  printf '[labrig] ERROR: base64 is required on the target playground to run labrig check.\\n' >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("norm_path() {\n")
	b.WriteString("  _p=\"$1\"\n")
	b.WriteString("  while :; do\n")
	b.WriteString("    case \"$_p\" in\n")
	b.WriteString("      *//*) _p=\"${_p%%//*}/${_p#*//}\" ;;\n")
	b.WriteString("      *) break ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("  done\n")
	b.WriteString("  while [ \"${#_p}\" -gt 1 ]; do\n")
	b.WriteString("    case \"$_p\" in\n")
	b.WriteString("      */) _p=\"${_p%/}\" ;;\n")
	b.WriteString("      *) break ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("  done\n")
	b.WriteString("  printf '%s' \"$_p\"\n")
	b.WriteString("}\n")
	b.WriteString("mise_data=\"$(norm_path \"${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}\")\"\n")
	b.WriteString("data_shims=\"$(norm_path \"$mise_data/shims\")\"\n")
	b.WriteString("default_mise=\"$(norm_path \"$HOME/.local/share/mise\")\"\n")
	b.WriteString("default_shims=\"$(norm_path \"$default_mise/shims\")\"\n")
	b.WriteString("custom_shims=\"\"\n")
	b.WriteString("if [ -n \"${MISE_SHIMS_DIR:-}\" ]; then\n")
	b.WriteString("  custom_shims=\"$(norm_path \"$MISE_SHIMS_DIR\")\"\n")
	b.WriteString("fi\n")
	b.WriteString("clean_path=\"\"\n")
	b.WriteString("old_ifs=\"$IFS\"\n")
	b.WriteString("IFS=':'\n")
	b.WriteString("set -f\n")
	b.WriteString("for _d in \"$HOME/.local/bin\" $PATH; do\n")
	b.WriteString("  [ -z \"$_d\" ] && continue\n")
	b.WriteString("  _nd=\"$(norm_path \"$_d\")\"\n")
	b.WriteString("  case \"$_nd\" in\n")
	b.WriteString("    \"$data_shims\"|\"$default_shims\") continue ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("  if [ -n \"$custom_shims\" ] && [ \"$_nd\" = \"$custom_shims\" ]; then\n")
	b.WriteString("    continue\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ -z \"$clean_path\" ]; then\n")
	b.WriteString("    clean_path=\"$_nd\"\n")
	b.WriteString("  else\n")
	b.WriteString("    clean_path=\"$clean_path:$_nd\"\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	b.WriteString("set +f\n")
	b.WriteString("IFS=\"$old_ifs\"\n")
	b.WriteString("mise_bin=\"$(PATH=\"$clean_path\" command -v mise 2>/dev/null || true)\"\n")
	b.WriteString("case \"$mise_bin\" in\n")
	b.WriteString("  */*) [ -x \"$mise_bin\" ] || mise_bin=\"\" ;;\n")
	b.WriteString("  *) mise_bin=\"\" ;;\n")
	b.WriteString("esac\n")
	b.WriteString("printf 'META|mise|%s\\n' \"${mise_bin:-missing}\"\n")
	b.WriteString("cfg_home=\"$(norm_path \"${XDG_CONFIG_HOME:-$HOME/.config}\")\"\n")
	b.WriteString("mise_cfg=\"$(norm_path \"${MISE_CONFIG_DIR:-$cfg_home/mise}\")\"\n")
	b.WriteString("conf_file=\"$mise_cfg/conf.d/labrig.toml\"\n")
	b.WriteString("if [ -f \"$conf_file\" ]; then printf 'META|conf|present|%s\\n' \"$conf_file\"; else printf 'META|conf|missing|%s\\n' \"$conf_file\"; fi\n")
	b.WriteString("alias_file=\"$cfg_home/labrig/kube_aliases.sh\"\n")
	b.WriteString("if [ -f \"$alias_file\" ]; then printf 'META|aliases|present|%s\\n' \"$alias_file\"; else printf 'META|aliases|missing|%s\\n' \"$alias_file\"; fi\n")
	fmt.Fprintf(&b, "_specs=\"$(printf '%%s' '%s' | base64 -d)\" || exit 1\n", specsB64)
	b.WriteString("printf '%s\\n' \"$_specs\" | while IFS='|' read -r bin prof; do\n")
	b.WriteString("  [ -z \"$bin\" ] && continue\n")
	b.WriteString("  resolved=\"$(PATH=\"$clean_path\" command -v \"$bin\" 2>/dev/null || true)\"\n")
	b.WriteString("  case \"$resolved\" in\n")
	b.WriteString("    */*)\n")
	b.WriteString("      resolved=\"$(norm_path \"$resolved\")\"\n")
	b.WriteString("      [ -x \"$resolved\" ] || resolved=\"\"\n")
	b.WriteString("      ;;\n")
	b.WriteString("    *) resolved=\"\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("  if [ -z \"$resolved\" ] && [ -n \"$mise_bin\" ]; then\n")
	b.WriteString("    actual=\"$(\"$mise_bin\" which \"$bin\" 2>/dev/null | head -n 1 || true)\"\n")
	b.WriteString("    case \"$actual\" in\n")
	b.WriteString("      */*) actual=\"$(norm_path \"$actual\")\" ;;\n")
	b.WriteString("      *) actual=\"\" ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("    case \"$actual\" in\n")
	b.WriteString("      \"$data_shims\"/*|\"$default_shims\"/*) actual=\"\" ;;\n")
	b.WriteString("      */*)\n")
	b.WriteString("        if [ -n \"$custom_shims\" ]; then\n")
	b.WriteString("          case \"$actual\" in \"$custom_shims\"/*) actual=\"\" ;; esac\n")
	b.WriteString("        fi\n")
	b.WriteString("        [ -n \"$actual\" ] && [ -x \"$actual\" ] || actual=\"\"\n")
	b.WriteString("        ;;\n")
	b.WriteString("      *) actual=\"\" ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("    resolved=\"$actual\"\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ -z \"$resolved\" ]; then\n")
	b.WriteString("    printf 'TOOL|%s|%s|missing|-|-\\n' \"$bin\" \"$prof\"\n")
	b.WriteString("  else\n")
	b.WriteString("    case \"$resolved\" in\n")
	b.WriteString("      \"$mise_data\"/*|\"$default_mise\"/*) src=mise ;;\n")
	b.WriteString("      *) src=system ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("    printf 'TOOL|%s|%s|installed|%s|%s\\n' \"$bin\" \"$prof\" \"$src\" \"$resolved\"\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	return b.String()
}

func renderCheckReport(w io.Writer, session labctl.Session, expected []profiles.ToolSpec, raw string) error {
	type toolRow struct {
		name, profile, status, source, path string
	}
	expectedByBin := make(map[string]profiles.ToolSpec, len(expected))
	for _, spec := range expected {
		expectedByBin[spec.Binary] = spec
	}

	var (
		miseVal, confState, confPath, aliasState, aliasPath string
		installed                                           int
	)
	results := make(map[string]toolRow, len(expected))
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "META|") {
			parts := strings.Split(line, "|")
			if len(parts) < 3 {
				return fmt.Errorf("malformed check metadata line: %q", line)
			}
			switch parts[1] {
			case "mise":
				if len(parts) != 3 {
					return fmt.Errorf("malformed check metadata line: %q", line)
				}
				miseVal = parts[2]
			case "conf":
				if len(parts) != 4 {
					return fmt.Errorf("malformed check metadata line: %q", line)
				}
				confState = parts[2]
				confPath = parts[3]
			case "aliases":
				if len(parts) != 4 {
					return fmt.Errorf("malformed check metadata line: %q", line)
				}
				aliasState = parts[2]
				aliasPath = parts[3]
			}
			continue
		}
		if !strings.HasPrefix(line, "TOOL|") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) != 6 {
			return fmt.Errorf("malformed check tool line: %q", line)
		}
		r := toolRow{
			name:    parts[1],
			profile: parts[2],
			status:  parts[3],
			source:  parts[4],
			path:    parts[5],
		}
		spec, ok := expectedByBin[r.name]
		if !ok {
			return fmt.Errorf("unexpected tool in check output: %q", r.name)
		}
		if _, dup := results[r.name]; dup {
			return fmt.Errorf("duplicate tool record in check output: %q", r.name)
		}
		if r.profile != spec.Profile {
			return fmt.Errorf("mismatched profile for %s in check output: got %q, want %q", r.name, r.profile, spec.Profile)
		}
		switch r.status {
		case "installed":
			if (r.source != "system" && r.source != "mise") || r.path == "" || r.path == "-" {
				return fmt.Errorf("invalid installed tool record for %s: %q", r.name, line)
			}
			installed++
		case "missing":
			if r.source != "-" || r.path != "-" {
				return fmt.Errorf("invalid missing tool record for %s: %q", r.name, line)
			}
		default:
			return fmt.Errorf("invalid check status for %s: %q", r.name, r.status)
		}
		results[r.name] = r
	}

	var missingResults []string
	for _, spec := range expected {
		if _, ok := results[spec.Binary]; !ok {
			missingResults = append(missingResults, spec.Binary)
		}
	}
	if len(missingResults) > 0 {
		return fmt.Errorf("incomplete check output: missing results for %s", strings.Join(missingResults, ", "))
	}

	short := session.ID
	if len(short) > 10 {
		short = short[:10]
	}
	fmt.Fprintf(w, "Playground: %s (%s, %s)\n", session.DisplayName(), short, session.Playground.Name)
	if miseVal != "" {
		fmt.Fprintf(w, "mise:       %s\n", miseVal)
	}
	if confPath != "" {
		fmt.Fprintf(w, "Config:     %s (%s)\n", confPath, confState)
	}
	if aliasPath != "" {
		fmt.Fprintf(w, "Aliases:    %s (%s)\n", aliasPath, aliasState)
	}
	fmt.Fprintln(w)

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TOOL\tPROFILE\tSTATUS\tSOURCE\tPATH")
	for _, spec := range expected {
		r := results[spec.Binary]
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.name, r.profile, r.status, r.source, r.path)
	}
	_ = tw.Flush()

	missing := len(expected) - installed
	if missing == 0 {
		fmt.Fprintf(w, "\nSummary: %d/%d tools installed.\n", installed, len(expected))
	} else {
		fmt.Fprintf(w, "\nSummary: %d/%d tools installed (%d missing).\n", installed, len(expected), missing)
	}
	return nil
}

var errUnsupportedDistro = errors.New("unsupported playground distro")

func (a *App) equipRemote(ctx context.Context, id, machine, user string, tools []profiles.ToolSpec, force bool) error {
	payload := BuildEquipScript(tools, force, a.Getenv("LABRIG_ALLOW_UNSUPPORTED") == "1")
	var stderrCopy bytes.Buffer
	err := a.Client.SSHRun(ctx, id, machine, user, strings.NewReader(payload), a.Stdout, io.MultiWriter(a.Stderr, &stderrCopy), "sh", "-s")
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 && strings.Contains(stderrCopy.String(), "[labrig] Unsupported distro detected:") {
			return fmt.Errorf("%w: %v", errUnsupportedDistro, err)
		}
	}
	return err
}

// BuildEquipScript wraps the canonical embedded bootstrap.sh inside a minimal
// POSIX sh preamble so Alpine/NixOS diagnostics run even when bash is absent,
// and passes all data as pure base64 on stdin so zero user data crosses the
// remote SSH argv boundary.
func BuildEquipScript(tools []profiles.ToolSpec, force bool, allowUnsupported bool) string {
	specsB64 := base64.StdEncoding.EncodeToString([]byte(profiles.FormatToolSpecs(tools)))
	aliasesB64 := base64.StdEncoding.EncodeToString([]byte(labrig.BashAliases))
	bootstrapB64 := base64.StdEncoding.EncodeToString([]byte(labrig.BootstrapScript))
	forceVal := "0"
	if force {
		forceVal = "1"
	}
	allowVal := "0"
	if allowUnsupported {
		allowVal = "1"
	}
	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "export LABRIG_ALLOW_UNSUPPORTED='%s'\n", allowVal)
	b.WriteString("if [ \"${LABRIG_ALLOW_UNSUPPORTED:-0}\" != \"1\" ]; then\n")
	b.WriteString("  if [ -f /etc/alpine-release ]; then\n")
	b.WriteString("    printf '[labrig] Unsupported distro detected: Alpine Linux (musl libc).\\n' >&2\n")
	b.WriteString("    printf '[labrig] Prebuilt mise tool binaries target glibc Linux. Use apk inside Alpine or set LABRIG_ALLOW_UNSUPPORTED=1.\\n' >&2\n")
	b.WriteString("    exit 2\n")
	b.WriteString("  fi\n")
	b.WriteString("  if [ -f /etc/NIXOS ]; then\n")
	b.WriteString("    printf '[labrig] Unsupported distro detected: NixOS.\\n' >&2\n")
	b.WriteString("    printf '[labrig] Use nix-shell / nix profile on NixOS or set LABRIG_ALLOW_UNSUPPORTED=1.\\n' >&2\n")
	b.WriteString("    exit 2\n")
	b.WriteString("  fi\n")
	b.WriteString("fi\n")
	b.WriteString("if ! command -v bash >/dev/null 2>&1; then\n")
	b.WriteString("  printf '[labrig] ERROR: bash is required on the target playground to run labrig bootstrap.\\n' >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("if ! command -v base64 >/dev/null 2>&1; then\n")
	b.WriteString("  printf '[labrig] ERROR: base64 is required on the target playground to run labrig bootstrap.\\n' >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	fmt.Fprintf(&b, "export LABRIG_FORCE='%s'\n", forceVal)
	fmt.Fprintf(&b, "export LABRIG_TOOL_SPECS_B64='%s'\n", specsB64)
	fmt.Fprintf(&b, "export LABRIG_ALIASES_B64='%s'\n", aliasesB64)
	fmt.Fprintf(&b, "_labrig_boot=\"$(printf '%%s' '%s' | base64 -d)\" || exit 1\n", bootstrapB64)
	b.WriteString("if [ -z \"$_labrig_boot\" ]; then\n")
	b.WriteString("  printf '[labrig] ERROR: decoded labrig bootstrap script is empty.\\n' >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("printf '%s\\n' \"$_labrig_boot\" | bash -s\n")
	return b.String()
}

func (a *App) cmdSSH(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ssh", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		machineFlag = fs.String("machine", "", "target machine inside the playground")
		userFlag    = fs.String("user", "", "SSH user inside the playground")
		protectFlag csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.StringVar(machineFlag, "m", "", "shorthand for --machine")
	fs.StringVar(userFlag, "u", "", "shorthand for --user")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig ssh [session] [flags]\n\nConnect over SSH to a running playground by short name or ID.\n\nFlags:\n")
		fs.PrintDefaults()
	}

	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("expected at most one session name or ID, got %d", fs.NArg())
	}

	sessions, err := a.Client.List(ctx, false)
	if err != nil {
		return err
	}
	query := ""
	if fs.NArg() == 1 {
		query = fs.Arg(0)
	}
	session, err := labctl.ResolveSession(sessions, query, a.resolveProtectedPrefixes(protectFlag.values), true)
	if err != nil {
		return err
	}
	return a.Client.SSHInteractive(ctx, session.ID, *machineFlag, *userFlag)
}

func (a *App) cmdList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		allFlag      = fs.Bool("all", false, "include stopped and recently terminated playgrounds")
		jsonFlag     = fs.Bool("json", false, "print machine-readable JSON")
		maxSlotsFlag = fs.String("max-slots", "", "display slot usage against max-slots (0 disables; env LABRIG_MAX_SLOTS)")
		protectFlag  csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.BoolVar(allFlag, "a", false, "shorthand for --all")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig ls [flags]\n\nList iximiuz playground sessions and active slot usage.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	maxSlots, err := a.resolveMaxSlots(*maxSlotsFlag, flagWasSet(fs, "max-slots"))
	if err != nil {
		return err
	}

	sessions, err := a.Client.List(ctx, *allFlag)
	if err != nil {
		return err
	}
	protected := a.resolveProtectedPrefixes(protectFlag.values)

	if *jsonFlag {
		type item struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			Playground string `json:"playground"`
			State      string `json:"state"`
			Active     bool   `json:"active"`
			Protected  bool   `json:"protected"`
			ExpiresIn  string `json:"expiresIn"`
			PageURL    string `json:"pageUrl"`
		}
		out := make([]item, 0, len(sessions))
		for _, s := range sessions {
			isProt, _ := s.IsProtected(protected)
			out = append(out, item{
				ID:         s.ID,
				Title:      s.Title,
				Playground: s.Playground.Name,
				State:      s.State(),
				Active:     s.IsActive(),
				Protected:  isProt,
				ExpiresIn:  s.ExpiresInDuration(),
				PageURL:    s.PageURL,
			})
		}
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	activeCount := len(labctl.NonTerminalSessions(sessions))
	if len(sessions) == 0 {
		if maxSlots > 0 {
			fmt.Fprintf(a.Stdout, "No active playgrounds (0/%d slots used).\n", maxSlots)
		} else {
			fmt.Fprintln(a.Stdout, "No active playgrounds.")
		}
		return nil
	}

	tw := tabwriter.NewWriter(a.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTITLE\tPLAYGROUND\tSTATE\tEXPIRES\tROLE")
	for _, s := range sessions {
		short := s.ID
		if len(short) > 10 {
			short = short[:10]
		}
		title := s.Title
		if title == "" {
			title = "-"
		}
		role := "session"
		if isProt, _ := s.IsProtected(protected); isProt {
			role = "protected"
		} else if strings.HasPrefix(strings.ToLower(s.Title), "lab-") {
			role = "lab"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", short, title, s.Playground.Name, s.State(), s.ExpiresInDuration(), role)
	}
	_ = tw.Flush()

	if maxSlots > 0 {
		fmt.Fprintf(a.Stdout, "\nActive slots: %d/%d\n", activeCount, maxSlots)
	}
	return nil
}

func (a *App) cmdDown(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var (
		idFlag      = fs.String("id", "", "destroy by exact ID or unique ID prefix (never matches titles)")
		protectFlag csvListFlag
	)
	fs.Var(&protectFlag, "protect-prefix", "additional comma-separated protected title prefixes (combines with LABRIG_PROTECTED_PREFIXES; repeatable)")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig down <session> [flags]\n       labrig down --id <id-prefix> [flags]\n\nDestroy a playground session and confirm its removal. Protected prefixes are never destroyed.\n\nFlags:\n")
		fs.PrintDefaults()
	}

	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	useID := flagWasSet(fs, "id")
	if useID && fs.NArg() > 0 {
		return errors.New("pass either a session name or --id, not both")
	}
	if !useID && fs.NArg() != 1 {
		return errors.New("specify the exact session name or full ID to destroy (or use --id <prefix>; run 'labrig ls' to list active sessions)")
	}

	sessions, err := a.Client.List(ctx, false)
	if err != nil {
		return err
	}
	protected := a.resolveProtectedPrefixes(protectFlag.values)
	var session labctl.Session
	if useID {
		session, err = labctl.ResolveDestroyByID(sessions, *idFlag)
	} else {
		session, err = labctl.ResolveDestroyTarget(sessions, fs.Arg(0))
	}
	if err != nil {
		return err
	}
	if ok, matched := session.IsProtected(protected); ok {
		return fmt.Errorf("refusing to destroy protected session %q (%s): matches protected prefix %q", session.Title, session.ID, matched)
	}

	if err := a.Client.Destroy(ctx, session.ID); err != nil {
		return err
	}

	if err := a.confirmDestroyed(ctx, session); err != nil {
		return err
	}

	fmt.Fprintf(a.Stdout, "Destroyed %s (%s).\n", session.DisplayName(), session.ID)
	return nil
}

// confirmDestroyed polls the active listing with bounded retries and requires the
// destroyed session ID to either disappear from List(false) or reach a known
// terminal state. Transitional or unknown states (e.g. STOPPING, UNKNOWN) are not
// treated as confirmed removal.
func (a *App) confirmDestroyed(ctx context.Context, session labctl.Session) error {
	attempts := a.DestroyConfirmAttempts
	if attempts <= 0 {
		attempts = 1
	}
	interval := a.DestroyConfirmInterval
	sleepFn := a.Sleep
	if sleepFn == nil {
		sleepFn = contextSleep
	}

	var lastState string
	for attempt := 0; attempt < attempts; attempt++ {
		after, err := a.Client.List(ctx, false)
		if err != nil {
			return fmt.Errorf("destroy sent for %s, but confirmation check failed: %w", session.ID, err)
		}
		found := false
		for _, s := range after {
			if s.ID == session.ID {
				if s.IsTerminal() {
					return nil
				}
				found = true
				lastState = s.State()
				break
			}
		}
		if !found {
			return nil
		}
		if attempt+1 < attempts {
			if err := sleepFn(ctx, interval); err != nil {
				return fmt.Errorf("destroy sent for %s, but confirmation wait interrupted: %w", session.ID, err)
			}
		}
	}
	return fmt.Errorf("destroy not confirmed: %s (%s) is still listed as %s", session.DisplayName(), session.ID, lastState)
}

func (a *App) cmdCatalog(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("catalog", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	filterFlag := fs.String("filter", "", "optional filter: my-custom, recent, popular, community")
	fs.StringVar(filterFlag, "f", "", "shorthand for --filter")
	if err := fs.Parse(args); err != nil {
		return err
	}
	names, err := a.Client.Catalog(ctx, *filterFlag)
	if err != nil {
		return err
	}
	for _, n := range names {
		fmt.Fprintln(a.Stdout, n)
	}
	return nil
}

func (a *App) cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	noKube := fs.Bool("no-kube", false, "emit only labrig shortcuts without kubectl aliases")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig init <bash|zsh|pwsh> [flags]\n\nPrint shell aliases for eval or Invoke-Expression.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	reordered, err := reorderFlagsForSet(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("specify a shell: labrig init bash | zsh | pwsh")
	}
	out, err := shellinit.Render(fs.Arg(0), a.BinName, !*noKube)
	if err != nil {
		return err
	}
	_, err = io.WriteString(a.Stdout, out)
	return err
}

func (a *App) cmdMiseConfig(args []string) error {
	fs := flag.NewFlagSet("mise-config", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	withFlag := fs.String("with", a.Getenv("LABRIG_DEFAULT_WITH"), "comma-separated extra profiles (k8s,dev,iac,ops,full)")
	pgFlag := fs.String("playground", "", "optional playground slug to include auto-detected profiles (e.g. k3s)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var extra []string
	if strings.TrimSpace(*pgFlag) != "" {
		slug, err := profiles.ResolvePlaygroundSlug(*pgFlag)
		if err != nil {
			return err
		}
		extra = append(extra, profiles.AutoProfilesForPlayground(slug)...)
	}
	extra = append(extra, profiles.ParseProfileCSV(*withFlag)...)
	tools, err := profiles.ResolveTools(extra)
	if err != nil {
		return err
	}
	_, err = io.WriteString(a.Stdout, profiles.RenderMiseTOML(tools))
	return err
}

func (a *App) cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	withFlag := fs.String("with", a.Getenv("LABRIG_DEFAULT_WITH"), "comma-separated extra profiles (k8s,dev,iac,ops,full)")
	applyFlag := fs.Bool("apply", false, "write ~/.config/mise/conf.d/labrig.toml (and update User PATH safely on Windows)")
	fs.Usage = func() {
		fmt.Fprintf(a.Stderr, "Usage: labrig setup [flags]\n\nPrint or apply a no-admin local workstation setup (mise config + safe Windows User PATH).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	home, err := a.HomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	_, miseErr := a.LookPath("mise")
	_, scoopErr := a.LookPath("scoop")
	plan, err := winsetup.BuildPlan(winsetup.PlanOptions{
		HomeDir:       home,
		XDGConfigHome: a.Getenv("XDG_CONFIG_HOME"),
		LocalAppData:  a.Getenv("LOCALAPPDATA"),
		MiseDataDir:   a.Getenv("MISE_DATA_DIR"),
		HasMise:       miseErr == nil,
		HasScoop:      scoopErr == nil,
		ExtraProfiles: profiles.ParseProfileCSV(*withFlag),
	})
	if err != nil {
		return err
	}

	if a.GOOS == "windows" {
		fmt.Fprint(a.Stdout, winsetup.FormatPlan(plan))
	} else {
		fmt.Fprintf(a.Stdout, "Local user-space setup (%s)\n", a.GOOS)
		fmt.Fprintf(a.Stdout, "  mise config: %s\n", plan.MiseConfigPath)
		fmt.Fprintf(a.Stdout, "  mise found:  %v\n", plan.HasMise)
		fmt.Fprintf(a.Stdout, "  Tools:       %d\n\n", len(plan.Tools))
		if !plan.HasMise {
			fmt.Fprintln(a.Stdout, "Install mise (no sudo): curl -fsSL https://mise.run | sh")
		}
		fmt.Fprintln(a.Stdout, "Shell integration (~/.zshrc or ~/.bashrc):")
		fmt.Fprintln(a.Stdout, `  eval "$(labrig init zsh)"`)
	}

	if !*applyFlag {
		fmt.Fprintln(a.Stdout, "\nRe-run with --apply to write the mise config (and safely update User PATH on Windows).")
		return nil
	}

	confDir := filepath.Dir(plan.MiseConfigPath)
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		return fmt.Errorf("create mise conf.d directory: %w", err)
	}
	var existingBytes []byte
	if b, readErr := os.ReadFile(plan.MiseConfigPath); readErr == nil {
		existingBytes = b
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("read existing %s: %w", plan.MiseConfigPath, readErr)
	}
	mergedTOML := profiles.MergeMiseTOML(string(existingBytes), plan.Tools)
	if err := writeFileAtomic(plan.MiseConfigPath, []byte(mergedTOML)); err != nil {
		return fmt.Errorf("write %s: %w", plan.MiseConfigPath, err)
	}
	fmt.Fprintf(a.Stdout, "\nWrote %s\n", plan.MiseConfigPath)

	if a.GOOS == "windows" {
		if err := os.MkdirAll(plan.ToolsRoot, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", plan.ToolsRoot, err)
		}
		added, err := winsetup.ApplyUserPath(plan.RecommendedPaths)
		if err != nil {
			return err
		}
		if len(added) > 0 {
			fmt.Fprintf(a.Stdout, "Added to Windows User PATH: %s\n", strings.Join(added, "; "))
		} else {
			fmt.Fprintln(a.Stdout, "Windows User PATH already up to date.")
		}
	}
	return nil
}

func (a *App) printRootHelp() {
	var b bytes.Buffer
	b.WriteString("labrig - Launch and equip iximiuz playgrounds and no-admin dev setups.\n\n")
	b.WriteString("Usage:\n  labrig <command> [arguments] [flags]\n\n")
	b.WriteString("Commands:\n")
	b.WriteString("  up [playground]    Start any iximiuz playground, auto-equip tools + aliases, and connect\n")
	b.WriteString("  equip [session]    Install tools + aliases into an already-running playground\n")
	b.WriteString("  check [session]    Inspect installed tools, mise config, and aliases in a playground\n")
	b.WriteString("  ssh [session]      SSH into a running playground by short name or ID\n")
	b.WriteString("  ls                 List active playgrounds and slot usage\n")
	b.WriteString("  down <session>     Destroy a playground and confirm removal (guards protected prefixes)\n")
	b.WriteString("  catalog            List available iximiuz playgrounds\n")
	b.WriteString("  init <shell>       Emit shell shortcuts + kubectl aliases (bash, zsh, pwsh)\n")
	b.WriteString("  mise-config        Print the generated mise.toml for selected profiles\n")
	b.WriteString("  setup              Print or apply no-admin local workstation setup (Windows/Mac/Linux)\n")
	b.WriteString("  version            Print version information\n\n")
	b.WriteString("Environment variables:\n")
	b.WriteString("  LABRIG_MAX_SLOTS           Optional active slot limit (e.g. 5)\n")
	b.WriteString("  LABRIG_PROTECTED_PREFIXES  Comma-separated title prefixes labrig down/equip will never touch\n")
	b.WriteString("  LABRIG_DEFAULT_WITH        Default extra profiles (e.g. k8s,dev)\n")
	b.WriteString("  LABRIG_DEFAULT_PLAYGROUND  Default playground slug for 'labrig up' (default: ubuntu-26-04)\n")
	_, _ = a.Stdout.Write(b.Bytes())
}

// writeFileAtomic writes via temp file + rename, preserving the existing file's
// permission mode when replacing an existing file and keeping os.CreateTemp's
// restrictive 0600 permissions for newly created files.
func writeFileAtomic(path string, data []byte) error {
	var existingPerm os.FileMode
	hasExisting := false
	if info, err := os.Stat(path); err == nil {
		existingPerm = info.Mode().Perm()
		hasExisting = true
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".labrig-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if hasExisting {
		if err := tmp.Chmod(existingPerm); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func buildSessionTitle(nameFlag, slug string, now time.Time) (string, error) {
	trimmed := strings.TrimSpace(nameFlag)
	if trimmed != "" {
		if strings.ContainsAny(trimmed, " \t\r\n") {
			return "", fmt.Errorf("invalid --name %q: spaces and control characters are not allowed", nameFlag)
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "lab-") {
			return trimmed, nil
		}
		return "lab-" + trimmed, nil
	}
	return fmt.Sprintf("lab-%s-%s", slug, now.UTC().Format("1504")), nil
}

type boolFlag interface {
	IsBoolFlag() bool
}

// reorderFlagsForSet moves flags (and their values) ahead of positional
// arguments using the FlagSet's registered definitions so both single-dash
// (-flag) and double-dash (--flag) forms stay paired with their values.
// Trailing value-taking flags missing their value fail immediately rather than
// consuming an earlier positional argument, and a `--` terminator separates
// collected flags from all literal positionals.
func reorderFlagsForSet(fs *flag.FlagSet, args []string) ([]string, error) {
	valueFlags := make(map[string]bool)
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			return
		}
		valueFlags[f.Name] = true
	})

	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			trimmed := strings.TrimLeft(arg, "-")
			dashCount := len(arg) - len(trimmed)
			name := trimmed
			hasEq := false
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
				hasEq = true
			}
			if dashCount > 2 || name == "" {
				return nil, fmt.Errorf("bad flag syntax: %s", arg)
			}
			if !hasEq && valueFlags[name] {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag needs an argument: %s", arg)
				}
				flags = append(flags, arg, args[i+1])
				i++
				continue
			}
			flags = append(flags, arg)
			continue
		}
		positionals = append(positionals, arg)
	}
	if len(positionals) > 0 {
		out := make([]string, 0, len(flags)+1+len(positionals))
		out = append(out, flags...)
		out = append(out, "--")
		out = append(out, positionals...)
		return out, nil
	}
	return flags, nil
}
