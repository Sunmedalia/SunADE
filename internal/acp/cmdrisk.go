package acp

import (
	"regexp"
	"strings"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
type CommandRisk uint8

const (
	RiskLow    CommandRisk = iota // clearly read-only inspection commands
	RiskMedium                    // workspace builds, tests, formatters, normal dev commands
	RiskHigh                      // destructive, privilege-escalating, piped network exec, or git history rewrite
)

func (r CommandRisk) String() string {
	switch r {
	case RiskLow:
		return "low"
	case RiskHigh:
		return "high"
	default:
		return "medium"
	}
}

// ClassifyCommandRisk inspects a shell command string conservatively.
// Any shell chaining, redirection, or subshell defaults to at least Medium;
// destructive/network-pipe/privilege patterns always escalate to High.
//
// It is a best-effort deny-list used to pick the approval UX (e.g. High never
// offers or honors allow_always); it is NOT a sandbox.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return RiskHigh, "empty command"
	}
	lower := strings.ToLower(trimmed)
	collapsed := collapseShellWhitespace(lower)

	highPatterns := []struct {
		needle string
		reason string
	}{
		{"sudo ", "privilege escalation"},
		{"doas ", "privilege escalation"},
		{"mkfs", "filesystem format"},
		{"dd if=", "raw disk write"},
		{"dd of=", "raw disk write"},
		{"git reset --hard", "hard git reset"},
		{"git clean -f", "force clean untracked files"},
		{"git clean -d", "force clean untracked files"},
		{"git checkout -- .", "discard working tree changes"},
		{"git restore .", "discard working tree changes"},
		{"git branch -d", "branch deletion"},
		{"git filter-branch", "history rewrite"},
		{"chmod -r 777", "broad permission change"},
		{"chown -r", "recursive ownership change"},
		{":(){", "fork bomb"},
		{"shred ", "secure file deletion"},
		{"truncate -s", "file truncation"},
	}
	for _, hp := range highPatterns {
		if strings.Contains(collapsed, hp.needle) {
			return RiskHigh, hp.reason
		}
	}
	if hasFindExec(collapsed) {
		return RiskHigh, "find with exec/delete"
	}
	if hasRecursiveForceRemove(collapsed) {
		return RiskHigh, "recursive force delete"
	}
	if hasWindowsRecursiveDelete(collapsed) {
		return RiskHigh, "windows recursive delete"
	}
	if reason := windowsHighRiskReason(collapsed); reason != "" {
		return RiskHigh, reason
	}
	if reason := unixHighRiskReason(collapsed); reason != "" {
		return RiskHigh, reason
	}
	if reason := remoteSubstitutionExecReason(collapsed); reason != "" {
		return RiskHigh, reason
	}
	if reason := opaqueExecutionReason(collapsed); reason != "" {
		return RiskHigh, reason
	}
	if hasForcePush(collapsed) {
		return RiskHigh, "force push"
	}
	if hasRemoteScriptFetch(collapsed) && pipesIntoShell(collapsed) {
		return RiskHigh, "piped remote script execution"
	}
	if hasRedirectOutsideWorkspace(collapsed) {
		return RiskHigh, "redirection outside workspace"
	}

	// Allow simple read-only pipelines (a | b | c) where NO other shell
	// metacharacters (;, &, >, <, `, $, (), {}, \n, ||) appear and every stage is RiskLow.
	if strings.Contains(trimmed, "|") && !strings.Contains(trimmed, "||") && !strings.ContainsAny(trimmed, ";&><`$(){}\n") {
		parts := strings.Split(trimmed, "|")
		allLow := len(parts) >= 2
		for _, part := range parts {
			seg := strings.TrimSpace(part)
			if seg == "" {
				allLow = false
				break
			}
			r, _ := ClassifyCommandRisk(seg)
			if r != RiskLow {
				allLow = false
				break
			}
		}
		if allLow {
			return RiskLow, "read-only pipeline"
		}
		return RiskMedium, "compound shell expression"
	}

	// Shell metacharacters prevent guaranteeing pure read-only execution.
	if strings.ContainsAny(trimmed, ";|&><`$(){}\n") {
		return RiskMedium, "compound shell expression"
	}

	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return RiskMedium, ""
	}
	bin := normalizeRiskBinName(fields[0])
	switch bin {
	case "ls", "dir", "pwd", "cat", "type", "head", "tail", "wc", "stat", "which", "where", "file", "echo", "printf", "uname", "ver",
		"nl", "cut", "tr", "uniq", "basename", "dirname", "realpath", "du", "df", "date", "whoami", "hostname", "jq", "diff", "findstr":
		return RiskLow, "read-only command"
	case "sort":
		for _, f := range fields[1:] {
			lf := strings.ToLower(f)
			if lf == "-o" || strings.HasPrefix(lf, "-o") || strings.HasPrefix(lf, "--output") {
				return RiskMedium, "sort writes output file"
			}
		}
		return RiskLow, "read-only sort"
	case "rg", "grep", "tree":
		if bin == "rg" && (strings.Contains(lower, "--pre") || strings.Contains(lower, "--search-zip") || strings.Contains(lower, " -z")) {
			return RiskMedium, "ripgrep preprocessor executes commands"
		}
		if bin == "tree" && strings.Contains(lower, " -o") {
			return RiskMedium, "tree writes output file"
		}
		return RiskLow, "read-only search"
	case "find":
		for _, f := range fields[1:] {
			switch strings.ToLower(f) {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return RiskHigh, "find with exec/delete"
			case "-fprint", "-fprint0", "-fprintf", "-fls":
				return RiskMedium, "find writes output file"
			}
		}
		return RiskLow, "read-only search"
	case "git":
		if len(fields) >= 2 {
			sub := strings.ToLower(fields[1])
			switch sub {
			case "status", "diff", "log", "show", "rev-parse", "blame", "ls-files", "ls-tree", "describe", "shortlog", "rev-list", "cat-file", "grep", "--version":
				if strings.Contains(lower, "--output") || strings.Contains(lower, "--ext-diff") {
					return RiskMedium, "git writes output or runs external diff"
				}
				return RiskLow, "read-only git query"
			case "branch":
				// Read-only only when listing/showing branches (no positional branch creation or delete/move/copy flags).
				readOnly := true
				for _, f := range fields[2:] {
					if !strings.HasPrefix(f, "-") {
						readOnly = false
						break
					}
					switch f {
					case "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--list", "--show-current", "--merged", "--no-merged", "--contains":
					default:
						readOnly = false
					}
				}
				if readOnly {
					return RiskLow, "read-only git branch query"
				}
			case "tag":
				if len(fields) == 2 || (len(fields) == 3 && (fields[2] == "-l" || fields[2] == "--list")) {
					return RiskLow, "read-only git tag list"
				}
			case "remote":
				if len(fields) == 2 || (len(fields) == 3 && (fields[2] == "-v" || fields[2] == "--verbose")) {
					return RiskLow, "read-only git remote list"
				}
			case "config":
				if len(fields) >= 3 && (fields[2] == "--get" || fields[2] == "--get-all" || fields[2] == "--list" || fields[2] == "-l") {
					return RiskLow, "read-only git config query"
				}
			}
		}
		return RiskMedium, "git mutation"
	case "go":
		if len(fields) >= 2 {
			switch fields[1] {
			case "version":
				return RiskLow, "read-only go inspection"
			case "env":
				for _, f := range fields[2:] {
					if f == "-w" || f == "-u" || strings.HasPrefix(f, "-w=") || strings.HasPrefix(f, "-u=") {
						return RiskMedium, "go env mutation"
					}
				}
				return RiskLow, "read-only go inspection"
			case "list", "doc":
				return RiskLow, "read-only go inspection"
			}
		}
		return RiskMedium, "go toolchain command"
	case "node", "npm", "npx", "python", "python3", "rustc", "cargo", "gh":
		if len(fields) == 2 && (fields[1] == "--version" || fields[1] == "-v" || fields[1] == "-V") {
			return RiskLow, "read-only version check"
		}
	}
	return RiskMedium, "workspace command"
}

