# labrig Kubernetes shortcuts for PowerShell 7+
# Requires kubectl on PATH.

Set-Alias -Name k -Value kubectl

# Common resources
function kgp   { kubectl get pods @args }
function kgs   { kubectl get svc @args }
function kgn   { kubectl get nodes @args }
function kgi   { kubectl get ingress @args }
function kgns  { kubectl get ns @args }

# Describe
function kdp   { kubectl describe pod @args }
function kds   { kubectl describe svc @args }
function kdi   { kubectl describe ingress @args }

# Logs
function kl    { kubectl logs @args }
function klf   { kubectl logs -f @args }

# Apply / Delete
function kaf   { kubectl apply -f @args }
function kdf   { kubectl delete -f @args }

# Namespace helpers
function kctx {
    param([string]$Namespace)
    if (-not $Namespace) {
        Write-Error "Usage: kctx <namespace>"
        return
    }
    kubectl config set-context --current --namespace=$Namespace
}

function kctxr {
    kubectl config view --minify --output 'jsonpath={..namespace}'
}

# Tail logs from a pod in the current or specified namespace.
# Usage:
#   klogs <pod> [kubectl-flags...]
#   klogs -n <namespace> <pod> [kubectl-flags...]
#   klogs <namespace> <pod> [kubectl-flags...]
function klogs {
    if ($args.Count -lt 1) {
        Write-Error "Usage: klogs [namespace] <pod> [kubectl-flags...]"
        return
    }
    if ($args[0] -eq '-n' -or $args[0] -eq '--namespace') {
        if ($args.Count -lt 3) {
            Write-Error "Usage: klogs -n <namespace> <pod> [kubectl-flags...]"
            return
        }
        $ns = $args[1]
        $pod = $args[2]
        if ($args.Count -gt 3) {
            $extra = @($args[3..($args.Count - 1)])
            kubectl logs -n $ns -f $pod @extra
        } else {
            kubectl logs -n $ns -f $pod
        }
        return
    }
    if ($args.Count -ge 2 -and -not ($args[1].ToString().StartsWith('-'))) {
        $ns = $args[0]
        $pod = $args[1]
        if ($args.Count -gt 2) {
            $extra = @($args[2..($args.Count - 1)])
            kubectl logs -n $ns -f $pod @extra
        } else {
            kubectl logs -n $ns -f $pod
        }
        return
    }
    $pod = $args[0]
    if ($args.Count -gt 1) {
        $extra = @($args[1..($args.Count - 1)])
        kubectl logs -f $pod @extra
    } else {
        kubectl logs -f $pod
    }
}

# Exec into a pod with safe argument handling.
# Usage:
#   kexec <pod> [cmd...]
#   kexec -n <namespace> <pod> [cmd...]
function kexec {
    if ($args.Count -lt 1) {
        Write-Error "Usage: kexec [-n <namespace>] <pod> [cmd...]"
        return
    }
    $ns = $null
    $pod = $null
    $rest = @()
    if ($args[0] -eq '-n' -or $args[0] -eq '--namespace') {
        if ($args.Count -lt 3) {
            Write-Error "Usage: kexec -n <namespace> <pod> [cmd...]"
            return
        }
        $ns = $args[1]
        $pod = $args[2]
        if ($args.Count -gt 3) {
            $rest = @($args[3..($args.Count - 1)])
        }
    } else {
        $pod = $args[0]
        if ($args.Count -gt 1) {
            $rest = @($args[1..($args.Count - 1)])
        }
    }
    if ($rest.Count -ge 1 -and $rest[0] -eq '--') {
        if ($rest.Count -gt 1) {
            $rest = @($rest[1..($rest.Count - 1)])
        } else {
            $rest = @()
        }
    }
    if ($rest.Count -eq 0) {
        $rest = @('sh')
    }
    if ($ns) {
        kubectl exec -it -n $ns $pod '--' @rest
    } else {
        kubectl exec -it $pod '--' @rest
    }
}
