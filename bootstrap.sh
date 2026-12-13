#!/usr/bin/env bash
# labrig Linux/macOS user-space bootstrapper.
#
# Runs with zero sudo/admin privileges either:
#   1. Standalone in any Ubuntu/Debian/Fedora/Docker/K3s VM:
#      curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | bash
#      LABRIG_WITH=k8s,dev curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | bash
#   2. Driven by `labrig up` / `labrig equip` over `labctl ssh`.

set -euo pipefail

LABRIG_REPO_RAW="${LABRIG_REPO_RAW:-https://raw.githubusercontent.com/Canepro/labrig/main}"
LABRIG_FORCE="${LABRIG_FORCE:-0}"
LABRIG_ALLOW_UNSUPPORTED="${LABRIG_ALLOW_UNSUPPORTED:-0}"
LABRIG_WITH="${LABRIG_WITH:-}"

log() { printf '[labrig] %s\n' "$*"; }
warn() { printf '[labrig] WARN: %s\n' "$*" >&2; }
die() { printf '[labrig] ERROR: %s\n' "$*" >&2; exit 1; }

check_platform() {
  if [ "$LABRIG_ALLOW_UNSUPPORTED" = "1" ]; then
    return 0
  fi
  if [ -f /etc/alpine-release ]; then
    printf '[labrig] Unsupported distro detected: Alpine Linux (musl libc).\n' >&2
    printf '[labrig] Prebuilt mise tool binaries target glibc Linux. Use apk inside Alpine or set LABRIG_ALLOW_UNSUPPORTED=1.\n' >&2
    exit 2
  fi
  if [ -f /etc/NIXOS ]; then
    printf '[labrig] Unsupported distro detected: NixOS.\n' >&2
    printf '[labrig] Use nix-shell / nix profile on NixOS or set LABRIG_ALLOW_UNSUPPORTED=1.\n' >&2
    exit 2
  fi
}

default_tool_specs() {
  # Format: mise_key|binary_name|version
  cat <<'EOF'
jq|jq|latest
yq|yq|latest
ripgrep|rg|latest
fd|fd|latest
bat|bat|latest
eza|eza|latest
fzf|fzf|latest
zoxide|zoxide|latest
github-cli|gh|latest
starship|starship|latest
EOF

  local with_csv="$LABRIG_WITH"
  if [ -z "$with_csv" ]; then
    return 0
  fi

  local item
  local IFS=','
  for item in $with_csv; do
    item="$(printf '%s' "$item" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
    case "$item" in
      ""|core)
        ;;
      k8s)
        cat <<'EOF'
kubectl|kubectl|latest
helm|helm|latest
k9s|k9s|latest
stern|stern|latest
EOF
        ;;
      dev)
        cat <<'EOF'
go|go|latest
uv|uv|latest
node|node|lts
pnpm|pnpm|latest
bun|bun|latest
shellcheck|shellcheck|latest
delta|delta|latest
EOF
        ;;
      iac)
        cat <<'EOF'
terraform|terraform|latest
opentofu|tofu|latest
EOF
        ;;
      full)
        cat <<'EOF'
kubectl|kubectl|latest
helm|helm|latest
k9s|k9s|latest
stern|stern|latest
go|go|latest
uv|uv|latest
node|node|lts
pnpm|pnpm|latest
bun|bun|latest
shellcheck|shellcheck|latest
delta|delta|latest
terraform|terraform|latest
opentofu|tofu|latest
EOF
        ;;
      *)
        die "Unknown profile in LABRIG_WITH: '$item' (valid: core, k8s, dev, iac, full)"
        ;;
    esac
  done
}

ensure_mise() {
  if command -v mise >/dev/null 2>&1; then
    command -v mise
    return 0
  fi
  if [ -x "$HOME/.local/bin/mise" ]; then
    printf '%s\n' "$HOME/.local/bin/mise"
    return 0
  fi
  command -v curl >/dev/null 2>&1 || die "curl is required to install mise"
  log "Installing mise into $HOME/.local/bin/mise (user space, no sudo)..." >&2
  mkdir -p "$HOME/.local/bin"
  curl -fsSL https://mise.run | MISE_INSTALL_PATH="$HOME/.local/bin/mise" sh >/dev/null
  [ -x "$HOME/.local/bin/mise" ] || die "mise installer finished but $HOME/.local/bin/mise is missing"
  printf '%s\n' "$HOME/.local/bin/mise"
}