// hasRecursiveForceRemove detects rm with both recursive and force flags in any
// spelling: -rf, -fr, -Rf, -r -f, --recursive --force, etc.
func hasRecursiveForceRemove(collapsed string) bool {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		for i, f := range fields {
			base := normalizeRiskBinName(f)
			if base != "rm" {
				continue
			}
			recursive, force := false, false
			for _, arg := range fields[i+1:] {
				switch {
				case arg == "--recursive":
					recursive = true
				case arg == "--force":
					force = true
				case strings.HasPrefix(arg, "--"):
				case strings.HasPrefix(arg, "-"):
					if strings.ContainsAny(arg, "r") {
						recursive = true
					}
					if strings.Contains(arg, "f") {
						force = true
					}
				}
			}
			if recursive && force {
				return true
			}
			// rm -r alone on broad targets is still dangerous.
			if recursive {
				for _, arg := range fields[i+1:] {
					if arg == "/" || arg == "~" || arg == "*" || arg == "." || arg == ".." || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "~") {
						return true
					}
				}
			}
		}
	}
	return false
}

func hasForcePush(collapsed string) bool {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		for i := 0; i+1 < len(fields); i++ {
			if normalizeRiskBinName(fields[i]) != "git" {
				continue
			}
			// Skip global options like -c k=v / -C dir.
			j := i + 1
			for j < len(fields) && strings.HasPrefix(fields[j], "-") {
				if fields[j] == "-c" || fields[j] == "-C" {
					j++
				}
				j++
			}
			if j >= len(fields) || fields[j] != "push" {
				continue
			}
			for _, arg := range fields[j+1:] {
				if arg == "-f" || strings.HasPrefix(arg, "--force") || arg == "--mirror" || arg == "--delete" || arg == "-d" ||
					(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "f")) ||
					strings.HasPrefix(arg, "+") || strings.HasPrefix(arg, ":") {
					return true
				}
			}
		}
	}
	return false
}

func pipesIntoShell(collapsed string) bool {
	segs := strings.Split(collapsed, "|")
	for _, seg := range segs[1:] {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		bin := normalizeRiskBinName(fields[0])
		if bin == "sudo" && len(fields) > 1 {
			bin = normalizeRiskBinName(fields[1])
		}
		if fam := canonicalInterpreter(bin); shellInterpreters[fam] || scriptInterpreters[fam] {
			return true
		}
	}
	return false
}

func splitShellSegments(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ';' || r == '&' || r == '|' || r == '\n' || r == '(' || r == ')' || r == '`'
	})
}

func hasFindExec(collapsed string) bool {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		for i, f := range fields {
			base := normalizeRiskBinName(f)
			if base != "find" {
				continue
			}
			for _, arg := range fields[i+1:] {
				switch arg {
				case "-exec", "-execdir", "-ok", "-okdir", "-delete":
					return true
				}
			}
		}
	}
	return false
}

