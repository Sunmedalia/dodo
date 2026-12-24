package shellinit

import (
	"fmt"
	"strings"
)

// Script returns a lightweight, idempotent shell integration snippet
// emitting OSC 133 (prompt/command/exit markers) and OSC 7 (live working dir).
func Script(shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "zsh":
		return `# Dodo Mux shell integration for zsh (OSC 133 + OSC 7)
if [[ -z "${__DODO_SHELL_INTEGRATION:-}" ]]; then
  __DODO_SHELL_INTEGRATION=1
  __dodo_osc7() {
    printf '\033]7;file://%s%s\033\\' "${HOST:-localhost}" "$PWD"
  }
  typeset -gi __dodo_command_seq=0 __dodo_prompt_seq=0 __dodo_pending=0
  __dodo_precmd() {
    local ec=$?
    # A prompt redraw has no matching C. Only complete an outstanding command.
    local pending=${__dodo_pending:-0}
    if (( ! ${+__dodo_pending} )); then
      print -ru2 -- 'dodo: missing OSC 133 pending state, checking command sequence'
      pending=$(( ${__dodo_command_seq:-0} == ${__dodo_prompt_seq:-0} + 1 ))
      typeset -gi __dodo_pending=0
    fi
    if (( ! ${+__dodo_command_seq} || ! ${+__dodo_prompt_seq} ||
          __dodo_command_seq != __dodo_prompt_seq + pending )); then
      print -ru2 -- 'dodo: inconsistent OSC 133 command state, resynchronizing'
      typeset -gi __dodo_command_seq=0 __dodo_prompt_seq=0
    fi
    if (( pending )); then
      printf '\033]133;D;%d\033\\' "$ec"
      __dodo_pending=0
      __dodo_prompt_seq=$__dodo_command_seq
    fi
    __dodo_osc7
    printf '\033]133;A\033\\'
  }
  __dodo_preexec() {
    __dodo_pending=1
    __dodo_command_seq=$(( ${__dodo_command_seq:-0} + 1 ))
    printf '\033]133;C\033\\'
  }
  autoload -Uz add-zsh-hook
  add-zsh-hook precmd __dodo_precmd
  add-zsh-hook preexec __dodo_preexec
  if [[ "${PROMPT:-}" != *$'\033]133;B'* && "${PROMPT:-}" != *'\e]133;B'* ]]; then
    PROMPT="${PROMPT:-}"$'%{\e]133;B\a%}'
  fi
fi
`, nil

	case "bash":
		return `# Dodo Mux shell integration for bash (OSC 133 + OSC 7)
if [[ -z "${__DODO_SHELL_INTEGRATION:-}" ]]; then
  __DODO_SHELL_INTEGRATION=1
  __dodo_in_prompt=1
  __dodo_cmd_started=0
  __dodo_osc7() {
    printf '\033]7;file://%s%s\033\\' "${HOSTNAME:-localhost}" "$PWD"
  }
  __dodo_preexec() {
    [[ "$__dodo_in_prompt" -eq 1 || "$BASH_SUBSHELL" -ne 0 ]] && return 0
    [[ "$BASH_COMMAND" == "__dodo_precmd"* ]] && return 0
    if [[ "$__dodo_cmd_started" -eq 0 ]]; then
      __dodo_cmd_started=1
      printf '\033]133;C\033\\'
    fi
  }
  __dodo_precmd_start() {
    local ec=$?
    __dodo_in_prompt=1
    if [[ "$__dodo_cmd_started" -eq 1 ]]; then
      printf '\033]133;D;%d\033\\' "$ec"
      __dodo_cmd_started=0
    fi
    return "$ec"
  }
  __dodo_mark_input() {
    local marker='\[\e]133;B\a\]'
    if [[ "${PS1:-}" != *"$marker"* && "${PS1:-}" != *$'\033]133;B'* ]]; then
      PS1="${PS1:-}$marker"
    fi
  }
  __dodo_precmd_end() {
    __dodo_osc7
    printf '\033]133;A\033\\'
    __dodo_mark_input
    __dodo_cmd_started=0
    __dodo_in_prompt=0
  }
  __dodo_precmd() {
    __dodo_precmd_start
    __dodo_precmd_end
  }
  # Prefer bash-preexec. PROMPT_COMMAND alone cannot signal command start.
  # With an unrelated DEBUG trap, keep prompt/cwd reporting only.
  if [[ "$(declare -p preexec_functions 2>/dev/null)" == "declare -a "* ]]; then
    if [[ " ${preexec_functions[*]:-} " != *" __dodo_preexec "* ]]; then
      preexec_functions+=(__dodo_preexec)
    fi
  elif [[ -z "$(trap -p DEBUG)" ]]; then
    trap '__dodo_preexec' DEBUG
  fi
  if [[ "${PROMPT_COMMAND[*]:-}" != *"__dodo_precmd"* ]]; then
    if (( BASH_VERSINFO[0] > 5 || (BASH_VERSINFO[0] == 5 && BASH_VERSINFO[1] >= 1) )); then
      # Also preserves a multiline scalar as a single array element.
      PROMPT_COMMAND=(__dodo_precmd_start "${PROMPT_COMMAND[@]}" __dodo_precmd_end)
    elif [[ -n "${PROMPT_COMMAND:-}" ]]; then
      # Older Bash runs only entry zero. Keep its text intact, including
      # embedded newlines and trailing comments, without reparsing with eval.
      PROMPT_COMMAND=$'__dodo_precmd_start\n'"${PROMPT_COMMAND}"$'\n__dodo_precmd_end'
    else
      PROMPT_COMMAND="__dodo_precmd"
    fi
  fi
  __dodo_mark_input
fi
`, nil

	case "fish":
		return `# Dodo Mux shell integration for fish (OSC 133 + OSC 7)
if not set -q __DODO_SHELL_INTEGRATION
  set -g __DODO_SHELL_INTEGRATION 1
  function __dodo_osc7 --on-variable PWD
    printf '\033]7;file://%s%s\033\\' (hostname) "$PWD"
  end
  function __dodo_preexec --on-event fish_preexec
    set -g __dodo_cmd_started 1
    printf '\033]133;C\033\\'
  end
  function __dodo_postexec --on-event fish_postexec
    set -l ec $status
    if set -q __dodo_cmd_started
      printf '\033]133;D;%d\033\\' $ec
      set -e __dodo_cmd_started
    end
  end
  function __dodo_prompt --on-event fish_prompt
    __dodo_osc7
    printf '\033]133;A\033\\'
  end
end
`, nil

	case "pwsh", "powershell":
		return `# Dodo Mux shell integration for PowerShell (OSC 133 + OSC 7)
if (-not $global:__DodoShellIntegration) {
  $global:__DodoShellIntegration = $true
  $global:__DodoOrigPrompt = $function:prompt
  function global:prompt {
    $ec = $LASTEXITCODE
    if ($null -eq $ec) { $ec = 0 }
    $esc = [char]27
    $out = "${esc}]133;D;${ec}${esc}\"
    $cwd = (Get-Location).ProviderPath
    $out += "${esc}]7;file://$($env:COMPUTERNAME)/$($cwd -replace '\\','/')${esc}\"
    $out += "${esc}]133;A${esc}\"
    if ($global:__DodoOrigPrompt) { $out += (& $global:__DodoOrigPrompt) } else { $out += "PS $cwd> " }
    $out += "${esc}]133;B${esc}\"
    return $out
  }
}
`, nil

	default:
		return "", fmt.Errorf("unsupported shell %q (supported: zsh, bash, fish, pwsh)", shell)
	}
}
