# labrig

Single-binary Go CLI for launching and equipping [iximiuz Labs](https://labs.iximiuz.com/) playgrounds and non-admin development setups across macOS, Linux, and Windows.

`labrig` wraps `labctl` with short session commands, slot and prefix guardrails, and user-space tool setup powered by [mise](https://mise.jdx.dev/). It has zero external Go dependencies and embeds its bootstrap script and shell aliases directly in the binary.

## What it does

- **Works with any iximiuz playground**: launch `ubuntu`, `docker`, `podman`, `k3s`, `nodejs`, `golang`, `python`, `fedora`, or any of the official catalog slugs with `labrig up <playground>`.
- **Smart auto-equip over SSH**: installs `mise` and your selected tools in user space (no `sudo`) and skips binaries already present on `PATH`.
- **Equip already-running browser VMs**: run `labrig equip` from your laptop, or paste the one-line `bootstrap.sh` command inside a stock playground terminal.
- **Short shell shortcuts everywhere**: one line in `~/.zshrc`, `~/.bashrc`, or your PowerShell `$PROFILE` adds `lup`, `lequip`, `lssh`, `lls`, `ldown`, `lcat`, and `kubectl` shortcuts.
- **Slot and owner guardrails**: set `LABRIG_MAX_SLOTS` and `LABRIG_PROTECTED_PREFIXES` so interactive labs never crowd out or delete automated sessions.
- **No-admin Windows support**: drop the static `labrig.exe` binary into `~\Tools` and run `labrig setup` for user-space `mise` config and safe User `PATH` updates (never copies Machine `PATH`).

## Install

Requires Go 1.24+ (or download a prebuilt binary from [Releases](https://github.com/Canepro/labrig/releases)):

```bash
go install github.com/Canepro/labrig/cmd/labrig@latest
```

For iximiuz playground commands, install [`labctl`](https://labs.iximiuz.com/cli) and authenticate once (`labctl auth login`).

### Shell aliases

Add one line to `~/.zshrc` or `~/.bashrc`:

```bash
eval "$(labrig init zsh)"   # or bash
```

PowerShell 7+ (`$PROFILE`):

```powershell
labrig init pwsh | Out-String | Invoke-Expression
```

This defines:

| Alias | Runs | Purpose |
| --- | --- | --- |
| `lup` | `labrig up` | Start any playground, auto-equip tools and aliases, and connect |
| `lequip` | `labrig equip` | Equip an already-running playground |
| `lssh` | `labrig ssh` | SSH into a running playground by short name or ID |
| `lls` | `labrig ls` | List active sessions and slot usage |
| `ldown` | `labrig down` | Destroy a session and confirm removal |
| `lcat` | `labrig catalog` | List available iximiuz playgrounds |

Pass `--no-kube` to `labrig init` if you do not want the bundled `kubectl` aliases (`k`, `kgp`, `kgs`, `kgn`, `kctx`, `klogs`, `kexec`, etc.).

## Everyday usage

```bash
# Start Ubuntu 26.04 with the fast core toolset and connect over SSH
labrig up

# Start a K3s cluster (auto-adds k8s tools, skips preinstalled kubectl/helm)
labrig up k3s --name cluster

# Start Docker with extra dev runtimes and open in your IDE
labrig up docker --with dev --ide cursor

# Equip a playground you already opened in the browser
labrig equip

# Check which tools and aliases are installed inside a running playground
labrig check

# List sessions and tear down when finished
labrig ls
labrig down cluster
```

### Stock browser VM one-liner

Inside any Ubuntu, Debian, Fedora, Docker, or K3s playground without `labrig` installed locally:

```bash
curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | bash

# Include extra profiles:
curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | LABRIG_WITH=k8s,dev bash
```

Note: prebuilt `mise` binaries target standard glibc Linux distributions. On Alpine (`musl`) or NixOS, `bootstrap.sh` exits early with a clear message instead of failing halfway through.

## Tool profiles and versioning

Everyday CLI tools pull `latest` through `mise` (with upstream checksum verification) so setups stay current without manual version bumps. Node.js pins to `lts`. To pin any tool locally, drop overrides into `~/.config/mise/conf.d/zz-local.toml`.

| Profile | Flag | Tools |
| --- | --- | --- |
| `core` | Always included | `jq`, `yq`, `rg` (`ripgrep`), `fd`, `bat`, `eza`, `fzf`, `zoxide`, `gh` (`github-cli`), `starship` |
| `k8s` | `--with k8s` (auto on `k3s`/`k8s-*`) | `kubectl`, `helm`, `k9s`, `stern` |
| `dev` | `--with dev` | `go`, `uv`, `node` (`lts`), `pnpm`, `bun`, `shellcheck`, `delta` |
| `iac` | `--with iac` | `terraform`, `opentofu` (`tofu`) |
| `ops` | `--with ops` | `tmux`, `lazydocker`, `lazygit`, `xh`, `dive`, `trivy` |
| `full` | `--with full` | All of the above |

Inspect the exact generated config at any time:

```bash
labrig mise-config --with k8s,dev
```

## Guardrails and environment variables

| Variable | Example | Effect |
| --- | --- | --- |
| `LABRIG_MAX_SLOTS` | `5` | Refuses `labrig up` when active sessions reach the limit and shows slot usage in `labrig ls` |
| `LABRIG_PROTECTED_PREFIXES` | `ci-,repro-` | Prevents `labrig down` and `labrig equip` from touching matching session titles |
| `LABRIG_DEFAULT_WITH` | `k8s` | Default extra profiles for `up`, `equip`, and `setup` |
| `LABRIG_DEFAULT_PLAYGROUND` | `ubuntu-26-04` | Default playground slug when `labrig up` is called with no argument |

`labrig` never forwards your SSH agent (`--forward-agent`) and never writes secrets or credentials to playgrounds. Passing `--protect-prefix` adds to `LABRIG_PROTECTED_PREFIXES` rather than replacing it. Local `labrig up` capacity checks are serialized with a local lockfile; concurrent launches from separate hosts against the same account remain subject to server-side concurrency.

## No-admin Windows setup

On a locked-down Windows workstation without administrator rights:

```powershell
# Preview the setup plan (no changes made)
.\labrig.exe setup --with k8s,iac

# Write ~/.config/mise/conf.d/labrig.toml and safely update User PATH only
.\labrig.exe setup --with k8s,iac --apply
```

If corporate policy allows [Scoop](https://scoop.sh), install Windows-only extras (`pwsh`, `git`, `azure-cli`, `mobaxterm`) via Scoop. Otherwise, extract portable copies under `~\Tools\<tool>` and `labrig setup --apply` wires them into your User `PATH` cleanly without touching Machine `PATH`.

## Development

```bash
bash scripts/check-repo.sh
```

Runs `gofmt`, `go vet`, `go test -race ./...`, `shellcheck`, and cross-OS builds (`linux`, `darwin`, `windows`).

## Tagged releases

Merge ready changes together, then push one `v*` tag on the latest commit
of `main`. The release workflow checks before building and again just before
publishing. It stops if `main` moved or a ready pull request still targets it.

A non-draft pull request is ready when its checks pass and someone with
write access approved the latest commit or a maintainer added `release-ready`.
The label also works when there are no checks. Required reviews and requests
for changes from reviewers with write access still apply.

Only for an urgent security fix or a live fault, set the repository Actions
variable `RELEASE_EXCEPTION` before pushing the tag. Use the tag, full commit,
`urgent-security` or `live-fault`, and the issue number, separated by spaces.
For example, `v1.2.3 <full-commit> live-fault #42`. The exception applies only
to that tag and commit, which can differ from `main`. Clear the variable
afterward. Verification and the build still run. Even an urgent release
stops on incomplete GitHub data, including a list of more than 100 open
pull requests, labels on one PR or latest reviews from writers on one PR.

## License

[MIT](LICENSE)