func normalizeRiskBinName(tok string) string {
	b := strings.ToLower(strings.Trim(tok, `"'`))
	if idx := strings.LastIndexAny(b, `/\`); idx >= 0 {
		b = b[idx+1:]
	}
	return strings.TrimSuffix(b, ".exe")
}

func hasRemoteScriptFetch(collapsed string) bool {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		switch normalizeRiskBinName(fields[0]) {
		case "curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod":
			return true
		}
	}
	return false
}

func hasWindowsSlashFlag(arg string, flag byte) bool {
	if len(arg) < 2 || arg[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(arg[1:], "/") {
		if len(seg) == 1 && seg[0] == flag {
			return true
		}
	}
	return false
}

func hasWindowsRecursiveDelete(collapsed string) bool {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		bin := normalizeRiskBinName(fields[0])
		switch bin {
		case "rmdir", "rd", "del", "erase":
			for _, arg := range fields[1:] {
				if hasWindowsSlashFlag(arg, 's') {
					return true
				}
			}
		case "remove-item", "ri":
			recursive, force, broad := false, false, false
			for _, arg := range fields[1:] {
				switch {
				case arg == "-recurse" || arg == "-r":
					recursive = true
				case arg == "-force" || arg == "-f":
					force = true
				case arg == "/" || arg == `\` || arg == "~" || arg == "*" || arg == "." || arg == ".." ||
					strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, `\`) || strings.HasPrefix(arg, "~") ||
					(len(arg) >= 3 && arg[1] == ':' && (arg[2] == '\\' || arg[2] == '/')):
					broad = true
				}
			}
			if recursive && (force || broad) {
				return true
			}
		}
	}
	return false
}

func windowsHighRiskReason(collapsed string) string {
	for _, seg := range splitShellSegments(collapsed) {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		bin := normalizeRiskBinName(fields[0])
		switch bin {
		case "format":
			return "filesystem format"
		case "diskpart", "bcdedit":
			return "disk or boot configuration mutation"
		case "takeown", "icacls":
			return "windows acl/ownership mutation"
		case "runas":
			return "privilege escalation"
		case "reg":
			if len(fields) >= 2 && fields[1] == "delete" {
				return "windows registry deletion"
			}
		case "start-process":
			for i := 1; i+1 < len(fields); i++ {
				if fields[i] == "-verb" && fields[i+1] == "runas" {
					return "privilege escalation"
				}
			}
		case "powershell", "pwsh":
			for _, arg := range fields[1:] {
				if arg == "-enc" || arg == "-encodedcommand" || arg == "-e" || arg == "-ec" {
					return "encoded powershell execution"
				}
			}
		}
	}
	return ""
}

// hasRedirectOutsideWorkspace reports output redirection (>, >>, &>, 2>) whose
// target is an absolute, home-relative, or drive-letter path. Harmless sinks
// such as /dev/null, /dev/stdout, /dev/stderr and /dev/fd/N are allowed.
func hasRedirectOutsideWorkspace(collapsed string) bool {
	for i := 0; i < len(collapsed); i++ {
		if collapsed[i] != '>' {
			continue
		}
		j := i + 1
		for j < len(collapsed) && (collapsed[j] == '>' || collapsed[j] == '|' || collapsed[j] == ' ' || collapsed[j] == '\t') {
			j++
		}
		k := j
		for k < len(collapsed) && !strings.ContainsRune(" \t;&|()<>`\n", rune(collapsed[k])) {
			k++
		}
		target := strings.Trim(collapsed[j:k], `"'`)
		if target == "" {
			continue
		}
		i = k - 1
		if isOutsideWorkspacePath(target) && !isHarmlessSink(target) {
			return true
		}
	}
	return false
}

func isHarmlessSink(target string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "nul", "$null":
		return true
	}
	return strings.HasPrefix(target, "/dev/fd/")
}

// isOutsideWorkspacePath reports whether a (lowercased) path token is absolute,
// home-relative, or a Windows drive/UNC path.
func isOutsideWorkspacePath(p string) bool {
	if p == "" {
		return false
	}
	switch p[0] {
	case '/', '~', '\\':
		return true
	case '$':
		return strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}")
	}
	return len(p) >= 3 && p[0] >= 'a' && p[0] <= 'z' && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// sensitiveSystemPrefixes are absolute path roots whose mutation affects the
// machine rather than the workspace (checked against lowercased paths).
var sensitiveSystemPrefixes = []string{
	"/etc", "/usr", "/bin", "/sbin", "/lib", "/var", "/boot", "/dev", "/opt", "/sys", "/proc",
	"/system", "/library", "/applications", "/private", "/root", "c:\\windows", "c:/windows", "c:\\program files", "c:/program files",
}

// isSensitiveMutationTarget reports whether a path argument to rm/mv/cp/tee/chmod
// points at the filesystem root, the user's home directory, or a system directory.
func isSensitiveMutationTarget(p string) bool {
	p = strings.Trim(p, `"'`)
	if p == "" || strings.HasPrefix(p, "-") {
		return false
	}
	if p == "/" || p == "/*" || p == ".." || strings.HasPrefix(p, "../") {
		return true
	}
	if p[0] == '~' || strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}") {
		return true
	}
	for _, pre := range sensitiveSystemPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") || strings.HasPrefix(p, pre+`\`) {
			return true
		}
	}
	return false
}

// segmentCommand returns the effective program name and its arguments for one
// shell segment, skipping leading VAR=value assignments and transparent
// wrappers such as env, command, nohup, time, nice, exec and xargs.
func segmentCommand(seg string) (string, []string) {
	fields := strings.Fields(seg)
	i := 0
	for i < len(fields) {
		f := fields[i]
		if !strings.HasPrefix(f, "-") && strings.Contains(f, "=") && !strings.ContainsAny(f[:strings.Index(f, "=")], `/\"'`) {
			i++
			continue
		}
		switch normalizeRiskBinName(f) {
		case "env", "command", "builtin", "nohup", "time", "nice", "exec", "xargs", "stdbuf", "timeout":
			i++
			for i < len(fields) && strings.HasPrefix(fields[i], "-") {
				i++
			}
			// Skip numeric operands such as `timeout 30s` or `nice -n 10`.
			for i < len(fields) && fields[i] != "" && fields[i][0] >= '0' && fields[i][0] <= '9' {
				i++
			}
			continue
		}
		return normalizeRiskBinName(f), fields[i+1:]
	}
	return "", nil
}

func positionalArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// positionalArgsSkipping is positionalArgs that also drops the value following
// any flag in valueFlags (e.g. `kubectl -n prod delete` -> [delete]).
func positionalArgsSkipping(args []string, valueFlags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

var clusterCLIValueFlags = []string{
	"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server",
	"--token", "--as", "--as-group", "--request-timeout", "--kube-context", "--kube-apiserver", "--kube-token",
}

func hasAnyArg(args []string, wanted ...string) bool {
	for _, a := range args {
		for _, w := range wanted {
			if a == w || strings.HasPrefix(a, w+"=") {
				return true
			}
		}
	}
	return false
}

func firstPositional(args []string) string {
	if p := positionalArgs(args); len(p) > 0 {
		return p[0]
	}
	return ""
}

// gitSubcommand skips git global options (-C dir, -c k=v, --git-dir=...) and
// returns the subcommand with its arguments.
func gitSubcommand(args []string) (string, []string) {
	j := 0
	for j < len(args) && strings.HasPrefix(args[j], "-") {
		if args[j] == "-c" || args[j] == "-C" || args[j] == "--git-dir" || args[j] == "--work-tree" || args[j] == "--namespace" {
			j++
		}
		j++
	}
	if j >= len(args) {
		return "", nil
	}
	return args[j], args[j+1:]
}

// unixHighRiskReason flags POSIX/macOS commands whose blast radius extends
// beyond the workspace or that publish/destroy remote state: power control,
// mass process kills, service mutation, permission changes outside the
// workspace, deletes/moves of system or home paths, git history rewrite (plain
// git push is allowed; force push is handled by hasForcePush),
// package publishing, container/cluster/infrastructure teardown, and
// destructive SQL. collapsed must already be lowercased.
func unixHighRiskReason(collapsed string) string {
	segs := splitShellSegments(collapsed)
	dbClient := false
	for _, seg := range segs {
		bin, _ := segmentCommand(seg)
		switch bin {
		case "psql", "mysql", "mariadb", "sqlite3", "sqlcmd", "clickhouse-client", "cockroach", "mongo", "mongosh", "redis-cli":
			dbClient = true
		}
	}
	if dbClient {
		for _, needle := range []string{"drop database", "drop table", "drop schema", "truncate table", "dropdatabase(", ".drop(", "flushall", "flushdb"} {
			if strings.Contains(collapsed, needle) {
				return "destructive database statement"
			}
		}
	}
	for _, seg := range segs {
		bin, args := segmentCommand(seg)
		pos := positionalArgs(args)
		sub := firstPositional(args)
		if reason := nestedShellHighRiskReason(bin, args); reason != "" {
			return reason
		}
		switch bin {
		case "shutdown", "reboot", "halt", "poweroff":
			return "system power control"
		case "init", "telinit":
			if sub == "0" || sub == "6" {
				return "system power control"
			}
		case "killall", "pkill":
			return "mass process kill"
		case "kill":
			// `kill -9 -1` / `kill -- -1` target every process the user owns.
			if len(args) > 1 && args[len(args)-1] == "-1" {
				return "kill all processes"
			}
		case "systemctl", "service":
			for _, a := range pos {
				switch a {
				case "stop", "disable", "mask", "kill", "poweroff", "reboot", "halt", "isolate":
					return "system service mutation"
				}
			}
		case "launchctl":
			switch sub {
			case "unload", "bootout", "disable", "remove", "kill", "stop":
				return "system service mutation"
			}
		case "crontab":
			if hasAnyArg(args, "-r") {
				return "crontab removal"
			}
		case "su", "pkexec":
			return "privilege escalation"
		case "chmod", "chown", "chgrp", "chflags", "xattr":
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "permission change outside workspace"
				}
			}
		case "rm", "rmdir", "unlink", "srm":
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "delete outside workspace"
				}
			}
		case "mv", "cp", "ln", "rsync", "install":
			if bin == "rsync" && hasAnyArg(args, "--delete", "--delete-after", "--delete-before", "--delete-during", "--remove-source-files") {
				return "rsync with delete"
			}
			// cp/rsync/ln/install only overwrite their destination; mv also removes its source.
			check := pos
			if bin != "mv" && len(pos) > 0 {
				check = pos[len(pos)-1:]
			}
			for _, p := range check {
				if isSensitiveMutationTarget(p) {
					return "move or overwrite outside workspace"
				}
			}
		case "tee":
			for _, p := range pos {
				if isOutsideWorkspacePath(p) && !isHarmlessSink(p) {
					return "write outside workspace"
				}
			}
		case "git":
			gsub, gargs := gitSubcommand(args)
			switch gsub {
			case "rebase":
				return "git history rewrite"
			case "commit":
				if hasAnyArg(gargs, "--amend") {
					return "git history rewrite"
				}
			case "stash":
				if s := firstPositional(gargs); s == "drop" || s == "clear" {
					return "discard stashed changes"
				}
			case "update-ref":
				if hasAnyArg(gargs, "-d", "--delete") {
					return "git ref deletion"
				}
			case "reflog":
				if s := firstPositional(gargs); s == "expire" || s == "delete" {
					return "git reflog rewrite"
				}
			case "gc", "prune":
				if hasAnyArg(gargs, "--prune") && (strings.Contains(seg, "--prune=now") || strings.Contains(seg, "--prune=all")) || gsub == "prune" {
					return "git object pruning"
				}
			case "checkout":
				if hasAnyArg(gargs, "-f", "--force") || (len(gargs) == 1 && gargs[0] == ".") {
					return "discard working tree changes"
				}
			case "switch":
				if hasAnyArg(gargs, "-f", "--force", "--discard-changes") {
					return "discard working tree changes"
				}
			case "restore":
				for _, p := range positionalArgs(gargs) {
					if p == "." || p == ":/" || p == "*" {
						return "discard working tree changes"
					}
				}
			case "filter-repo", "replace":
				return "git history rewrite"
			case "worktree":
				if s := firstPositional(gargs); s == "remove" && hasAnyArg(gargs, "-f", "--force") {
					return "force remove worktree"
				}
			}
		case "npm", "pnpm", "yarn", "bun":
			if bin == "yarn" && sub == "npm" && len(pos) >= 2 {
				sub = pos[1] // yarn berry: `yarn npm publish`
			}
			switch sub {
			case "publish", "unpublish", "deprecate", "dist-tag", "owner":
				return "package publishing"
			}
		case "cargo":
			if sub == "publish" || sub == "yank" || sub == "owner" {
				return "package publishing"
			}
		case "twine", "gem", "poetry", "flit", "hatch", "uv":
			if sub == "upload" || sub == "push" || sub == "publish" || sub == "yank" {
				return "package publishing"
			}
		case "gh":
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "release create", "release delete", "release upload", "release edit",
					"repo delete", "repo archive", "repo rename", "repo edit",
					"pr merge", "secret set", "secret delete", "variable set", "variable delete", "workflow run":
					return "github remote mutation"
				}
			}
			if sub == "api" && hasAnyArg(args, "-x", "--method") && !strings.Contains(seg, "-x get") && !strings.Contains(seg, "--method get") && !strings.Contains(seg, "--method=get") {
				return "github api mutation"
			}
		case "docker", "podman", "nerdctl":
			if len(pos) >= 1 {
				switch pos[0] {
				case "push", "rmi":
					return "container registry/image mutation"
				case "rm":
					if hasAnyArg(args, "-f", "--force", "-v", "--volumes") {
						return "force remove containers"
					}
				}
			}
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "system prune", "image prune", "volume prune", "volume rm", "container prune", "network prune", "builder prune", "image rm":
					return "container resource deletion"
				}
			}
		case "kubectl", "oc":
			pos = positionalArgsSkipping(args, clusterCLIValueFlags...)
			sub = ""
			if len(pos) > 0 {
				sub = pos[0]
			}
			switch sub {
			case "delete", "apply", "replace", "patch", "drain", "scale", "cordon", "taint", "edit", "set", "create":
				return "cluster mutation"
			case "rollout":
				// status / history are read-only queries; restart, undo, pause,
				// resume (and anything unrecognised) change the deployment.
				if len(pos) < 2 || (pos[1] != "status" && pos[1] != "history") {
					return "cluster mutation"
				}
			}
		case "helm":
			if p := positionalArgsSkipping(args, clusterCLIValueFlags...); len(p) > 0 {
				sub = p[0]
			}
			switch sub {
			case "install", "upgrade", "uninstall", "delete", "rollback":
				return "cluster mutation"
			}
		case "terraform", "tofu", "pulumi", "cdk":
			switch sub {
			case "apply", "destroy", "import", "taint", "up", "deploy", "state":
				return "infrastructure mutation"
			}
		case "aws", "gcloud", "az":
			for _, p := range pos {
				if strings.HasPrefix(p, "delete") || strings.HasPrefix(p, "remove") || strings.HasPrefix(p, "terminate") || p == "rb" || p == "rm" || p == "deploy" {
					return "cloud resource mutation"
				}
			}
		case "dropdb", "dropuser":
			return "destructive database statement"
		case "diskutil":
			switch sub {
			case "erasedisk", "erasevolume", "partitiondisk", "zerodisk", "randomdisk", "unmountdisk", "secureerase":
				return "disk mutation"
			}
		case "fdisk", "sfdisk", "parted", "wipefs":
			return "disk mutation"
		case "csrutil", "spctl", "nvram", "defaults":
			if bin != "defaults" || sub == "delete" || sub == "write" {
				return "system configuration mutation"
			}
		}
	}
	return ""
}

