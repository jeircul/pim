// Package completion emits shell completion scripts for pim.
package completion

import (
	"fmt"
	"io"
)

// Bash writes a bash completion script to w.
func Bash(w io.Writer) {
	fmt.Fprint(w, `_pim_completion() {
    local cur prev words cword
    _init_completion || return

    local commands="activate deactivate status search completion version help"
    local root_flags="--version -V --help -h --config-dir"
    local activate_flags="--role -r --scope --time -t --justification -j --yes -y --headless --allow-widen --config-dir"
    local deactivate_flags="--role -r --scope --yes -y --headless --config-dir"
    local status_flags="--headless --output -o --config-dir"
    local search_flags="--output -o --mg --config-dir"

    local subcmd=""
    local i
    for (( i=1; i < cword; i++ )); do
        if [[ "${words[i]}" != -* ]]; then
            subcmd="${words[i]}"
            break
        fi
    done

    case "$prev" in
        --output|-o)
            local formats="table json"
            [[ "$subcmd" == search ]] && formats="table json toml"
            COMPREPLY=( $(compgen -W "$formats" -- "$cur") )
            return ;;
        --time|-t)
            COMPREPLY=( $(compgen -W "30m 1h 2h 4h 8h" -- "$cur") )
            return ;;
        --config-dir)
            _filedir -d
            return ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
            return ;;
    esac

    if [[ "$cur" == -* ]]; then
        case "$subcmd" in
            activate|a)
                COMPREPLY=( $(compgen -W "$activate_flags" -- "$cur") ) ;;
            deactivate|deact|off|d)
                COMPREPLY=( $(compgen -W "$deactivate_flags" -- "$cur") ) ;;
            status|st|s)
                COMPREPLY=( $(compgen -W "$status_flags" -- "$cur") ) ;;
            search)
                COMPREPLY=( $(compgen -W "$search_flags" -- "$cur") ) ;;
            "")
                COMPREPLY=( $(compgen -W "$root_flags" -- "$cur") ) ;;
        esac
    else
        COMPREPLY=( $(compgen -W "$commands" -- "$cur") )
    fi
}

complete -F _pim_completion pim
`)
}

// Zsh writes a zsh completion script to w.
func Zsh(w io.Writer) {
	fmt.Fprint(w, `#compdef pim

_pim() {
    local context state state_descr line
    typeset -A opt_args

    _arguments \
        '(- *)'{--version,-V}'[print version]' \
        '(- *)'{--help,-h}'[show help]' \
        '--config-dir[override config directory]:dir:_directories' \
        '1: :->subcmd' \
        '*:: :->args'

    case $state in
        subcmd)
            local -a subcmds
            subcmds=(
                'activate:activate roles via TUI wizard'
                'deactivate:deactivate active role elevations'
                'status:view active and eligible roles'
                'search:list PIM-eligible subscriptions'
                'completion:print shell completion script'
                'version:print version'
                'help:show help'
            )
            _describe 'subcommand' subcmds
            ;;
        args)
            case $words[1] in
                activate|a)
                    _arguments \
                        '*--role[role name filter (repeatable)]:role name' \
                        '*-r[role name filter (repeatable)]:role name' \
                        '*--scope[scope (repeatable)]:scope' \
                        '--time[activation duration]:duration:(30m 1h 2h 4h 8h)' \
                        '-t[activation duration]:duration:(30m 1h 2h 4h 8h)' \
                        '--justification[justification text]:text' \
                        '-j[justification text]:text' \
                        '--yes[skip confirmation]' \
                        '-y[skip confirmation]' \
                        '--headless[non-TUI mode]' \
                        '--allow-widen[activate the whole subscription when Azure refuses a resource group]' \
                        '--config-dir[override config directory]:dir:_directories'
                    ;;
                deactivate|deact|off|d)
                    _arguments \
                        '*--role[role name filter (repeatable)]:role name' \
                        '*-r[role name filter (repeatable)]:role name' \
                        '*--scope[scope (repeatable)]:scope' \
                        '--yes[deactivate all without prompt]' \
                        '-y[deactivate all without prompt]' \
                        '--headless[non-TUI mode]' \
                        '--config-dir[override config directory]:dir:_directories'
                    ;;
                status|st|s)
                    _arguments \
                        '--headless[non-TUI mode]' \
                        '--output[output format]:format:(table json)' \
                        '-o[output format]:format:(table json)' \
                        '--config-dir[override config directory]:dir:_directories'
                    ;;
                search)
                    _arguments \
                        '--output[output format]:format:(table json toml)' \
                        '-o[output format]:format:(table json toml)' \
                        '--mg[limit to management group]:mg name' \
                        '--config-dir[override config directory]:dir:_directories'
                    ;;
                completion)
                    _values 'shell' bash zsh fish
                    ;;
            esac
            ;;
    esac
}

compdef _pim pim
`)
}

