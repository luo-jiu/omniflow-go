package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

type command struct {
	Name     string
	Summary  string
	Usage    string
	Flags    []string
	Examples []string
	Run      func(args []string) error
	Children map[string]*command
}

type helpOptions struct {
	showExamples     bool
	examplesExplicit bool
}

type App struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	root   *command
}

func NewApp(stdout, stderr io.Writer) *App {
	app := &App{
		stdin:  os.Stdin,
		stdout: stdout,
		stderr: stderr,
	}
	app.root = app.buildCommandTree()
	return app
}

func Run(args []string, stdout, stderr io.Writer) int {
	return NewApp(stdout, stderr).Run(args)
}

func (a *App) Run(args []string) int {
	if len(args) == 0 {
		a.printCommandHelpTo(a.root, a.stderr, resolvedHelpOptions(a.root, helpOptions{}))
		return 1
	}

	if args[0] == "help" {
		return a.runHelp(args[1:])
	}

	current := a.root
	remaining := args
	for {
		if len(remaining) == 0 {
			if current.Run == nil {
				a.printCommandHelpTo(current, a.stderr, resolvedHelpOptions(current, helpOptions{}))
				return 1
			}
			if err := current.Run(nil); err != nil {
				return a.failErr(err)
			}
			return 0
		}

		if isHelpFlag(remaining[0]) {
			opts, err := parseHelpOptions(remaining[1:])
			if err != nil {
				return a.failErr(err)
			}
			a.printCommandHelpTo(current, a.stdout, resolvedHelpOptions(current, opts))
			return 0
		}

		// Leaf command: forward all remaining args to the handler.
		if len(current.Children) == 0 {
			if current.Run == nil {
				a.failf("command is not executable: %s", strings.TrimSpace(current.Name))
				return 1
			}
			if err := current.Run(remaining); err != nil {
				return a.failErr(err)
			}
			return 0
		}

		next, ok := current.Children[remaining[0]]
		if !ok {
			if current == a.root {
				a.failf("unknown command: %s", remaining[0])
			} else {
				a.failf("unknown %s command: %s", current.Name, remaining[0])
			}
			a.printCommandHelpTo(current, a.stderr, resolvedHelpOptions(current, helpOptions{}))
			return 1
		}

		current = next
		remaining = remaining[1:]
	}
}

func (a *App) runHelp(tokens []string) int {
	path, optionTokens, err := splitHelpPathAndOptions(tokens)
	if err != nil {
		return a.failErr(err)
	}

	current := a.root
	for _, token := range path {
		next, ok := current.Children[token]
		if !ok {
			a.failf("unknown command path: %s", strings.Join(path, " "))
			a.printCommandHelpTo(a.root, a.stderr, resolvedHelpOptions(a.root, helpOptions{}))
			return 1
		}
		current = next
	}

	opts, err := parseHelpOptions(optionTokens)
	if err != nil {
		return a.failErr(err)
	}
	a.printCommandHelpTo(current, a.stdout, resolvedHelpOptions(current, opts))
	return 0
}