// remoteSubstitutionExecReason flags remote scripts executed through process or
// command substitution, e.g. `bash <(curl ...)`, `sh -c "$(curl ...)"`,
// `eval "$(wget -qO- ...)"` or `source <(curl ...)`.
func remoteSubstitutionExecReason(collapsed string) string {
	if !hasRemoteScriptFetch(collapsed) {
		return ""
	}
	substituted := false
	for _, fetch := range []string{"curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod"} {
		for _, open := range []string{"<(", "$(", "`", "\"$(", "<( ", "$( "} {
			if strings.Contains(collapsed, open+fetch) {
				substituted = true
			}
		}
	}
	if !substituted {
		return ""
	}
	for _, seg := range splitShellSegments(collapsed) {
		bin, _ := segmentCommand(seg)
		if fam := canonicalInterpreter(bin); fam == "eval" || fam == "source" || fam == "." || shellInterpreters[fam] || scriptInterpreters[fam] {
			return "remote script execution via substitution"
		}
	}
	return ""
}

// collapseShellWhitespace normalizes a lowercased command for pattern checks:
// runs of spaces/tabs collapse to one space so "rm  -rf" cannot dodge substring
// checks, but newlines are kept because the shell treats them as statement
// separators (splitShellSegments splits on them). Backslash-newline line
// continuations are joined first, exactly as the shell does.
func collapseShellWhitespace(lower string) string {
	lower = strings.ReplaceAll(lower, "\r\n", "\n")
	lower = strings.ReplaceAll(lower, "\r", "\n")
	// The shell deletes backslash-newline entirely, so "git pu\<nl>sh" is "git push".
	lower = strings.ReplaceAll(lower, "\\\n", "")
	var lines []string
	for _, line := range strings.Split(lower, "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			lines = append(lines, strings.Join(f, " "))
		}
	}
	return strings.Join(lines, "\n")
}

var shellInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"ash": true, "yash": true, "nu": true, "xonsh": true, "elvish": true,
}

// scriptInterpreters holds canonical (see canonicalInterpreter) interpreter families.
var scriptInterpreters = map[string]bool{
	"python": true, "perl": true, "ruby": true, "node": true, "deno": true, "bun": true, "php": true, "lua": true,
	"osascript": true, "pwsh": true, "cmd": true, "iex": true, "invoke-expression": true, "rscript": true, "julia": true, "tclsh": true,
}

