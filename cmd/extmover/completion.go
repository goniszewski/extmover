package main

import (
	"fmt"
	"io"
)

// runCompletion generates shell completion scripts for extmover.
// Usage: extmover completion <bash|zsh|fish>
func runCompletion(w io.Writer, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(w, "usage: extmover completion <bash|zsh|fish>")
		return 1
	}

	switch args[0] {
	case "bash":
		fmt.Fprint(w, bashCompletion)
	case "zsh":
		fmt.Fprint(w, zshCompletion)
	case "fish":
		fmt.Fprint(w, fishCompletion)
	default:
		fmt.Fprintf(w, "unknown shell: %s (expected bash, zsh, or fish)\n", args[0])
		return 1
	}
	return 0
}

const bashCompletion = `# extmover bash completion
# Install: extmover completion bash | sudo tee /etc/bash_completion.d/extmover
_extmover_completion() {
    local cur prev commands
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    commands="list status move plan undo verify history restore repair import disks presets analyze profile doctor version service completion help monitor"

    if [ $COMP_CWORD -eq 1 ]; then
        COMPREPLY=( $(compgen -W "$commands" -- "$cur") )
        return
    fi

    case "${COMP_WORDS[1]}" in
        move)
            COMPREPLY=( $(compgen -W "--to --dry-run --json --progress-json" -- "$cur") )
            ;;
        plan)
            COMPREPLY=( $(compgen -W "--to --json" -- "$cur") )
            ;;
        undo)
            COMPREPLY=( $(compgen -W "--dry-run --apply --json --progress-json" -- "$cur") )
            ;;
        verify)
            COMPREPLY=( $(compgen -W "--baseline --json" -- "$cur") )
            ;;
        history)
            COMPREPLY=( $(compgen -W "--json" -- "$cur") )
            ;;
        restore)
            COMPREPLY=( $(compgen -W "--keep --json --progress-json" -- "$cur") )
            ;;
        repair)
            COMPREPLY=( $(compgen -W "--plan --json" -- "$cur") )
            ;;
        list|status|disks|doctor|version)
            COMPREPLY=( $(compgen -W "--json" -- "$cur") )
            ;;
        import)
            # import takes roots, not options: offer no flags.
            ;;
        presets)
            COMPREPLY=( $(compgen -W "--json --detected --sizes --progress-json" -- "$cur") )
            ;;
        analyze)
            COMPREPLY=( $(compgen -W "--json --depth --max-nodes" -- "$cur") )
            ;;
        monitor)
            COMPREPLY=( $(compgen -W "--json --watch --interval --backend --auto-resolve" -- "$cur") )
            ;;
        profile)
            COMPREPLY=( $(compgen -W "validate plan apply export diff" -- "$cur") )
            ;;
        service)
            COMPREPLY=( $(compgen -W "install uninstall" -- "$cur") )
            ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
            ;;
    esac
}
complete -F _extmover_completion extmover
`

const zshCompletion = `#compdef extmover
# extmover zsh completion
# Install: extmover completion zsh > ~/.zsh/completions/_extmover

_extmover() {
    local -a commands
    commands=(
        'list:list tracked entries'
        'status:live state of every entry'
        'move:plan or perform a move'
        'plan:show reclaimable candidates (read-only)'
        'undo:reverse the most recent move'
        'verify:compare external copy with manifest'
        'history:show lifecycle journal'
        'restore:restore to original location'
        'repair:repair center for broken links'
        'import:scan for existing symlinks'
        'disks:list external disks'
        'presets:list safe-to-relocate locations'
        'analyze:survey disk usage of a directory tree'
        'monitor:watch for symlink conflicts'
        'profile:declarative profile operations'
        'doctor:verify all entries'
        'version:show build and contract version'
        'service:manage Finder Quick Action'
        'completion:generate shell completion'
        'help:show help'
    )

    if (( CURRENT == 2 )); then
        _describe 'command' commands
        return
    fi

    case $words[2] in
        move)
            _arguments '--to[destination disk]:disk:' '--dry-run[plan only]' '--json[JSON output]' '--progress-json[NDJSON progress events to stderr]'
            ;;
        plan)
            _arguments '--to[destination disk]:disk:' '--json[JSON output]'
            ;;
        undo)
            _arguments '--dry-run[plan only]' '--apply[execute]' '--json[JSON output]' '--progress-json[NDJSON progress events to stderr]'
            ;;
        restore)
            _arguments '--keep[keep external copy]' '--json[JSON output]' '--progress-json[NDJSON progress events to stderr]'
            ;;
        verify)
            _arguments '--baseline[record current state]' '--json[JSON output]'
            ;;
        repair)
            _arguments '--plan[read-only preview]' '--json[JSON output]'
            ;;
        presets)
            _arguments '--json[JSON output]' '--detected[only detected presets]' '--sizes[measure detected sizes]' '--progress-json[NDJSON progress events to stderr]'
            ;;
        analyze)
            _arguments '--json[JSON output]' '--depth[levels to record]:levels:' '--max-nodes[node cap]:nodes:'
            ;;
        monitor)
            _arguments '--json[JSON output]' '--watch[watch continuously]' '--interval[polling interval]:interval:' '--backend[watch backend]:backend:(auto polling fsevents)' '--auto-resolve[automatically resolve symlink-missing conflicts]'
            ;;
        profile)
            _arguments '1:subcommand:(validate plan apply export diff)'
            ;;
        service)
            _arguments '1:action:(install uninstall)'
            ;;
        completion)
            _arguments '1:shell:(bash zsh fish)'
            ;;
        history|list|status|disks|doctor|version)
            _arguments '--json[JSON output]'
            ;;
        import)
            # import takes roots, not options: offer no flags.
            ;;
        *)
            # No fallback flags: offering --json for commands that reject
            # it (import, service, completion, help) completes to a command
            # that exits 1.
            ;;
    esac
}

_extmover "$@"
`