func (a *App) buildCommandTree() *command {
	root := &command{
		Name:    "command",
		Summary: "OmniFlow CLI",
		Usage:   "of <command> [subcommand] [flags]",
		Examples: []string{
			"of help",
			"of help fs",
			"of help fs mkdir --examples",
			"of health",
			"of auth login --username demo --password-stdin < /path/to/password-file",
		},
		Children: map[string]*command{},
	}

	root.Children["tag"] = a.buildTagCommands()

	root.Children["health"] = &command{
		Name:    "health",
		Summary: "Check service health status",
		Usage:   "of health [--base-url <url>] [--json]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of health",
			"of health --json",
		},
		Run: a.runHealth,
	}

	auth := &command{
		Name:     "auth",
		Summary:  "Authentication commands",
		Usage:    "of auth <login|status|whoami|logout> [flags]",
		Children: map[string]*command{},
	}
	auth.Children["login"] = &command{
		Name:    "login",
		Summary: "Login with username and password",
		Usage:   "of auth login --username <name> (--password <value>|--password-stdin) [--base-url <url>] [--json]",
		Flags: []string{
			"--username <name>   login username (required)",
			"--password <value>  login password",
			"--password-stdin    read the password from the first line of standard input",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of auth login --username demo --password-stdin < /path/to/password-file",
			"of auth login --username demo --password-stdin --json < /path/to/password-file",
		},
		Run: a.runAuthLogin,
	}
	auth.Children["status"] = &command{
		Name:    "status",
		Summary: "Check whether current local session is still valid",
		Usage:   "of auth status [--base-url <url>] [--json]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of auth status",
			"of auth status --json",
		},
		Run: a.runAuthStatus,
	}
	auth.Children["whoami"] = &command{
		Name:    "whoami",
		Summary: "Get current user information with local session",
		Usage:   "of auth whoami [--base-url <url>] [--json]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of auth whoami",
			"of auth whoami --json",
		},
		Run: a.runAuthWhoAmI,
	}
	auth.Children["logout"] = &command{
		Name:    "logout",
		Summary: "Logout current local session",
		Usage:   "of auth logout [--base-url <url>] [--dry-run]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
		},
		Examples: []string{
			"of auth logout",
			"of auth logout --dry-run",
		},
		Run: a.runAuthLogout,
	}
	root.Children["auth"] = auth

	lib := &command{
		Name:     "lib",
		Summary:  "Library commands",
		Usage:    "of lib <ls|get|tree-revision> [flags]",
		Children: map[string]*command{},
	}
	lib.Children["ls"] = &command{
		Name:    "ls",
		Summary: "List libraries of current user",
		Usage:   "of lib ls [--last-id <id>] [--size <n>] [--base-url <url>] [--json]",
		Flags: []string{
			"--last-id <id>      pagination cursor",
			"--size <n>          page size",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of lib ls --size 20",
			"of lib ls --last-id 100 --size 20 --json",
		},
		Run: a.runLibraryList,
	}
	root.Children["lib"] = lib
	lib.Children["get"] = &command{
		Name:    "get",
		Summary: "按 ID 查询资料库摘要",
		Usage:   "of lib get --library-id <id> [flags]",
		Flags:   []string{"--library-id <id> required library ID", "--base-url <url> API base URL", "--json JSON output"},
		Run:     func(args []string) error { return a.runLibraryRead("get", args) },
	}
	lib.Children["tree-revision"] = &command{
		Name:     "tree-revision",
		Summary:  "查看目录树与文件标签的变更版本",
		Usage:    "of lib tree-revision --library-id <id> [flags]",
		Flags:    lib.Children["get"].Flags,
		Examples: []string{"of lib tree-revision --library-id 3 --json"},
		Run:      func(args []string) error { return a.runLibraryRead("tree-revision", args) },
	}

	fs := &command{
		Name:     "fs",
		Summary:  "File system commands",
		Usage:    "of fs <mkdir|read|write|cp|copy-tasks|rename|rename-batch|rename-status|configure|mv|rm|ls|search|tags|tags-update|archive|recycle|path> [flags]",
		Children: map[string]*command{},
	}
	fs.Children["mkdir"] = &command{
		Name:    "mkdir",
		Summary: "Create a directory node",
		Usage:   "of fs mkdir --library-id <id> --name <name> [--parent-id <id>|--parent-path </a/b>] [--conflict-policy <error|auto_rename>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--name <name>       directory name (required)",
			"--parent-id <id>    parent node id, defaults to root",
			"--parent-path <p>   parent path from root",
			"--conflict-policy   name conflict strategy: error or auto_rename",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs mkdir --library-id 1 --name docs",
			"of fs mkdir --library-id 1 --parent-path /docs --name chapter-1",
			"of fs mkdir --library-id 1 --name docs --conflict-policy auto_rename",
			"of fs mkdir --library-id 1 --name docs --dry-run --json",
			"of fs mkdir --library-id 1 --parent-id 100 --name chapter-1 --json",
		},
		Run: a.runFSMkdir,
	}
	fs.Children["read"] = &command{
		Name: "read", Summary: "读取资料库中不超过 8 MiB 的 UTF-8 文本",
		Usage: "of fs read --library-id <id> (--node-id <id>|--path </a/file.md>) [--base-url <url>] [--json]",
		Flags: []string{"--library-id <id> 资料库 ID", "--node-id <id> 文件节点 ID", "--path <path> 库内完整文件路径",
			"--base-url <url> API base URL", "--json 输出含 libraryId、nodeId、content 的 JSON"},
		Examples: []string{"of fs read --library-id 3 --path /测试/说明.md", "of fs read --library-id 3 --node-id 9 --json"},
		Run:      a.runFSRead,
	}
	fs.Children["write"] = &command{
		Name: "write", Summary: "Write UTF-8 content to an existing library file",
		Usage:    "of fs write --library-id <id> --node-id <id> --file <path> [--expected-storage-key <key>] [--dry-run] [--json]",
		Flags:    []string{"--library-id <id>", "--node-id <id>", "--file <path>", "--expected-storage-key <key> (optional CAS token)", "--dry-run", "--json", "--base-url <url>"},
		Examples: []string{"of fs write --library-id 3 --node-id 9 --file ./notes.txt --dry-run --json"},
		Run:      a.runFSWrite,
	}
	fs.Children["rename"] = &command{
		Name:    "rename",
		Summary: "Rename a node",
		Usage:   "of fs rename --node-id <id> --name <name> [--ext <extension>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--node-id <id>      target node id (required)",
			"--name <name>       new base name (required)",
			"--ext <extension>   set file extension; an empty value clears it",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs rename --node-id 123 --name notes",
			"of fs rename --node-id 123 --name notes --ext txt --dry-run --json",
			"of fs rename --node-id 123 --name notes-v2 --json",
		},
		Run: a.runFSRename,
	}
	fs.Children["rename-batch"] = &command{
		Name: "rename-batch", Summary: "Atomically rename files with expected snapshots",
		Usage:    "of fs rename-batch --library-id <id> --operation-id <uuid> --file <items.json> [--dry-run] [--json] [--base-url <url>]",
		Flags:    []string{"--library-id <id> library ID", "--operation-id <uuid> stable operation UUID", "--file <path> JSON items array", "--dry-run validate and roll back", "--json JSON output", "--base-url <url> API base URL"},
		Examples: []string{"of fs rename-batch --library-id 3 --operation-id 12345678-1234-4234-8234-123456789abc --file proposal.json --dry-run --json"},
		Run:      a.runFSRenameBatch,
	}
	fs.Children["rename-status"] = &command{
		Name: "rename-status", Summary: "Query an atomic rename receipt",
		Usage:    "of fs rename-status --library-id <id> --operation-id <uuid> [--json] [--base-url <url>]",
		Flags:    []string{"--library-id <id> library ID", "--operation-id <uuid> operation UUID", "--json JSON output", "--base-url <url> API base URL"},
		Examples: []string{"of fs rename-status --library-id 3 --operation-id 12345678-1234-4234-8234-123456789abc --json"},
		Run:      a.runFSRenameStatus,
	}
	fs.Children["tags"] = &command{
		Name: "tags", Summary: "读取节点直接标签", Usage: "of fs tags --library-id <id> (--node-id <id>|--path </目录/文件>) [flags]",
		Flags:    []string{"--library-id <id> library id", "--node-id <id> node id", "--path <path> library file or directory display path", "--usage <content|file_label> filter by tag usage", "--json JSON output", "--base-url <url> API base URL"},
		Examples: []string{"of fs tags --library-id 3 --path '/测试/测试说明.md' --usage file_label --json"},
		Run:      a.runFSTags,
	}
	fs.Children["tags-update"] = &command{
		Name: "tags-update", Summary: "原子增删节点标签", Usage: "of fs tags-update --library-id <id> (--node-id <id>|--path </目录/文件>) [--add-tag-ids <ids>] [--remove-tag-ids <ids>] [--dry-run] [--json] [--base-url <url>]",
		Flags:    []string{"--library-id <id> library id", "--node-id <id> node id", "--path <path> library file or directory display path", "--add-tag-ids <ids> add comma-separated IDs", "--remove-tag-ids <ids> remove comma-separated IDs", "--dry-run validate without committing", "--json JSON output", "--base-url <url> API base URL"},
		Examples: []string{"of fs tags-update --library-id 3 --node-id 9 --add-tag-ids 2,3 --remove-tag-ids 4 --dry-run --json", "of fs tags-update --library-id 3 --path '/测试/标签展示' --add-tag-ids 2 --dry-run --json"},
		Run:      a.runFSTagsUpdate,
	}
	fs.Children["configure"] = &command{
		Name:    "configure",
		Summary: "Configure node viewer metadata",
		Usage:   "of fs configure --node-id <id> [--library-id <id>] [--expected-updated-at <timestamp>] [--require-directory] [--built-in-type <type>] [--archive-mode <0|1>] [--view-meta <json>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--node-id <id>        target node id (required)",
			"--library-id <id>     optional target library scope",
			"--expected-updated-at <timestamp>  exact RFC3339 updatedAt condition",
			"--require-directory   reject non-directory targets",
			"--built-in-type <t>   built-in viewer type",
			"--archive-mode <0|1>  archive mode",
			"--view-meta <json>    view metadata JSON object",
			"--base-url <url>      API base URL",
			"--dry-run             preview only, do not commit changes",
			"--json                output JSON",
		},
		Examples: []string{
			"of fs configure --node-id 123 --built-in-type COMIC",
			"of fs configure --node-id 123 --library-id 3 --expected-updated-at 2026-10-01T00:00:00.123456Z --require-directory --built-in-type COMIC --archive-mode 1 --dry-run --json",
			"of fs configure --node-id 123 --archive-mode 1 --view-meta '{\"pageMode\":\"double\"}'",
			"of fs configure --node-id 123 --built-in-type ASMR --dry-run --json",
		},
		Run: a.runFSConfigure,
	}
	fs.Children["cp"] = &command{
		Name:    "cp",
		Summary: "Copy a file or directory to a folder in the same or another library",
		Usage: "of fs cp --library-id <id> (--node-id <id>|--node-path </a/b>) [--target-library-id <id>] " +
			"(--parent-id <id>|--parent-path </a/b>) [--name <filename>] [--recursive] " +
			"[--conflict-policy <error|auto_rename>] [--async|--operation-id <uuid>] [--dry-run] [--json] [--base-url <url>]",
		Flags: []string{
			"--library-id <id> source library id",
			"--node-id <id> source node",
			"--node-path <path> source display path, including file extension",
			"--target-library-id <id> destination library (defaults to source)",
			"--parent-id <id> destination directory",
			"--parent-path <path> destination directory path (use / for its library root)",
			"--name <filename> complete filename",
			"--recursive copy directory contents",
			"--async submit a tracked copy",
			"--operation-id <uuid> submit or look up the same copy",
			"--conflict-policy <error|auto_rename> name conflicts",
			"--dry-run validate only",
			"--json JSON output",
			"--base-url <url> API base URL",
		},
		Examples: []string{
			"of fs cp --library-id 3 --node-id 9 --parent-id 10 --name copy.txt --dry-run --json",
			"of fs cp --library-id 3 --node-id 12 --parent-id 10 --recursive --conflict-policy auto_rename",
			"of fs cp --library-id 3 --node-path /notes.md --target-library-id 4 --parent-path /docs --dry-run --json",
		},
		Run: a.runFSCopy,
	}
	fs.Children["copy-tasks"] = &command{
		Name: "copy-tasks", Summary: "Inspect recent copies or a specific operation",
		Usage: "of fs copy-tasks [--operation-id <uuid>|--visible-only] [--base-url <url>] [--json]",
		Flags: []string{"--operation-id <uuid> read one operation and its committed result",
			"--visible-only show slow or failed tasks", "--base-url <url> API base URL", "--json JSON output"},
		Examples: []string{"of fs copy-tasks --visible-only --json", "of fs copy-tasks --operation-id 355fa46a-077e-41f7-a328-dd382e6e84c0 --json"},
		Run:      a.runFSCopyTasks,
	}
	fs.Children["mv"] = &command{
		Name:    "mv",
		Summary: "Move a node to another parent",
		Usage:   "of fs mv --library-id <id> (--node-id <id>|--node-path </a/b>) [--target-library-id <id>] (--new-parent-id <id>|--new-parent-path </a/b>) [--before-node-id <id>] [--name <name>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>    library id (required)",
			"--node-id <id>       target node id",
			"--node-path <p>      target node path from root",
			"--new-parent-id <id> target parent node id",
			"--new-parent-path <p> target parent path from root",
			"--target-library-id <id> destination library (defaults to source)",
			"--before-node-id <id> optional sibling id to place before",
			"--name <name>        optional rename while moving",
			"--base-url <url>     API base URL",
			"--dry-run            preview only, do not commit changes",
			"--json               output JSON",
		},
		Examples: []string{
			"of fs mv --library-id 1 --node-id 123 --new-parent-id 200",
			"of fs mv --library-id 1 --node-path /docs/a.md --new-parent-path /archive",
			"of fs mv --library-id 1 --node-id 123 --new-parent-id 200 --dry-run --json",
			"of fs mv --library-id 1 --node-id 123 --new-parent-id 200 --before-node-id 201 --json",
		},
		Run: a.runFSMove,
	}
	fs.Children["rm"] = &command{
		Name:    "rm",
		Summary: "Move a node tree to recycle bin",
		Usage:   "of fs rm --library-id <id> (--node-id <id>|--path </a/b>) [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--node-id <id>      target node id",
			"--path <path>       target node path from root",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs rm --library-id 1 --node-id 123",
			"of fs rm --library-id 1 --path /docs/a.md",
			"of fs rm --library-id 1 --node-id 123 --dry-run --json",
			"of fs rm --library-id 1 --node-id 123 --json",
		},
		Run: a.runFSRemove,
	}
	fs.Children["ls"] = &command{
		Name:    "ls",
		Summary: "List direct children under a node",
		Usage:   "of fs ls --library-id <id> --node-id <id> [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--node-id <id>      node id (required)",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs ls --library-id 1 --node-id 10",
			"of fs ls --library-id 1 --node-id 10 --json",
		},
		Run: a.runFSList,
	}
	fs.Children["search"] = &command{
		Name:    "search",
		Summary: "Search nodes by keyword/tag constraints",
		Usage:   "of fs search --library-id <id> [--keyword <kw>] [--tag-ids 1,2] [--tag-match-mode ANY|ALL] [--limit <n>] [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--keyword <kw>      node name keyword",
			"--tag-ids <list>    comma-separated tag ids",
			"--tag-match-mode    ANY or ALL",
			"--limit <n>         max result size",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs search --library-id 1 --keyword contract",
			"of fs search --library-id 1 --tag-ids 1,2 --tag-match-mode ALL --json",
		},
		Run: a.runFSSearch,
	}
	fs.Children["browse"] = &command{
		Name: "browse", Summary: "Browse and search library metadata with cursor pagination",
		Usage: "of fs browse --library-id <id> [--mode root|children|search|node] " +
			"[--node-id <id>] [--parent-id <id>] [--ancestor-id <id>] [--keyword <text>] " +
			"[--node-type dir|file] [--tag-ids <ids>] [--tag-match-mode ANY|ALL] [--include-covers] " +
			"[--limit <n>] [--cursor <cursor>] [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id> required", "--mode <mode> root, children (default), search or node",
			"--node-id <id> required for node mode", "--parent-id <id> direct children (default root)",
			"--ancestor-id <id> search subtree", "--keyword <text> literal name substring",
			"--node-type <type> dir or file", "--tag-ids <ids> comma-separated tags",
			"--tag-match-mode <mode> ANY or ALL", "--include-covers include ordered cover node IDs",
			"--limit <n> page size, 1..100",
			"--cursor <cursor> next page", "--base-url <url> API base URL", "--json output JSON",
		},
		Examples: []string{
			"of fs browse --library-id 3 --mode search --keyword music --json",
			"of fs browse --library-id 3 --mode node --node-id 88 --include-covers --json",
		},
		Run: a.runFSBrowse,
	}
	archive := &command{
		Name:     "archive",
		Summary:  "Archive directory commands",
		Usage:    "of fs archive <batch-set-built-in-type> [flags]",
		Children: map[string]*command{},
	}
	archive.Children["batch-set-built-in-type"] = &command{
		Name:    "batch-set-built-in-type",
		Summary: "Batch set direct child directory built-in type by archive parent",
		Usage:   "of fs archive batch-set-built-in-type --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--node-id <id>      archive directory node id (required, >0)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs archive batch-set-built-in-type --node-id 123",
			"of fs archive batch-set-built-in-type --node-id 123 --dry-run --json",
		},
		Run: a.runFSArchiveBatchSetBuiltInType,
	}
	fs.Children["archive"] = archive
	recycle := &command{
		Name:     "recycle",
		Summary:  "Recycle bin commands",
		Usage:    "of fs recycle <ls|clear|restore|hard> [flags]",
		Children: map[string]*command{},
	}
	recycle.Children["ls"] = &command{
		Name:    "ls",
		Summary: "List top-level nodes in recycle bin",
		Usage:   "of fs recycle ls --library-id <id> [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs recycle ls --library-id 1",
			"of fs recycle ls --library-id 1 --json",
		},
		Run: a.runFSRecycleList,
	}
	recycle.Children["clear"] = &command{
		Name:    "clear",
		Summary: "Permanently clear all top-level nodes in recycle bin",
		Usage:   "of fs recycle clear --library-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs recycle clear --library-id 1",
			"of fs recycle clear --library-id 1 --dry-run --json",
			"of fs recycle clear --library-id 1 --json",
		},
		Run: a.runFSRecycleClear,
	}
	recycle.Children["restore"] = &command{
		Name:    "restore",
		Summary: "Restore a node tree from recycle bin",
		Usage:   "of fs recycle restore --library-id <id> --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--node-id <id>      target node id in recycle bin (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs recycle restore --library-id 1 --node-id 123",
			"of fs recycle restore --library-id 1 --node-id 123 --dry-run --json",
			"of fs recycle restore --library-id 1 --node-id 123 --json",
		},
		Run: a.runFSRecycleRestore,
	}
	recycle.Children["hard"] = &command{
		Name:    "hard",
		Summary: "Permanently delete a node tree from recycle bin",
		Usage:   "of fs recycle hard --library-id <id> --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--node-id <id>      target node id in recycle bin (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs recycle hard --library-id 1 --node-id 123",
			"of fs recycle hard --library-id 1 --node-id 123 --dry-run --json",
			"of fs recycle hard --library-id 1 --node-id 123 --json",
		},
		Run: a.runFSRecycleHardDelete,
	}
	fs.Children["recycle"] = recycle
	pathCmd := &command{
		Name:     "path",
		Summary:  "Path helper commands",
		Usage:    "of fs path <resolve> [flags]",
		Children: map[string]*command{},
	}
	pathCmd.Children["resolve"] = &command{
		Name:    "resolve",
		Summary: "Resolve a node path to node id",
		Usage:   "of fs path resolve --library-id <id> --path </a/b> [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--path <path>       path from root, including file extension (a unique stored name is also accepted)",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of fs path resolve --library-id 3 --path /docs/ch1",
			"of fs path resolve --library-id 3 --path /docs/notes.md --json",
		},
		Run: a.runFSPathResolve,
	}
	fs.Children["path"] = pathCmd
	root.Children["fs"] = fs

	config := &command{
		Name:     "config",
		Summary:  "CLI local config commands",
		Usage:    "of config <show> [flags]",
		Children: map[string]*command{},
	}
	config.Children["show"] = &command{
		Name:    "show",
		Summary: "Show merged config/session snapshot",
		Usage:   "of config show [--json]",
		Flags: []string{
			"--json              output JSON",
		},
		Examples: []string{
			"of config show",
			"of config show --json",
		},
		Run: a.runConfigShow,
	}
	root.Children["config"] = config

	browserMap := &command{
		Name:     "browser-map",
		Summary:  "Browser file mapping commands",
		Usage:    "of browser-map <ls|resolve|create|update|rm> [flags]",
		Children: map[string]*command{},
	}
	browserMap.Children["ls"] = &command{
		Name:    "ls",
		Summary: "List browser file mappings",
		Usage:   "of browser-map ls [--base-url <url>] [--json]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-map ls",
			"of browser-map ls --json",
		},
		Run: a.runBrowserMapList,
	}
	browserMap.Children["resolve"] = &command{
		Name:    "resolve",
		Summary: "Resolve browser mapping by file extension",
		Usage:   "of browser-map resolve --ext <ext> [--base-url <url>] [--json]",
		Flags: []string{
			"--ext <ext>         file extension without leading dot (required)",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-map resolve --ext excalidraw",
			"of browser-map resolve --ext txt --json",
		},
		Run: a.runBrowserMapResolve,
	}
	browserMap.Children["create"] = &command{
		Name:    "create",
		Summary: "Create a browser file mapping",
		Usage:   "of browser-map create --ext <ext> --url <url> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--ext <ext>         file extension without leading dot (required)",
			"--url <url>         site url (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-map create --ext excalidraw --url https://excalidraw.com",
			"of browser-map create --ext txt --url https://example.test --dry-run --json",
		},
		Run: a.runBrowserMapCreate,
	}
	browserMap.Children["update"] = &command{
		Name:    "update",
		Summary: "Update a browser file mapping",
		Usage:   "of browser-map update --id <id> --ext <ext> --url <url> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--id <id>           mapping id (required)",
			"--ext <ext>         file extension without leading dot (required)",
			"--url <url>         site url (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-map update --id 3 --ext excalidraw --url https://excalidraw.com",
			"of browser-map update --id 3 --ext txt --url https://example.test --dry-run --json",
		},
		Run: a.runBrowserMapUpdate,
	}
	browserMap.Children["rm"] = &command{
		Name:    "rm",
		Summary: "Delete a browser file mapping",
		Usage:   "of browser-map rm --id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--id <id>           mapping id (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-map rm --id 3",
			"of browser-map rm --id 3 --dry-run --json",
		},
		Run: a.runBrowserMapDelete,
	}
	root.Children["browser-map"] = browserMap

	browserBookmark := &command{
		Name:     "browser-bookmark",
		Summary:  "Browser bookmark commands",
		Usage:    "of browser-bookmark <tree|match|create|update|move|rm> [flags]",
		Children: map[string]*command{},
	}
	browserBookmark.Children["tree"] = &command{
		Name:    "tree",
		Summary: "Show browser bookmark tree",
		Usage:   "of browser-bookmark tree [--base-url <url>] [--json]",
		Flags: []string{
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark tree",
			"of browser-bookmark tree --json",
		},
		Run: a.runBrowserBookmarkTree,
	}
	browserBookmark.Children["match"] = &command{
		Name:    "match",
		Summary: "Match a browser url against saved bookmarks",
		Usage:   "of browser-bookmark match --url <url> [--base-url <url>] [--json]",
		Flags: []string{
			"--url <url>         browser url to match (required)",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark match --url https://example.com/path?utm=1",
			"of browser-bookmark match --url https://example.com/path --json",
		},
		Run: a.runBrowserBookmarkMatch,
	}
	browserBookmark.Children["create"] = &command{
		Name:    "create",
		Summary: "Create a browser bookmark or folder",
		Usage:   "of browser-bookmark create --title <title> [--kind <url|folder>] [--url <url>] [--parent-id <id>] [--icon-url <url>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--title <title>     bookmark title (required)",
			"--kind <kind>       bookmark kind: url or folder",
			"--url <url>         bookmark url for url kind",
			"--parent-id <id>    parent folder id",
			"--icon-url <url>    bookmark icon url",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark create --title Example --url https://example.com",
			"of browser-bookmark create --title Work --kind folder --dry-run --json",
		},
		Run: a.runBrowserBookmarkCreate,
	}
	browserBookmark.Children["update"] = &command{
		Name:    "update",
		Summary: "Update a browser bookmark",
		Usage:   "of browser-bookmark update --id <id> [--title <title>] [--url <url>] [--icon-url <url>] [--clear-icon] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--id <id>           bookmark id (required)",
			"--title <title>     bookmark title",
			"--url <url>         bookmark url",
			"--icon-url <url>    bookmark icon url",
			"--clear-icon        clear bookmark icon",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark update --id 8 --title Example Home",
			"of browser-bookmark update --id 8 --clear-icon --dry-run --json",
		},
		Run: a.runBrowserBookmarkUpdate,
	}
	browserBookmark.Children["move"] = &command{
		Name:    "move",
		Summary: "Move a browser bookmark within the tree",
		Usage:   "of browser-bookmark move --id <id> [--parent-id <id>] [--before-id <id>|--after-id <id>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--id <id>           bookmark id (required)",
			"--parent-id <id>    target parent folder id",
			"--before-id <id>    insert before sibling id",
			"--after-id <id>     insert after sibling id",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark move --id 8 --parent-id 2 --after-id 5",
			"of browser-bookmark move --id 8 --before-id 3 --dry-run --json",
		},
		Run: a.runBrowserBookmarkMove,
	}
	browserBookmark.Children["rm"] = &command{
		Name:    "rm",
		Summary: "Delete a browser bookmark subtree",
		Usage:   "of browser-bookmark rm --id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--id <id>           bookmark id (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of browser-bookmark rm --id 8",
			"of browser-bookmark rm --id 8 --dry-run --json",
		},
		Run: a.runBrowserBookmarkDelete,
	}
	browserBookmark.Children["import"] = &command{
		Name:    "import",
		Summary: "Import browser bookmarks from a normalized JSON tree",
		Usage:   "of browser-bookmark import --file <path> [--source <label>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--file <path>      JSON file path containing import payload (required)",
			"--source <label>   import source label",
			"--base-url <url>   API base URL",
			"--dry-run          preview only, do not commit changes",
			"--json             output JSON",
		},
		Examples: []string{
			"of browser-bookmark import --file ./browser-bookmarks.json --source chrome-local",
			"of browser-bookmark import --file ./browser-bookmarks.json --dry-run --json",
		},
		Run: a.runBrowserBookmarkImport,
	}
	root.Children["browser-bookmark"] = browserBookmark

	upload := &command{
		Name:     "upload",
		Summary:  "Direct upload to MinIO commands",
		Usage:    "of upload <file> [flags]",
		Children: map[string]*command{},
	}
	upload.Children["file"] = &command{
		Name:    "file",
		Summary: "Upload a local file directly to MinIO and create a node",
		Usage:   "of upload file --library-id <id> --file <path> [--parent-id <id>] [--storage-provider <id>] [--conflict-policy <error|auto_rename|replace>] [--content-type <type>] [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>          library id (required)",
			"--file <path>              local file path to upload (required)",
			"--parent-id <id>           parent node id (default root)",
			"--storage-provider <id>    storage provider id (optional)",
			"--conflict-policy <p>      name conflict strategy: error / auto_rename / replace",
			"--content-type <type>      override content type (optional)",
			"--base-url <url>           API base URL",
			"--json                     output JSON",
		},
		Examples: []string{
			"of upload file --library-id 1 --file ./big.bin",
			"of upload file --library-id 1 --parent-id 100 --file ./report.pdf --conflict-policy auto_rename",
			"of upload file --library-id 1 --file ./video.mp4 --json",
		},
		Run: a.runUploadFile,
	}
	root.Children["upload"] = upload

	resourceMonitor := &command{
		Name:     "resource-monitor",
		Summary:  "Resource monitor commands",
		Usage:    "of resource-monitor <overview|sample> [flags]",
		Children: map[string]*command{},
	}
	resourceMonitor.Children["overview"] = &command{
		Name: "overview", Summary: "Show a library's recorded bucket usage and reachability",
		Usage:    "of resource-monitor overview --library-id <id> [--base-url <url>] [--json]",
		Flags:    []string{"--library-id <id>    required library ID", "--base-url <url>    API base URL", "--json              output JSON"},
		Examples: []string{"of resource-monitor overview --library-id 3 --json"},
		Run:      a.runResourceMonitorOverview,
	}
	resourceMonitor.Children["sample"] = &command{
		Name:    "sample",
		Summary: "Capture a resource monitor sample",
		Usage:   "of resource-monitor sample [--library-id <id>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>   optional library scope",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of resource-monitor sample",
			"of resource-monitor sample --library-id 1 --json",
			"of resource-monitor sample --library-id 1 --dry-run --json",
		},
		Run: a.runResourceMonitorSample,
	}
	root.Children["resource-monitor"] = resourceMonitor

	storage := &command{
		Name:     "storage",
		Summary:  "Storage migration commands",
		Usage:    "of storage <migrate|distribution|migration> [flags]",
		Children: map[string]*command{},
	}
	storage.Children["migrate"] = &command{
		Name:    "migrate",
		Summary: "Enqueue a storage migration task for a node tree",
		Usage:   "of storage migrate --library-id <id> --node-id <id> --target-provider <alias> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--library-id <id>          library id (required)",
			"--node-id <id>             root node id (required)",
			"--target-provider <alias>  target provider alias (required)",
			"--base-url <url>           API base URL",
			"--dry-run                  preview only, do not commit changes",
			"--json                     output JSON",
		},
		Examples: []string{
			"of storage migrate --library-id 1 --node-id 100 --target-provider win-minio --dry-run",
			"of storage migrate --library-id 1 --node-id 100 --target-provider win-minio --json",
		},
		Run: a.runStorageMigrate,
	}
	storage.Children["distribution"] = &command{
		Name:    "distribution",
		Summary: "Show physical objects by provider or logical files by bucket",
		Usage:   "of storage distribution --library-id <id> --node-id <id> [--group-by provider|bucket] [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id (required)",
			"--node-id <id>      root node id (required)",
			"--group-by <kind>   provider (default) or bucket",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of storage distribution --library-id 1 --node-id 100",
			"of storage distribution --library-id 3 --node-id 100 --group-by bucket --json",
		},
		Run: a.runStorageDistribution,
	}
	migration := &command{
		Name:     "migration",
		Summary:  "Storage migration task commands",
		Usage:    "of storage migration <ls|status|cancel> [flags]",
		Children: map[string]*command{},
	}
	migration.Children["ls"] = &command{
		Name:    "ls",
		Summary: "List storage migration tasks",
		Usage:   "of storage migration ls [--library-id <id>] [--status running,pending] [--limit <n>] [--base-url <url>] [--json]",
		Flags: []string{
			"--library-id <id>   library id filter",
			"--status <list>     comma-separated status filter",
			"--limit <n>         max result size",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of storage migration ls --library-id 1",
			"of storage migration ls --status running,pending --json",
		},
		Run: a.runMigrationList,
	}
	migration.Children["status"] = &command{
		Name:    "status",
		Summary: "Show migration task status",
		Usage:   "of storage migration status --task-id <id> [--items] [--base-url <url>] [--json]",
		Flags: []string{
			"--task-id <id>      migration task id (required)",
			"--items             include task items",
			"--base-url <url>    API base URL",
			"--json              output JSON",
		},
		Examples: []string{
			"of storage migration status --task-id mtk_xyz",
			"of storage migration status --task-id mtk_xyz --items --json",
		},
		Run: a.runMigrationStatus,
	}
	migration.Children["cancel"] = &command{
		Name:    "cancel",
		Summary: "Cancel a running migration task",
		Usage:   "of storage migration cancel --task-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []string{
			"--task-id <id>      migration task id (required)",
			"--base-url <url>    API base URL",
			"--dry-run           preview only, do not commit changes",
			"--json              output JSON",
		},
		Examples: []string{
			"of storage migration cancel --task-id mtk_xyz",
			"of storage migration cancel --task-id mtk_xyz --dry-run --json",
		},
		Run: a.runMigrationCancel,
	}
	storage.Children["migration"] = migration
	root.Children["storage"] = storage

	return root
}