// nestedShellHighRiskReason re-classifies the command string handed to a nested
// shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`) so quoting cannot hide a
// high-risk command from the segment rules.
func nestedShellHighRiskReason(bin string, args []string) string {
	var inner []string
	switch {
	case bin == "eval":
		inner = args
	case shellInterpreters[canonicalInterpreter(bin)]:
		for i, a := range args {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
				inner = args[i+1:]
				break
			}
		}
	}
	if len(inner) == 0 {
		return ""
	}
	text := strings.NewReplacer(`"`, " ", "'", " ").Replace(strings.Join(inner, " "))
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if r, why := ClassifyCommandRisk(text); r == RiskHigh {
		return "nested shell: " + why
	}
	return ""
}

// isBareInterpreter reports whether fields invoke a shell or script interpreter
// without a script file, i.e. the program text comes from stdin, a heredoc or a
// here-string (`sh`, `bash -s -- x`, `python3 - <<eof`, `node < /dev/stdin`).
func isBareInterpreter(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	i := 0
	if b := normalizeRiskBinName(fields[0]); b == "sudo" || b == "env" || b == "command" || b == "exec" {
		i = 1
	}
	if i >= len(fields) {
		return false
	}
	bin := canonicalInterpreter(normalizeRiskBinName(fields[i]))
	if !shellInterpreters[bin] && !scriptInterpreters[bin] {
		return false
	}
	args := fields[i+1:]
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case a == "--" || a == "-" || a == "-s":
			return true
		case a == "<" || a == "<<" || a == "<<<" || a == "<<-":
			j++ // the redirect operand is not a script argument
		case strings.HasPrefix(a, "<"), strings.HasPrefix(a, "-"):
		default:
			return false // a script path, or the code operand of -c / -e
		}
	}
	return true
}

// opaqueExecutionReason flags shell syntax whose executed program cannot be
// determined statically and therefore must not run without approval: a command
// name taken from a variable or command substitution (`$CMD args`,
// `$(which x) ...`), and program text piped or redirected into a bare shell or
// interpreter (`base64 -d | sh`, `python3 <<eof ... eof`, `bash < /dev/stdin`).
func opaqueExecutionReason(collapsed string) string {
	// Single-quoted text is literal to the shell (`sed '1d;$d'`), so it cannot
	// produce a variable command name; blank it before looking for one.
	for _, seg := range splitShellSegments(blankSingleQuoted(collapsed)) {
		if bin, _ := segmentCommand(seg); strings.HasPrefix(bin, "$") {
			return "command name from variable or substitution"
		}
	}
	for _, seg := range splitShellSegments(collapsed) {
		bin, args := segmentCommand(seg)
		if hasInlineProgram(bin, args) {
			return "inline interpreter code"
		}
	}
	if reason := awkSedExecReason(collapsed); reason != "" {
		return reason
	}
	splitStatements := func(r rune) bool { return r == '\n' || r == ';' || r == '&' }
	for idx, stage := range strings.Split(collapsed, "|") {
		for li, stmt := range strings.FieldsFunc(stage, splitStatements) {
			if !isBareInterpreter(strings.Fields(stmt)) {
				continue
			}
			// The first statement of every stage after a '|' reads the previous stage's output.
			if idx > 0 && li == 0 {
				return "program piped into interpreter"
			}
			if strings.Contains(stmt, "<") {
				return "program redirected into interpreter"
			}
		}
	}
	return ""
}

// hasInlineProgram reports whether an interpreter is given its program text on
// the command line (`python3 -c`, `node -e/-p`, `perl -pe`, `ruby -e`, `php -r`,
// `deno eval`, `pwsh -command`, `cmd /c`, ...). That code can do anything the
// interpreter can, and the classifier cannot verify it, so it needs approval.
// Only options before the first positional argument are considered: anything
// after a script path belongs to the script.
func hasInlineProgram(bin string, args []string) bool {
	bin = canonicalInterpreter(bin)
	// Environment/package runners (`uv run python -c`, `npx node -e`,
	// `conda run -n x python -c`) forward to the interpreter named after them.
	if inlineRunners[bin] {
		for i, a := range args {
			if b := canonicalInterpreter(normalizeRiskBinName(a)); b != bin && inlineInterpreters[b] {
				return hasInlineProgram(b, args[i+1:])
			}
		}
		return false
	}
	if bin == "deno" && firstPositional(args) == "eval" {
		return true
	}
	if bin == "cmd" {
		return hasAnyArg(args, "/c", "/k", "/r")
	}
	if bin == "python" {
		return pythonHasInlineProgram(args)
	}
	valueFlags := interpreterValueFlags[bin]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return false // script path / stdin / end of options: the rest belongs to the program
		}
		long := strings.HasPrefix(a, "--")
		short := strings.TrimPrefix(a, "-")
		switch bin {
		case "node", "bun":
			// Also the attached form (`-e"code"`, `-pcode`).
			if (!long && (strings.HasPrefix(short, "e") || strings.HasPrefix(short, "p"))) ||
				strings.HasPrefix(a, "--eval") || strings.HasPrefix(a, "--print") {
				return true
			}
		case "perl", "ruby":
			// -e/-E (lowercased), possibly bundled: -e, -ne, -pe, -lane. Options
			// that take an attached value (-i.ext, -mmodule, -d:mod, -rlib) are skipped.
			if !long && short != "" && !strings.ContainsRune("imdrx", rune(short[0])) && strings.Contains(short, "e") {
				return true
			}
		case "php":
			// -r code, -B/-R/-E begin/per-line/end code (lowercased).
			// Attached code is accepted too (`-r'echo 1;'`).
			if !long && short != "" && strings.ContainsRune("rbe", rune(short[0])) {
				return true
			}
		case "lua", "osascript", "rscript", "julia", "tclsh", "elixir", "erl":
			if (!long && strings.HasPrefix(short, "e")) || strings.HasPrefix(a, "--eval") {
				return true
			}
		case "pwsh":
			// PowerShell accepts any unambiguous prefix of a parameter name
			// (-c, -com, -Command, -CommandWithArgs, -cwa); be conservative.
			if !long && short != "" && (strings.HasPrefix("command", short) || strings.HasPrefix("commandwithargs", short) || short == "cwa") {
				return true
			}
		case "nu", "xonsh", "elvish":
			// Not POSIX shells: their -c text cannot be re-parsed with shell rules.
			if (!long && strings.HasPrefix(short, "c")) || a == "--commands" || a == "--command" {
				return true
			}
		case "tsx", "ts-node", "esno", "r", "racket", "scala", "kotlin", "kotlinc", "groovy", "clojure", "clj", "bb",
			"guile", "sbcl", "ghc", "runghc", "runhaskell", "swift", "crystal", "nim", "ocaml", "jshell":
			switch a {
			case "-p", "-c", "--eval", "-eval", "--exec", "-exec", "--expression", "--print", "-expr":
				return true
			}
			if !long && strings.HasPrefix(short, "e") { // -e and attached -e'code'
				return true
			}
		}
		// Skip the separate value of an option that takes one (`python -X dev -c`,
		// `node -r dotenv/config -e`, `pwsh -ExecutionPolicy Bypass -Command`).
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.Contains(a, "=") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
		}
	}
	return false
}

