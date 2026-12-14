#!/usr/bin/env bash
# labrig Linux/macOS user-space bootstrapper.
#
# Runs with zero sudo/admin privileges either:
#   1. Standalone in any Ubuntu/Debian/Fedora/Docker/K3s VM:
#      curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | bash
#      curl -fsSL https://raw.githubusercontent.com/Canepro/labrig/main/bootstrap.sh | LABRIG_WITH=k8s,dev bash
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
      ops)
        cat <<'EOF'
tmux|tmux|latest
lazydocker|lazydocker|latest
lazygit|lazygit|latest
xh|xh|latest
dive|dive|latest
trivy|trivy|latest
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
tmux|tmux|latest
lazydocker|lazydocker|latest
lazygit|lazygit|latest
xh|xh|latest
dive|dive|latest
trivy|trivy|latest
EOF
        ;;
      *)
        die "Unknown profile in LABRIG_WITH: '$item' (valid: core, k8s, dev, iac, ops, full)"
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

resolve_rc_target() {
  local path="$1"
  local hops=0
  while [ -L "$path" ]; do
    hops=$((hops + 1))
    if [ "$hops" -gt 40 ]; then
      die "Too many symlink levels resolving $1"
    fi
    local link_target
    link_target="$(readlink "$path")"
    case "$link_target" in
      /*) path="$link_target" ;;
      *) path="$(dirname "$path")/$link_target" ;;
    esac
  done
  printf '%s\n' "$path"
}

write_shell_block() {
  local rc_file="$1"
  local shell_name="$2"
  local start_marker="# >>> labrig >>>"
  local end_marker="# <<< labrig <<<"
  local target_file
  local target_dir
  local tmp_file

  target_file="$(resolve_rc_target "$rc_file")"
  target_dir="$(dirname "$target_file")"
  if [ ! -d "$target_dir" ]; then
    die "Cannot update $rc_file: parent directory $target_dir does not exist"
  fi

  if [ -e "$target_file" ]; then
    if ! awk -v s="$start_marker" -v e="$end_marker" '
      $0 == s {
        if (in_block) { exit 2 }
        in_block = 1
        next
      }
      $0 == e {
        if (!in_block) { exit 3 }
        in_block = 0
        next
      }
      END {
        if (in_block) { exit 4 }
      }
    ' "$target_file"; then
      die "Unbalanced labrig marker block in $rc_file; refusing to modify shell config"
    fi
  else
    : > "$target_file"
  fi

  tmp_file="$(mktemp "$target_dir/.labrig-rc.XXXXXX")"
  if ! awk -v s="$start_marker" -v e="$end_marker" '
    $0 == s { skip = 1; next }
    $0 == e { skip = 0; next }
    !skip { print }
  ' "$target_file" > "$tmp_file"; then
    rm -f "$tmp_file"
    die "Failed to prepare updated shell config for $rc_file"
  fi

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

  if [ -e "$target_file" ]; then
    chmod --reference="$target_file" "$tmp_file" 2>/dev/null || true
  fi
  mv "$tmp_file" "$target_file"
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

is_preinstalled_outside_mise() {
  local bin="$1"
  local mise_data_dir="${XDG_DATA_HOME:-$HOME/.local/share}/mise"
  local resolved
  resolved="$(command -v "$bin" 2>/dev/null || true)"
  if [ -z "$resolved" ]; then
    return 1
  fi
  case "$resolved" in
    "$mise_data_dir"/*|"$HOME/.local/share/mise"/*)
      return 1
      ;;
  esac
  return 0
}

main() {
  check_platform

  local mise_shims="${XDG_DATA_HOME:-$HOME/.local/share}/mise/shims"
  export PATH="$HOME/.local/bin:$mise_shims:$HOME/.local/share/mise/shims:$PATH"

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

  local -a managed_keys=()
  local -a managed_vers=()
  local existing_seen="|"

  # Preserve previously managed tools when composing profiles incrementally.
  if [ -f "$conf_file" ]; then
    local existing_line ex_key ex_ver
    while IFS= read -r existing_line; do
      case "$existing_line" in
        \"*\"*=*\"*\")
          ex_key="${existing_line#\"}"
          ex_key="${ex_key%%\"*}"
          ex_ver="${existing_line#*=}"
          ex_ver="${ex_ver#*\"}"
          ex_ver="${ex_ver%%\"*}"
          if [ -n "$ex_key" ] && [ -n "$ex_ver" ]; then
            case "$existing_seen" in
              *"|$ex_key|"*) ;;
              *)
                existing_seen="${existing_seen}${ex_key}|"
                managed_keys+=("$ex_key")
                managed_vers+=("$ex_ver")
                ;;
            esac
          fi
          ;;
      esac
    done < "$conf_file"
  fi

  local skipped=""
  local queued=""
  local req_seen="|"

  while IFS='|' read -r key bin ver; do
    [ -z "$key" ] && continue
    case "$req_seen" in
      *"|$key|"*) continue ;;
    esac
    req_seen="${req_seen}${key}|"

    local already_managed=0
    local i
    for ((i = 0; i < ${#managed_keys[@]}; i++)); do
      if [ "${managed_keys[$i]}" = "$key" ]; then
        already_managed=1
        managed_vers[i]="$ver"
        break
      fi
    done

    if [ "$already_managed" -eq 0 ] && [ "$LABRIG_FORCE" != "1" ] && is_preinstalled_outside_mise "$bin"; then
      skipped="${skipped:+$skipped, }$bin"
      continue
    fi

    if [ "$already_managed" -eq 0 ]; then
      managed_keys+=("$key")
      managed_vers+=("$ver")
    fi

    # Always reconcile managed tools through mise so stale or broken shims are
    # repaired; mise skips already-installed tools idempotently.
    queued="${queued:+$queued, }$key@$ver"
  done <<< "$specs"

  if [ -n "$skipped" ]; then
    log "Already installed (skipping): $skipped"
  fi

  local mise_bin=""
  if [ "${#managed_keys[@]}" -gt 0 ]; then
    local conf_tmp
    conf_tmp="$(mktemp "$conf_dir/.labrig.toml.XXXXXX")"
    {
      printf '# Managed by labrig. Pin overrides in ~/.config/mise/conf.d/zz-local.toml\n'
      printf '[tools]\n'
      local idx
      for ((idx = 0; idx < ${#managed_keys[@]}; idx++)); do
        printf '"%s" = "%s"\n' "${managed_keys[$idx]}" "${managed_vers[$idx]}"
      done
    } > "$conf_tmp"
    mv "$conf_tmp" "$conf_file"
  fi

  if [ -n "$queued" ]; then
    mise_bin="$(ensure_mise)"
    log "Installing via mise: $queued"
    MISE_YES=1 "$mise_bin" trust "$conf_file" >/dev/null 2>&1 || true
    MISE_YES=1 "$mise_bin" install
  else
    log "All requested tools are already present."
  fi

  install_aliases
  write_shell_block "$HOME/.bashrc" "bash"
  if [ -f "$HOME/.zshrc" ] || [ -L "$HOME/.zshrc" ]; then
    write_shell_block "$HOME/.zshrc" "zsh"
  fi

  log "Ready. Run 'source ~/.bashrc' (or open a new shell) to activate shims and aliases."
}

main "$@"
