# labrig Kubernetes and shell shortcuts for Bash and Zsh
# Works on Linux, macOS, and WSL. Requires kubectl on PATH for k* shortcuts.

alias k='kubectl'

# Everyday file listing shortcuts when eza is installed
if command -v eza >/dev/null 2>&1; then
  alias ll='eza -la --icons --git'
  alias lt='eza --tree --level=2 --icons'
fi

# Common resources
alias kgp='kubectl get pods'
alias kgs='kubectl get svc'
alias kgn='kubectl get nodes'
alias kgi='kubectl get ingress'
alias kgns='kubectl get ns'

# Describe
alias kdp='kubectl describe pod'
alias kds='kubectl describe svc'
alias kdi='kubectl describe ingress'

# Logs
alias kl='kubectl logs'
alias klf='kubectl logs -f'

# Apply / Delete
alias kaf='kubectl apply -f'
alias kdf='kubectl delete -f'

# Namespace helpers
kctx() {
  if [ -z "${1:-}" ]; then
    printf 'Usage: kctx <namespace>\n' >&2
    return 1
  fi
  kubectl config set-context --current --namespace="$1"
}

kctxr() {
  kubectl config view --minify --output 'jsonpath={..namespace}'; printf '\n'
}

# Tail logs from a pod in the current or specified namespace.
# Usage:
#   klogs <pod> [kubectl-flags...]
#   klogs -n <namespace> <pod> [kubectl-flags...]
#   klogs <namespace> <pod> [kubectl-flags...]
klogs() {
  if [ $# -lt 1 ]; then
    printf 'Usage: klogs [namespace] <pod> [kubectl-flags...]\n' >&2
    return 1
  fi
  if [ "$1" = "-n" ] || [ "$1" = "--namespace" ]; then
    if [ $# -lt 3 ]; then
      printf 'Usage: klogs -n <namespace> <pod> [kubectl-flags...]\n' >&2
      return 1
    fi
    local ns="$2"
    local pod="$3"
    shift 3
    kubectl logs -n "$ns" -f "$pod" "$@"
    return $?
  fi
  if [ $# -ge 2 ] && [ "${2#-}" = "$2" ]; then
    local ns="$1"
    local pod="$2"
    shift 2
    kubectl logs -n "$ns" -f "$pod" "$@"
    return $?
  fi
  local pod="$1"
  shift 1
  kubectl logs -f "$pod" "$@"
}

# Exec into a pod with proper argument quoting.
# Usage:
#   kexec <pod> [-- cmd...]
#   kexec -n <namespace> <pod> [-- cmd...]
#   kexec <namespace> <pod> [cmd...]
kexec() {
  if [ $# -lt 1 ]; then
    printf 'Usage: kexec [-n <namespace>] <pod> [-- cmd...]\n' >&2
    return 1
  fi
  local ns=""
  if [ "$1" = "-n" ] || [ "$1" = "--namespace" ]; then
    if [ $# -lt 3 ]; then
      printf 'Usage: kexec -n <namespace> <pod> [cmd...]\n' >&2
      return 1
    fi
    ns="$2"
    shift 2
  fi
  local pod="$1"
  shift 1
  if [ -z "$ns" ] && [ $# -ge 2 ] && [ "${1#-}" = "$1" ]; then
    # Backward-compatible 3-arg form: kexec <namespace> <pod> [--] <cmd...>
    ns="$pod"
    pod="$1"
    shift 1
  fi
  if [ "${1:-}" = "--" ]; then
    shift 1
  fi
  if [ $# -eq 0 ]; then
    if [ -n "$ns" ]; then
      kubectl exec -it -n "$ns" "$pod" -- sh
    else
      kubectl exec -it "$pod" -- sh
    fi
  else
    if [ -n "$ns" ]; then
      kubectl exec -it -n "$ns" "$pod" -- "$@"
    else
      kubectl exec -it "$pod" -- "$@"
    fi
  fi
}

# Interactive tab-completion for kubectl and the `k` shortcut.
case $- in
  *i*)
    if command -v kubectl >/dev/null 2>&1; then
      if [ -n "${BASH_VERSION:-}" ]; then
        if command -v complete >/dev/null 2>&1; then
          if _labrig_kc="$(kubectl completion bash 2>/dev/null)" && [ -n "$_labrig_kc" ]; then
            eval "$_labrig_kc" 2>/dev/null || true
            if declare -F __start_kubectl >/dev/null 2>&1; then
              complete -o default -F __start_kubectl k 2>/dev/null || true
            fi
          fi
          unset _labrig_kc
        fi
      elif [ -n "${ZSH_VERSION:-}" ] && typeset -f compdef >/dev/null 2>&1; then
        if _labrig_kc="$(kubectl completion zsh 2>/dev/null)" && [ -n "$_labrig_kc" ]; then
          eval "$_labrig_kc" 2>/dev/null || true
          compdef __start_kubectl k 2>/dev/null || true
        fi
        unset _labrig_kc
      fi
    fi
    ;;
esac