// interpreterValueFlags lists (lowercased) options whose value is a separate
// argument, per canonical interpreter, so the value is not mistaken for a script.
var interpreterValueFlags = map[string][]string{
	"node": {"-r", "--require", "--import", "--loader", "--experimental-loader", "-c", "--conditions", "--env-file", "--title", "--input-type"},
	"bun":  {"-r", "--preload", "--cwd", "--env-file", "--config", "-c"},
	"ruby": {"-i", "-c", "-r", "-x"},
	"perl": {"-i"},
	"php":  {"-c", "-d", "-z"},
	"lua":  {"-l"},
	"pwsh": {"-executionpolicy", "-ep", "-ex", "-workingdirectory", "-wd", "-configurationname", "-config",
		"-outputformat", "-of", "-o", "-inputformat", "-if", "-windowstyle", "-w", "-settingsfile", "-settings", "-version", "-v"},
}

// versionedInterpreterRE matches interpreter executables with an optional
// version and build suffix: python3.13, python3.13t, pythonw, py, pypy3.10,
// ruby3.3, perl5.38, php8.3, lua5.4, luajit2.1, node22, bash5, pwsh-preview,
// python3.12-dbg, python3.11-intel64.
var versionedInterpreterRE = regexp.MustCompile(`^(python|pypy|py|ruby|perl|php|luajit|lua|nodejs|node|bun|deno|bash|zsh|ksh|mksh|dash|fish|tcsh|csh|sh|tclsh|julia|pwsh|powershell|osascript|rscript|elixir|erl)(w)?([0-9][0-9.]*[a-z]?)?(-(dbg|debug|preview|lts|intel64|arm64|x86_64|universal2))?$`)

// canonicalInterpreter maps an executable name to its interpreter family
// ("python", "node", "ruby", "perl", "php", "lua", "pwsh", "bash", ...).
// Unrecognised names are returned unchanged.
func canonicalInterpreter(bin string) string {
	if m := versionedInterpreterRE.FindStringSubmatch(bin); m != nil {
		switch fam := m[1]; fam {
		case "python", "pypy", "py":
			return "python"
		case "nodejs":
			return "node"
		case "luajit":
			return "lua"
		case "mksh":
			return "ksh"
		case "powershell":
			return "pwsh"
		default:
			return fam
		}
	}
	// Alternative implementations and shells around the same languages
	// (ipython, graalpython, micropython, jruby, truffleruby).
	switch {
	case strings.Contains(bin, "python") && !strings.HasSuffix(bin, "-config"):
		return "python"
	case strings.HasSuffix(bin, "ruby"):
		return "ruby"
	}
	return bin
}

// awkSedExecReason flags awk programs that spawn commands (system(), piping to
// or from a command) and GNU sed's `e` command / `s///e` flag, which execute
// shell commands from otherwise ordinary text-processing calls.
func awkSedExecReason(collapsed string) string {
	for _, seg := range splitShellSegments(collapsed) {
		bin, args := segmentCommand(seg)
		switch bin {
		case "awk", "gawk", "mawk", "nawk", "busybox":
			if bin == "busybox" && firstPositional(args) != "awk" {
				continue
			}
			if strings.Contains(collapsed, "system(") || strings.Contains(collapsed, "|&") ||
				strings.Contains(collapsed, `| "`) || strings.Contains(collapsed, `|"`) || strings.Contains(collapsed, "| getline") || strings.Contains(collapsed, `" |`) {
				return "awk executes shell commands"
			}
		case "sed", "gsed":
			// Scripts may contain spaces or ';' (which splitShellSegments and
			// strings.Fields cut apart), so check every unquoted arg as well as
			// every quoted string in the whole command, command by command.
			candidates := append([]string{}, args...)
			candidates = append(candidates, quotedStrings(collapsed)...)
			for _, c := range candidates {
				for _, cmd := range strings.FieldsFunc(strings.Trim(c, `"'`), func(r rune) bool { return r == ';' || r == '\n' }) {
					if sedScriptExecutes(strings.TrimSpace(cmd)) {
						return "sed executes shell commands"
					}
				}
			}
		}
	}
	return ""
}