// Fish writes a fish completion script to w.
func Fish(w io.Writer) {
	fmt.Fprint(w, `# pim fish completions

set -l commands activate a deactivate deact off d status st s search completion version v help

complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a activate   -d "activate roles via TUI wizard"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a deactivate -d "deactivate active role elevations"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a status     -d "view active and eligible roles"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a search     -d "list PIM-eligible subscriptions"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a completion -d "print shell completion script"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a version    -d "print version"
complete -c pim -f -n "not __fish_seen_subcommand_from $commands" \
    -a help       -d "show help"

# flags without a subcommand
complete -c pim -n "not __fish_seen_subcommand_from $commands" \
    -l version -s V  -d "print version"
complete -c pim -n "not __fish_seen_subcommand_from $commands" \
    -l help -s h     -d "show help"
complete -c pim -n "not __fish_seen_subcommand_from $commands" \
    -l config-dir    -d "override config directory"

# completion subcommand shells
complete -c pim -f -n "__fish_seen_subcommand_from completion" \
    -a "bash zsh fish"

# activate flags
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l role -s r     -d "role name filter (repeatable)"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l scope         -d "scope (repeatable)"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l time -s t     -d "activation duration" \
    -a "30m 1h 2h 4h 8h"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l justification -s j -d "justification text"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l yes -s y      -d "skip confirmation"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l headless      -d "non-TUI mode"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l allow-widen   -d "activate the whole subscription when Azure refuses a resource group"
complete -c pim -n "__fish_seen_subcommand_from activate a" \
    -l config-dir    -d "override config directory"

# deactivate flags
complete -c pim -n "__fish_seen_subcommand_from deactivate deact off d" \
    -l role -s r     -d "role name filter (repeatable)"
complete -c pim -n "__fish_seen_subcommand_from deactivate deact off d" \
    -l scope         -d "scope (repeatable)"
complete -c pim -n "__fish_seen_subcommand_from deactivate deact off d" \
    -l headless      -d "non-TUI mode"
complete -c pim -n "__fish_seen_subcommand_from deactivate deact off d" \
    -l yes -s y      -d "deactivate all without prompt"
complete -c pim -n "__fish_seen_subcommand_from deactivate deact off d" \
    -l config-dir    -d "override config directory"

# status flags
complete -c pim -n "__fish_seen_subcommand_from status st s" \
    -l headless      -d "non-TUI mode"
complete -c pim -n "__fish_seen_subcommand_from status st s" \
    -l output -s o   -d "output format" \
    -a "table json"
complete -c pim -n "__fish_seen_subcommand_from status st s" \
    -l config-dir    -d "override config directory"

# search flags
complete -c pim -n "__fish_seen_subcommand_from search" \
    -l output -s o   -d "output format" \
    -a "table json toml"
complete -c pim -n "__fish_seen_subcommand_from search" \
    -l mg            -d "limit to management group (exact name or substring)"
complete -c pim -n "__fish_seen_subcommand_from search" \
    -l config-dir    -d "override config directory"
`)
}