func (a *App) printCommandHelpTo(cmd *command, out io.Writer, options helpOptions) {
	if cmd == nil {
		return
	}
	if out == nil {
		out = a.stderr
	}

	if strings.TrimSpace(cmd.Summary) != "" {
		fmt.Fprintf(out, "%s\n\n", strings.TrimSpace(cmd.Summary))
	}

	if usage := strings.TrimSpace(cmd.Usage); usage != "" {
		fmt.Fprintf(out, "Usage:\n  %s\n", usage)
	}

	if len(cmd.Children) > 0 {
		keys := make([]string, 0, len(cmd.Children))
		for key := range cmd.Children {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		fmt.Fprintln(out, "\nCommands:")
		for _, key := range keys {
			child := cmd.Children[key]
			if child == nil {
				continue
			}
			fmt.Fprintf(out, "  %-12s %s\n", key, strings.TrimSpace(child.Summary))
		}
	}

	if len(cmd.Flags) > 0 {
		fmt.Fprintln(out, "\nFlags:")
		for _, line := range cmd.Flags {
			if strings.TrimSpace(line) == "" {
				continue
			}
			fmt.Fprintf(out, "  %s\n", line)
		}
	}

	if len(cmd.Examples) > 0 && options.showExamples {
		fmt.Fprintln(out, "\nExamples:")
		for _, example := range cmd.Examples {
			if strings.TrimSpace(example) == "" {
				continue
			}
			fmt.Fprintf(out, "  %s\n", example)
		}
	} else if len(cmd.Examples) > 0 && len(cmd.Children) == 0 {
		fmt.Fprintln(out, "\nTip:")
		fmt.Fprintln(out, "  Append `--examples` to show command examples.")
	}
}

func resolvedHelpOptions(cmd *command, raw helpOptions) helpOptions {
	resolved := helpOptions{
		showExamples: len(cmd.Children) > 0,
	}
	if raw.examplesExplicit {
		resolved.showExamples = raw.showExamples
	}
	return resolved
}

func splitHelpPathAndOptions(tokens []string) ([]string, []string, error) {
	path := make([]string, 0, len(tokens))
	optionTokens := make([]string, 0, 2)
	optionsStarted := false

	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}

		if strings.HasPrefix(token, "-") {
			optionsStarted = true
			optionTokens = append(optionTokens, token)
			continue
		}

		if optionsStarted {
			return nil, nil, fmt.Errorf("unexpected help path token after options: %s", token)
		}
		path = append(path, token)
	}

	return path, optionTokens, nil
}

func parseHelpOptions(tokens []string) (helpOptions, error) {
	opts := helpOptions{}
	for _, token := range tokens {
		switch strings.TrimSpace(token) {
		case "", "-h", "--help":
			continue
		case "--examples", "-x", "--verbose", "-v":
			opts.showExamples = true
			opts.examplesExplicit = true
		default:
			return helpOptions{}, fmt.Errorf("unknown help option: %s", token)
		}
	}
	return opts, nil
}

func isHelpFlag(token string) bool {
	switch token {
	case "-h", "--help":
		return true
	default:
		return false
	}
}