// sedScriptExecutes detects the GNU sed `e` command and the `e` flag of `s`.
func sedScriptExecutes(script string) bool {
	if script == "" || strings.HasPrefix(script, "-") {
		return false
	}
	script = strings.TrimSpace(stripSedAddress(script))
	if script == "e" || strings.HasPrefix(script, "e ") {
		return true
	}
	if len(script) < 4 || script[0] != 's' {
		return false
	}
	delim := script[1]
	if delim == '\\' || delim == '\n' || delim == ' ' {
		return false
	}
	parts := strings.Split(script[2:], string(delim))
	if len(parts) < 3 {
		return false
	}
	flags := parts[len(parts)-1]
	for _, r := range flags {
		switch {
		case r == 'e':
			return true
		case r == 'g' || r == 'p' || r == 'i' || r == 'm' || (r >= '0' && r <= '9'):
		default:
			return false // e.g. a `w file` flag; stop before reading the filename
		}
	}
	return false
}

// quotedStrings returns the contents of every '...' and "..." span in s.
func quotedStrings(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		q := s[i]
		if q != '\'' && q != '"' {
			continue
		}
		end := strings.IndexByte(s[i+1:], q)
		if end < 0 {
			break
		}
		out = append(out, s[i+1:i+1+end])
		i += end + 1
	}
	return out
}

// stripSedAddress removes a leading sed address (`12`, `$`, `1,5`, `/re/`,
// `\%re%`, `addr!`) so the command letter that follows can be inspected.
func stripSedAddress(script string) string {
	for i := 0; i < 2; i++ { // at most "addr1,addr2"
		switch {
		case script == "":
			return script
		case script[0] == '/':
			end := strings.IndexByte(script[1:], '/')
			if end < 0 {
				return script
			}
			script = script[end+2:]
		case script[0] == '\\' && len(script) > 2:
			end := strings.IndexByte(script[2:], script[1])
			if end < 0 {
				return script
			}
			script = script[end+3:]
		default:
			script = strings.TrimLeft(script, "0123456789$~+")
		}
		if !strings.HasPrefix(script, ",") {
			break
		}
		script = script[1:]
	}
	return strings.TrimLeft(script, "! ")
}

// blankSingleQuoted replaces the contents of '...' spans with spaces (keeping
// the quotes) so shell metacharacters inside them are not treated as syntax.
func blankSingleQuoted(s string) string {
	b := []byte(s)
	in := false
	for i := range b {
		if b[i] == '\'' {
			in = !in
			continue
		}
		if in {
			b[i] = ' '
		}
	}
	return string(b)
}

var inlineRunners = map[string]bool{
	"uv": true, "uvx": true, "poetry": true, "pipenv": true, "pdm": true, "rye": true, "hatch": true, "conda": true,
	"mamba": true, "micromamba": true, "pixi": true, "mise": true, "asdf": true, "npx": true, "bunx": true, "pnpx": true,
	"pnpm": true, "yarn": true, "npm": true, "dotenv": true, "direnv": true, "nix-shell": true,
}

var inlineInterpreters = map[string]bool{
	"nu": true, "xonsh": true, "elvish": true,
	"tsx": true, "ts-node": true, "esno": true, "r": true, "racket": true, "scala": true, "kotlin": true, "groovy": true,
	"clojure": true, "clj": true, "bb": true, "guile": true, "sbcl": true, "ghc": true, "runghc": true, "swift": true,
	"python": true, "node": true, "bun": true, "deno": true, "perl": true, "ruby": true, "php": true, "lua": true,
	"osascript": true, "rscript": true, "julia": true, "tclsh": true, "elixir": true, "erl": true, "pwsh": true, "cmd": true,
}

// pythonHasInlineProgram parses CPython's command line the way the interpreter
// does and reports whether program text is supplied with -c, including the
// bundled and attached forms (`-c code`, `-ccode`, `-c"code"`, `-Ic code`,
// `-bbc code`). Options that cannot be resolved with certainty count as inline
// code so they go to approval. Arguments are lowercased by the classifier, so
// -X (takes a value) and -x (flag) are indistinguishable and handled
// conservatively.
var pyLauncherSelectorRE = regexp.MustCompile(`^([0-9]+(\.[0-9]+)*t?(-(32|64|arm64))?|v:[a-z0-9./_-]+)$`)

func pythonHasInlineProgram(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-" || a == "--" || !strings.HasPrefix(a, "-"):
			return false // stdin, end of options, or a script path: the rest is program argv
		case strings.HasPrefix(a, "--"):
			switch {
			case a == "--check-hash-based-pycs":
				i++
			case strings.HasPrefix(a, "--check-hash-based-pycs="), a == "--version", strings.HasPrefix(a, "--help"):
			default:
				return true // unknown long option: cannot be sure how it is parsed
			}
			continue
		}
		bundle := a[1:]
		if pyLauncherSelectorRE.MatchString(bundle) {
			continue // Windows `py` launcher version selector: -3, -3.13, -3.13-64, -V:3.13
		}
	opts:
		for j := 0; j < len(bundle); j++ {
			switch ch := bundle[j]; {
			case ch == 'c':
				return true
			case ch == 'm':
				return false // -m module: everything after belongs to the module
			case ch == 'w': // -W arg
				if j+1 == len(bundle) && i+1 < len(args) {
					i++
				}
				break opts
			case ch == 'x': // -X arg or the -x flag
				rest := bundle[j+1:]
				if rest != "" {
					if strings.ContainsRune(rest, 'c') {
						return true // could be "-x" followed by a bundled "-c"
					}
					break opts // attached -X value (-Xdev, -Xutf8)
				}
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++ // separate -X value; if it was really -x this skips a script name, which is conservative
				}
				break opts
			case strings.IndexByte("bdehiopqrsuv?", ch) >= 0:
				// flags without a value (lowercased b/B d E h i/I O P q R s/S u v/V ?)
			default:
				return true // unknown option: require approval
			}
		}
	}
	return false
}