const fishCompletion = `# extmover fish completion
# Install: extmover completion fish > ~/.config/fish/completions/extmover.fish

complete -c extmover -f
complete -c extmover -n __fish_use_subcommand -a "list" -d "List tracked entries"
complete -c extmover -n __fish_use_subcommand -a "status" -d "Live state of every entry"
complete -c extmover -n __fish_use_subcommand -a "move" -d "Plan or perform a move"
complete -c extmover -n __fish_use_subcommand -a "plan" -d "Show reclaimable candidates"
complete -c extmover -n __fish_use_subcommand -a "undo" -d "Reverse the most recent move"
complete -c extmover -n __fish_use_subcommand -a "verify" -d "Compare external copy with manifest"
complete -c extmover -n __fish_use_subcommand -a "history" -d "Show lifecycle journal"
complete -c extmover -n __fish_use_subcommand -a "restore" -d "Restore to original location"
complete -c extmover -n __fish_use_subcommand -a "repair" -d "Repair center for broken links"
complete -c extmover -n __fish_use_subcommand -a "import" -d "Scan for existing symlinks"
complete -c extmover -n __fish_use_subcommand -a "disks" -d "List external disks"
complete -c extmover -n __fish_use_subcommand -a "presets" -d "List safe-to-relocate locations"
complete -c extmover -n __fish_use_subcommand -a "analyze" -d "Survey a directory tree's disk usage"
complete -c extmover -n __fish_use_subcommand -a "monitor" -d "Watch for symlink conflicts"
complete -c extmover -n __fish_use_subcommand -a "profile" -d "Declarative profile operations"
complete -c extmover -n __fish_use_subcommand -a "doctor" -d "Verify all entries"
complete -c extmover -n __fish_use_subcommand -a "version" -d "Show build and contract version"
complete -c extmover -n __fish_use_subcommand -a "service" -d "Manage Finder Quick Action"
complete -c extmover -n __fish_use_subcommand -a "completion" -d "Generate shell completion"
complete -c extmover -n __fish_use_subcommand -a "help" -d "Show help"

# Flag completions
complete -c extmover -n "__fish_seen_subcommand_from move plan" -l to -d "Destination disk" -r
complete -c extmover -n "__fish_seen_subcommand_from move undo" -l dry-run -d "Plan only"
complete -c extmover -n "__fish_seen_subcommand_from undo" -l apply -d "Execute"
complete -c extmover -n "__fish_seen_subcommand_from verify" -l baseline -d "Record current state"
complete -c extmover -n "__fish_seen_subcommand_from restore" -l keep -d "Keep external copy"
complete -c extmover -n "__fish_seen_subcommand_from restore" -l json -d "JSON output"
complete -c extmover -n "__fish_seen_subcommand_from move restore undo" -l progress-json -d "NDJSON progress events to stderr"
complete -c extmover -n "__fish_seen_subcommand_from repair" -l plan -d "Read-only preview"
complete -c extmover -n "__fish_seen_subcommand_from presets" -l detected -d "Only detected presets"
complete -c extmover -n "__fish_seen_subcommand_from presets" -l sizes -d "Measure detected sizes"
complete -c extmover -n "__fish_seen_subcommand_from presets" -l progress-json -d "NDJSON progress events to stderr"
complete -c extmover -n "__fish_seen_subcommand_from analyze" -l depth -d "Levels to record" -r
complete -c extmover -n "__fish_seen_subcommand_from analyze" -l max-nodes -d "Node cap" -r
complete -c extmover -n "__fish_seen_subcommand_from monitor" -l watch -d "Watch continuously"
complete -c extmover -n "__fish_seen_subcommand_from monitor" -l interval -d "Polling interval" -r
complete -c extmover -n "__fish_seen_subcommand_from monitor" -l backend -d "Watch backend" -r -a "auto polling fsevents"
complete -c extmover -n "__fish_seen_subcommand_from monitor" -l auto-resolve -d "Automatically resolve symlink-missing conflicts"
# --json is offered only for commands that actually implement it; import,
# service, completion and help reject it. profile is split out because
# profile diff rejects --json while validate/plan/apply/export accept it.
complete -c extmover -n "__fish_seen_subcommand_from list status move plan undo verify history restore repair disks presets analyze monitor doctor version" -l json -d "JSON output"
complete -c extmover -n "__fish_seen_subcommand_from profile; and not __fish_seen_subcommand_from diff" -l json -d "JSON output"
complete -c extmover -n "__fish_seen_subcommand_from apply" -l dry-run -d "Plan only, do not execute"
complete -c extmover -n "__fish_seen_subcommand_from apply" -l parallel -d "Max concurrent moves" -r

# Profile subcommands
complete -c extmover -n "__fish_seen_subcommand_from profile" -a "validate" -d "Validate a profile"
complete -c extmover -n "__fish_seen_subcommand_from profile" -a "plan" -d "Dry-run a profile"
complete -c extmover -n "__fish_seen_subcommand_from profile" -a "apply" -d "Execute a profile"
complete -c extmover -n "__fish_seen_subcommand_from profile" -a "export" -d "Export registry as profile"
complete -c extmover -n "__fish_seen_subcommand_from profile" -a "diff" -d "Compare two profiles"

# Service subcommands
complete -c extmover -n "__fish_seen_subcommand_from service" -a "install" -d "Install Finder Quick Action"
complete -c extmover -n "__fish_seen_subcommand_from service" -a "uninstall" -d "Uninstall Finder Quick Action"

# Completion shells
complete -c extmover -n "__fish_seen_subcommand_from completion" -a "bash zsh fish"
`