write_shell_block() {
  local rc_file="$1"
  local shell_name="$2"
  local start_marker="# >>> labrig >>>"
  local end_marker="# <<< labrig <<<"
  local tmp_file

  touch "$rc_file"
  tmp_file="$(mktemp)"
  awk -v s="$start_marker" -v e="$end_marker" '
    $0 == s { skip = 1; next }
    $0 == e { skip = 0; next }
    !skip { print }
  ' "$rc_file" > "$tmp_file"

  cat >> "$tmp_file" <<EOF
$start_marker
case ":\$PATH:" in
  *":\$HOME/.local/bin:"*) ;;
  *) export PATH="\$HOME/.local/bin:\$PATH" ;;
esac
if [ -x "\$HOME/.local/bin/mise" ]; then
  eval "\$("\$HOME/.local/bin/mise" activate $shell_name)"
elif command -v mise >/dev/null 2>&1; then
  eval "\$(mise activate $shell_name)"
fi
if [ -f "\${XDG_CONFIG_HOME:-\$HOME/.config}/labrig/kube_aliases.sh" ]; then
  . "\${XDG_CONFIG_HOME:-\$HOME/.config}/labrig/kube_aliases.sh"
fi
case \$- in
  *i*)
    command -v zoxide >/dev/null 2>&1 && eval "\$(zoxide init $shell_name)"
    command -v starship >/dev/null 2>&1 && eval "\$(starship init $shell_name)"
    ;;
esac
$end_marker
EOF

  mv "$tmp_file" "$rc_file"
}

install_aliases() {
  local config_home="${XDG_CONFIG_HOME:-$HOME/.config}"
  local target="$config_home/labrig/kube_aliases.sh"
  mkdir -p "$config_home/labrig"
  if [ -n "${LABRIG_ALIASES_B64:-}" ]; then
    printf '%s' "$LABRIG_ALIASES_B64" | base64 -d > "$target"
    return 0
  fi
  if command -v curl >/dev/null 2>&1; then
    if curl -fsSL "${LABRIG_REPO_RAW}/aliases/bash.sh" -o "$target" 2>/dev/null; then
      return 0
    fi
    warn "Could not download kube_aliases.sh from ${LABRIG_REPO_RAW}; continuing without aliases."
  fi
}

main() {
  check_platform

  export PATH="$HOME/.local/bin:$HOME/.local/share/mise/shims:$PATH"

  local specs
  if [ -n "${LABRIG_TOOL_SPECS_B64:-}" ]; then
    specs="$(printf '%s' "$LABRIG_TOOL_SPECS_B64" | base64 -d)"
  elif [ -n "${LABRIG_TOOL_SPECS:-}" ]; then
    specs="$LABRIG_TOOL_SPECS"
  else
    specs="$(default_tool_specs)"
  fi

  local config_home="${XDG_CONFIG_HOME:-$HOME/.config}"
  local conf_dir="$config_home/mise/conf.d"
  local conf_file="$conf_dir/labrig.toml"
  mkdir -p "$conf_dir"

  local toml_lines=""
  local skipped=""
  local queued=""
  local seen="|"

  while IFS='|' read -r key bin ver; do
    [ -z "$key" ] && continue
    case "$seen" in
      *"|$key|"*) continue ;;
    esac
    seen="${seen}${key}|"

    if [ "$LABRIG_FORCE" != "1" ] && command -v "$bin" >/dev/null 2>&1; then
      skipped="${skipped:+$skipped, }$bin"
      continue
    fi
    queued="${queued:+$queued, }$key@$ver"
    toml_lines="${toml_lines}\"${key}\" = \"${ver}\"\n"
  done <<< "$specs"

  if [ -n "$skipped" ]; then
    log "Already installed (skipping): $skipped"
  fi

  local mise_bin=""
  if [ -n "$toml_lines" ]; then
    mise_bin="$(ensure_mise)"
    {
      printf '# Managed by labrig. Pin overrides in ~/.config/mise/conf.d/zz-local.toml\n'
      printf '[tools]\n'
      printf '%b' "$toml_lines"
    } > "$conf_file"

    log "Installing via mise: $queued"
    MISE_YES=1 "$mise_bin" trust "$conf_file" >/dev/null 2>&1 || true
    MISE_YES=1 "$mise_bin" install
  else
    log "All requested tools are already present."
  fi

  install_aliases
  write_shell_block "$HOME/.bashrc" "bash"
  if [ -f "$HOME/.zshrc" ]; then
    write_shell_block "$HOME/.zshrc" "zsh"
  fi

  log "Ready. Run 'source ~/.bashrc' (or open a new shell) to activate shims and aliases."
}

main "$@"
