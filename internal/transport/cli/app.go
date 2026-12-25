package cli

import (
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

type command struct {
	Name     string
	Summary  messageKey
	Usage    string
	Flags    []commandFlag
	Examples []string
	Run      func(args []string) error
	Children map[string]*command
}

type commandFlag struct {
	syntax      string
	description messageKey
}

type helpOptions struct {
	showExamples     bool
	examplesExplicit bool
}

type App struct {
	stdin         io.Reader
	stdout        io.Writer
	stderr        io.Writer
	root          *command
	locale        cliLocale
	commandFlags  *flag.FlagSet
	authorization *cliAuthorization
}

func NewApp(stdout, stderr io.Writer) *App {
	app := &App{
		stdin:  os.Stdin,
		stdout: stdout,
		stderr: stderr,
		locale: resolveCLILocale(os.Getenv),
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
			return a.runCommand(current, nil)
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
				a.failErr(cliMessageError{key: "error.notExecutable", args: messageArgs{"command": strings.TrimSpace(current.Name)}})
				return 1
			}
			return a.runCommand(current, remaining)
		}

		next, ok := current.Children[remaining[0]]
		if !ok {
			if current == a.root {
				a.failErr(cliMessageError{key: "error.unknownCommand", args: messageArgs{"command": remaining[0]}})
			} else {
				a.failErr(cliMessageError{key: "error.unknownSubcommand", args: messageArgs{"parent": current.Name, "command": remaining[0]}})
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
			a.failErr(cliMessageError{key: "error.unknownPath", args: messageArgs{"path": strings.Join(path, " ")}})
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
		Summary: "help.root.summary",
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
		Summary: "help.health.summary",
		Usage:   "of health [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of health",
			"of health --json",
		},
		Run: a.runHealth,
	}

	auth := &command{
		Name:     "auth",
		Summary:  "help.auth.summary",
		Children: map[string]*command{},
	}
	auth.Children["login"] = &command{
		Name:    "login",
		Summary: "help.auth.login.summary",
		Usage:   "of auth login --username <name> (--password <value>|--password-stdin) [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--username <name>", "help.flag.username"},
			{"--password <value>", "help.flag.password"},
			{"--password-stdin", "help.flag.passwordStdin"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of auth login --username demo --password-stdin < /path/to/password-file",
			"of auth login --username demo --password-stdin --json < /path/to/password-file",
		},
		Run: a.runAuthLogin,
	}
	auth.Children["status"] = &command{
		Name:    "status",
		Summary: "help.auth.status.summary",
		Usage:   "of auth status [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of auth status",
			"of auth status --json",
		},
		Run: a.runAuthStatus,
	}
	auth.Children["whoami"] = &command{
		Name:    "whoami",
		Summary: "help.auth.whoami.summary",
		Usage:   "of auth whoami [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of auth whoami",
			"of auth whoami --json",
		},
		Run: a.runAuthWhoAmI,
	}
	auth.Children["logout"] = &command{
		Name:    "logout",
		Summary: "help.auth.logout.summary",
		Usage:   "of auth logout [--base-url <url>] [--dry-run]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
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
		Summary:  "help.lib.summary",
		Children: map[string]*command{},
	}
	lib.Children["ls"] = &command{
		Name:    "ls",
		Summary: "help.lib.ls.summary",
		Usage:   "of lib ls [--last-id <id>] [--size <n>] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--last-id <id>", "help.flag.pageCursor"},
			{"--size <n>", "help.flag.pageSize"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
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
		Summary: "help.lib.get.summary",
		Usage:   "of lib get --library-id <id> [flags]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Run: func(args []string) error { return a.runLibraryRead("get", args) },
	}
	lib.Children["session"] = &command{
		Name:    "session",
		Summary: "help.lib.session.summary",
		Usage:   "of lib session --library-id <id> [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of lib session --library-id 3"},
		Run:      a.runLibrarySession,
	}
	lib.Children["tree-revision"] = &command{
		Name:     "tree-revision",
		Summary:  "help.lib.tree-revision.summary",
		Usage:    "of lib tree-revision --library-id <id> [flags]",
		Flags:    lib.Children["get"].Flags,
		Examples: []string{"of lib tree-revision --library-id 3 --json"},
		Run:      func(args []string) error { return a.runLibraryRead("tree-revision", args) },
	}

	fs := &command{
		Name:     "fs",
		Summary:  "help.fs.summary",
		Children: map[string]*command{},
	}
	fs.Children["mkdir"] = &command{
		Name:    "mkdir",
		Summary: "help.fs.mkdir.summary",
		Usage:   "of fs mkdir --library-id <id> --name <name> [--parent-id <id>|--parent-path </a/b>] [--conflict-policy <error|auto_rename>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--name <name>", "help.flag.directoryName"},
			{"--parent-id <id>", "help.flag.parentNodeID"},
			{"--parent-path <p>", "help.flag.parentPath"},
			{"--conflict-policy <error|auto_rename>", "help.flag.nameConflictPolicy"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
	fs.Children["create-id"] = &command{
		Name: "create-id", Summary: "help.fs.create-id.summary",
		Usage:    "of fs create-id [--json]",
		Flags:    []commandFlag{{"--json", "help.flag.json"}},
		Examples: []string{"of fs create-id"},
		Run:      a.runFSCreateID,
	}
	createFlags := []commandFlag{
		{"--library-id <id>", "help.flag.requiredLibraryID"},
		{"--parent-id <id>", "help.flag.targetParentFolderID"},
		{"--name <name>", "help.flag.fullFileName"},
		{"--storage-provider <alias>", "help.flag.targetProvider"},
		{"--operation-id <id>", "help.flag.createOperationID"},
		{"--base-url <url>", "help.flag.baseURL"},
		{"--json", "help.flag.json"},
	}
	const createUsage = " --library-id <id> --parent-id <id> --name <name> --storage-provider <alias> --operation-id <id> [--base-url <url>] [--json]"
	const createExample = " --library-id 3 --parent-id 9 --name notes.md --storage-provider local-minio --operation-id <id>"
	fs.Children["create-file"] = &command{
		Name: "create-file", Summary: "help.fs.create-file.summary",
		Usage:    "of fs create-file" + createUsage + " [--dry-run]",
		Flags:    append(createFlags, commandFlag{"--dry-run", "help.flag.dryRun"}),
		Examples: []string{"of fs create-id", "of fs create-file" + createExample + " --dry-run --json"},
		Run:      func(args []string) error { return a.runFSEmptyFile(args, false) },
	}
	fs.Children["create-status"] = &command{
		Name: "create-status", Summary: "help.fs.create-status.summary",
		Usage:    "of fs create-status" + createUsage,
		Flags:    createFlags,
		Examples: []string{"of fs create-status" + createExample + " --json"},
		Run:      func(args []string) error { return a.runFSEmptyFile(args, true) },
	}
	fs.Children["read"] = &command{
		Name: "read", Summary: "help.fs.read.summary",
		Usage: "of fs read --library-id <id> (--node-id <id>|--path </a/file.md>) [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryID"},
			{"--node-id <id>", "help.flag.fileNodeID"},
			{"--path <path>", "help.flag.filePath"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.readJSON"},
		},
		Examples: []string{"of fs read --library-id 3 --path /测试/说明.md", "of fs read --library-id 3 --node-id 9 --json"},
		Run:      a.runFSRead,
	}
	fs.Children["write"] = &command{
		Name: "write", Summary: "help.fs.write.summary",
		Usage: "of fs write --library-id <id> --node-id <id> --file <path> [--expected-storage-key <key>] [--dry-run] [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.fileNodeID"},
			{"--file <path>", "help.flag.contentFile"},
			{"--expected-storage-key <key>", "help.flag.expectedStorageKey"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of fs write --library-id 3 --node-id 9 --file ./notes.txt --dry-run --json"},
		Run:      a.runFSWrite,
	}
	fs.Children["rename"] = &command{
		Name:    "rename",
		Summary: "help.fs.rename.summary",
		Usage:   "of fs rename --node-id <id> --name <name> [--ext <extension>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--node-id <id>", "help.flag.requiredTargetNodeID"},
			{"--name <name>", "help.flag.newBaseName"},
			{"--ext <extension>", "help.flag.fileExtension"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs rename --node-id 123 --name notes",
			"of fs rename --node-id 123 --name notes --ext txt --dry-run --json",
			"of fs rename --node-id 123 --name notes-v2 --json",
		},
		Run: a.runFSRename,
	}
	fs.Children["rename-batch"] = &command{
		Name: "rename-batch", Summary: "help.fs.rename-batch.summary",
		Usage: "of fs rename-batch --library-id <id> --operation-id <uuid> --file <items.json> [--dry-run] [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryID"},
			{"--operation-id <uuid>", "help.flag.stableOperationID"},
			{"--file <path>", "help.flag.renameProposal"},
			{"--dry-run", "help.flag.rollback"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of fs rename-batch --library-id 3 --operation-id 12345678-1234-4234-8234-123456789abc --file proposal.json --dry-run --json"},
		Run:      a.runFSRenameBatch,
	}
	fs.Children["rename-status"] = &command{
		Name: "rename-status", Summary: "help.fs.rename-status.summary",
		Usage: "of fs rename-status --library-id <id> --operation-id <uuid> [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryID"},
			{"--operation-id <uuid>", "help.flag.operationID"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of fs rename-status --library-id 3 --operation-id 12345678-1234-4234-8234-123456789abc --json"},
		Run:      a.runFSRenameStatus,
	}
	fs.Children["tags"] = &command{
		Name: "tags", Summary: "help.fs.tags.summary", Usage: "of fs tags --library-id <id> (--node-id <id>|--path </目录/文件>) [flags]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryID"},
			{"--node-id <id>", "help.flag.nodeID"},
			{"--path <path>", "help.flag.fileOrDirectoryPath"},
			{"--usage <content|file_label>", "help.flag.filterTagUsage"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of fs tags --library-id 3 --path '/测试/测试说明.md' --usage file_label --json"},
		Run:      a.runFSTags,
	}
	fs.Children["tags-update"] = &command{
		Name: "tags-update", Summary: "help.fs.tags-update.summary", Usage: "of fs tags-update --library-id <id> (--node-id <id>|--path </目录/文件>) [--add-tag-ids <ids>] [--remove-tag-ids <ids>] [--dry-run] [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryID"},
			{"--node-id <id>", "help.flag.nodeID"},
			{"--path <path>", "help.flag.fileOrDirectoryPath"},
			{"--add-tag-ids <ids>", "help.flag.addTagIDs"},
			{"--remove-tag-ids <ids>", "help.flag.removeTagIDs"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of fs tags-update --library-id 3 --node-id 9 --add-tag-ids 2,3 --remove-tag-ids 4 --dry-run --json", "of fs tags-update --library-id 3 --path '/测试/标签展示' --add-tag-ids 2 --dry-run --json"},
		Run:      a.runFSTagsUpdate,
	}
	fs.Children["configure"] = &command{
		Name:    "configure",
		Summary: "help.fs.configure.summary",
		Usage:   "of fs configure --node-id <id> [--library-id <id>] [--expected-updated-at <timestamp>] [--require-directory] [--built-in-type <type>] [--archive-mode <0|1>] [--view-meta <json>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--node-id <id>", "help.flag.requiredTargetNodeID"},
			{"--library-id <id>", "help.flag.optionalTargetLibrary"},
			{"--expected-updated-at <timestamp>", "help.flag.expectedUpdatedAt"},
			{"--require-directory", "help.flag.requireDirectory"},
			{"--built-in-type <t>", "help.flag.builtInType"},
			{"--archive-mode <0|1>", "help.flag.archiveMode"},
			{"--view-meta <json>", "help.flag.viewMetadata"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary: "help.fs.cp.summary",
		Usage: "of fs cp --library-id <id> (--node-id <id>|--node-path </a/b>) [--target-library-id <id>] " +
			"(--parent-id <id>|--parent-path </a/b>) [--name <filename>] [--recursive] " +
			"[--conflict-policy <error|auto_rename>] [--async|--operation-id <uuid>] [--dry-run] [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.sourceLibraryID"},
			{"--node-id <id>", "help.flag.sourceNodeID"},
			{"--node-path <path>", "help.flag.sourcePath"},
			{"--target-library-id <id>", "help.flag.destinationLibrary"},
			{"--parent-id <id>", "help.flag.destinationDirectory"},
			{"--parent-path <path>", "help.flag.destinationDirectoryPath"},
			{"--name <filename>", "help.flag.fullFileName"},
			{"--recursive", "help.flag.recursive"},
			{"--async", "help.flag.asyncCopy"},
			{"--operation-id <uuid>", "help.flag.copyOperationID"},
			{"--conflict-policy <error|auto_rename>", "help.flag.nameConflictPolicy"},
			{"--dry-run", "help.flag.validateOnly"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{
			"of fs cp --library-id 3 --node-id 9 --parent-id 10 --name copy.txt --dry-run --json",
			"of fs cp --library-id 3 --node-id 12 --parent-id 10 --recursive --conflict-policy auto_rename",
			"of fs cp --library-id 3 --node-path /notes.md --target-library-id 4 --parent-path /docs --dry-run --json",
		},
		Run: a.runFSCopy,
	}
	fs.Children["copy-tasks"] = &command{
		Name: "copy-tasks", Summary: "help.fs.copy-tasks.summary",
		Usage: "of fs copy-tasks [--operation-id <uuid>|--visible-only] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--operation-id <uuid>", "help.flag.copyTaskID"},
			{"--visible-only", "help.flag.visibleCopyTasks"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{"of fs copy-tasks --visible-only --json", "of fs copy-tasks --operation-id 355fa46a-077e-41f7-a328-dd382e6e84c0 --json"},
		Run:      a.runFSCopyTasks,
	}
	fs.Children["mv"] = &command{
		Name:    "mv",
		Summary: "help.fs.mv.summary",
		Usage:   "of fs mv --library-id <id> (--node-id <id>|--node-path </a/b>) [--target-library-id <id>] (--new-parent-id <id>|--new-parent-path </a/b>) [--before-node-id <id>] [--name <name>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.targetNodeID"},
			{"--node-path <p>", "help.flag.targetNodePath"},
			{"--new-parent-id <id>", "help.flag.targetParentNodeID"},
			{"--new-parent-path <p>", "help.flag.targetParentPath"},
			{"--target-library-id <id>", "help.flag.destinationLibrary"},
			{"--before-node-id <id>", "help.flag.moveBeforeID"},
			{"--name <name>", "help.flag.moveName"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary: "help.fs.rm.summary",
		Usage:   "of fs rm --library-id <id> (--node-id <id>|--path </a/b>) [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.targetNodeID"},
			{"--path <path>", "help.flag.targetNodePath"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary: "help.fs.ls.summary",
		Usage:   "of fs ls --library-id <id> --node-id <id> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.requiredNodeID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs ls --library-id 1 --node-id 10",
			"of fs ls --library-id 1 --node-id 10 --json",
		},
		Run: a.runFSList,
	}
	fs.Children["sort"] = &command{
		Name:    "sort",
		Summary: "help.fs.sort.summary",
		Usage:   "of fs sort --library-id <id> (--parent-id <id>|--parent-path </a/b>) --by <name|createdAt|updatedAt> [--direction asc|desc] [--node-ids <list>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--parent-id <id>", "help.flag.parentFolderID"},
			{"--parent-path <path>", "help.flag.parentPath"},
			{"--by <field>", "help.flag.sortBy"},
			{"--direction <order>", "help.flag.sortDirection"},
			{"--node-ids <list>", "help.flag.sortNodeIDs"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs sort --library-id 3 --parent-id 9 --by name --node-ids 13,10,12 --dry-run --json",
			"of fs sort --library-id 3 --parent-path /photos --by createdAt --direction desc --dry-run",
		},
		Run: a.runFSSort,
	}
	fs.Children["search"] = &command{
		Name:    "search",
		Summary: "help.fs.search.summary",
		Usage:   "of fs search --library-id <id> [--keyword <kw>] [--tag-ids 1,2] [--tag-match-mode ANY|ALL] [--limit <n>] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--keyword <kw>", "help.flag.nodeKeyword"},
			{"--tag-ids <list>", "help.flag.tagIDs"},
			{"--tag-match-mode <mode>", "help.flag.tagMatchMode"},
			{"--limit <n>", "help.flag.maxResults"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs search --library-id 1 --keyword contract",
			"of fs search --library-id 1 --tag-ids 1,2 --tag-match-mode ALL --json",
		},
		Run: a.runFSSearch,
	}
	fs.Children["browse"] = &command{
		Name: "browse", Summary: "help.fs.browse.summary",
		Usage: "of fs browse --library-id <id> [--mode root|children|search|node] " +
			"[--node-id <id>] [--parent-id <id>] [--ancestor-id <id>] [--keyword <text>] " +
			"[--node-type dir|file] [--tag-ids <ids>] [--tag-match-mode ANY|ALL] [--include-covers] " +
			"[--limit <n>] [--cursor <cursor>] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--mode <mode>", "help.flag.browseMode"},
			{"--node-id <id>", "help.flag.browseNodeID"},
			{"--parent-id <id>", "help.flag.browseParent"},
			{"--ancestor-id <id>", "help.flag.ancestorID"},
			{"--keyword <text>", "help.flag.nameSubstring"},
			{"--node-type <type>", "help.flag.nodeType"},
			{"--tag-ids <ids>", "help.flag.tagIDs"},
			{"--tag-match-mode <mode>", "help.flag.tagMatchMode"},
			{"--include-covers", "help.flag.includeCovers"},
			{"--limit <n>", "help.flag.pageSizeRange"},
			{"--cursor <cursor>", "help.flag.nextPage"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs browse --library-id 3 --mode search --keyword music --json",
			"of fs browse --library-id 3 --mode node --node-id 88 --include-covers --json",
		},
		Run: a.runFSBrowse,
	}
	archive := &command{
		Name:     "archive",
		Summary:  "help.fs.archive.summary",
		Children: map[string]*command{},
	}
	archive.Children["batch-set-built-in-type"] = &command{
		Name:    "batch-set-built-in-type",
		Summary: "help.fs.archive.batch-set-built-in-type.summary",
		Usage:   "of fs archive batch-set-built-in-type --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--node-id <id>", "help.flag.archiveNodeID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.fs.recycle.summary",
		Children: map[string]*command{},
	}
	recycle.Children["ls"] = &command{
		Name:    "ls",
		Summary: "help.fs.recycle.ls.summary",
		Usage:   "of fs recycle ls --library-id <id> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of fs recycle ls --library-id 1",
			"of fs recycle ls --library-id 1 --json",
		},
		Run: a.runFSRecycleList,
	}
	recycle.Children["clear"] = &command{
		Name:    "clear",
		Summary: "help.fs.recycle.clear.summary",
		Usage:   "of fs recycle clear --library-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary: "help.fs.recycle.restore.summary",
		Usage:   "of fs recycle restore --library-id <id> --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.trashNodeID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary: "help.fs.recycle.hard.summary",
		Usage:   "of fs recycle hard --library-id <id> --node-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.trashNodeID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.fs.path.summary",
		Children: map[string]*command{},
	}
	pathCmd.Children["resolve"] = &command{
		Name:    "resolve",
		Summary: "help.fs.path.resolve.summary",
		Usage:   "of fs path resolve --library-id <id> --path </a/b> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--path <path>", "help.flag.resolvePath"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.config.summary",
		Children: map[string]*command{},
	}
	config.Children["show"] = &command{
		Name:    "show",
		Summary: "help.config.show.summary",
		Usage:   "of config show [--json]",
		Flags: []commandFlag{
			{"--json", "help.flag.json"},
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
		Summary:  "help.browser-map.summary",
		Children: map[string]*command{},
	}
	browserMap.Children["ls"] = &command{
		Name:    "ls",
		Summary: "help.browser-map.ls.summary",
		Usage:   "of browser-map ls [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-map ls",
			"of browser-map ls --json",
		},
		Run: a.runBrowserMapList,
	}
	browserMap.Children["resolve"] = &command{
		Name:    "resolve",
		Summary: "help.browser-map.resolve.summary",
		Usage:   "of browser-map resolve --ext <ext> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--ext <ext>", "help.flag.mappingExtension"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-map resolve --ext excalidraw",
			"of browser-map resolve --ext txt --json",
		},
		Run: a.runBrowserMapResolve,
	}
	browserMap.Children["create"] = &command{
		Name:    "create",
		Summary: "help.browser-map.create.summary",
		Usage:   "of browser-map create --ext <ext> --url <url> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--ext <ext>", "help.flag.mappingExtension"},
			{"--url <url>", "help.flag.siteURL"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-map create --ext excalidraw --url https://excalidraw.com",
			"of browser-map create --ext txt --url https://example.test --dry-run --json",
		},
		Run: a.runBrowserMapCreate,
	}
	browserMap.Children["update"] = &command{
		Name:    "update",
		Summary: "help.browser-map.update.summary",
		Usage:   "of browser-map update --id <id> --ext <ext> --url <url> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--id <id>", "help.flag.mappingID"},
			{"--ext <ext>", "help.flag.mappingExtension"},
			{"--url <url>", "help.flag.siteURL"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-map update --id 3 --ext excalidraw --url https://excalidraw.com",
			"of browser-map update --id 3 --ext txt --url https://example.test --dry-run --json",
		},
		Run: a.runBrowserMapUpdate,
	}
	browserMap.Children["rm"] = &command{
		Name:    "rm",
		Summary: "help.browser-map.rm.summary",
		Usage:   "of browser-map rm --id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--id <id>", "help.flag.mappingID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.browser-bookmark.summary",
		Children: map[string]*command{},
	}
	browserBookmark.Children["tree"] = &command{
		Name:    "tree",
		Summary: "help.browser-bookmark.tree.summary",
		Usage:   "of browser-bookmark tree [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark tree",
			"of browser-bookmark tree --json",
		},
		Run: a.runBrowserBookmarkTree,
	}
	browserBookmark.Children["match"] = &command{
		Name:    "match",
		Summary: "help.browser-bookmark.match.summary",
		Usage:   "of browser-bookmark match --url <url> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--url <url>", "help.flag.matchURL"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark match --url https://example.com/path?utm=1",
			"of browser-bookmark match --url https://example.com/path --json",
		},
		Run: a.runBrowserBookmarkMatch,
	}
	browserBookmark.Children["create"] = &command{
		Name:    "create",
		Summary: "help.browser-bookmark.create.summary",
		Usage:   "of browser-bookmark create --title <title> [--kind <url|folder>] [--url <url>] [--parent-id <id>] [--icon-url <url>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--title <title>", "help.flag.requiredBookmarkTitle"},
			{"--kind <kind>", "help.flag.bookmarkKind"},
			{"--url <url>", "help.flag.bookmarkURLForKind"},
			{"--parent-id <id>", "help.flag.parentFolderID"},
			{"--icon-url <url>", "help.flag.bookmarkIconURL"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark create --title Example --url https://example.com",
			"of browser-bookmark create --title Work --kind folder --dry-run --json",
		},
		Run: a.runBrowserBookmarkCreate,
	}
	browserBookmark.Children["update"] = &command{
		Name:    "update",
		Summary: "help.browser-bookmark.update.summary",
		Usage:   "of browser-bookmark update --id <id> [--title <title>] [--url <url>] [--icon-url <url>] [--clear-icon] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--id <id>", "help.flag.bookmarkID"},
			{"--title <title>", "help.flag.bookmarkTitle"},
			{"--url <url>", "help.flag.bookmarkURL"},
			{"--icon-url <url>", "help.flag.bookmarkIconURL"},
			{"--clear-icon", "help.flag.clearBookmarkIcon"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark update --id 8 --title Example Home",
			"of browser-bookmark update --id 8 --clear-icon --dry-run --json",
		},
		Run: a.runBrowserBookmarkUpdate,
	}
	browserBookmark.Children["move"] = &command{
		Name:    "move",
		Summary: "help.browser-bookmark.move.summary",
		Usage:   "of browser-bookmark move --id <id> [--parent-id <id>] [--before-id <id>|--after-id <id>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--id <id>", "help.flag.bookmarkID"},
			{"--parent-id <id>", "help.flag.targetParentFolderID"},
			{"--before-id <id>", "help.flag.beforeID"},
			{"--after-id <id>", "help.flag.afterID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark move --id 8 --parent-id 2 --after-id 5",
			"of browser-bookmark move --id 8 --before-id 3 --dry-run --json",
		},
		Run: a.runBrowserBookmarkMove,
	}
	browserBookmark.Children["rm"] = &command{
		Name:    "rm",
		Summary: "help.browser-bookmark.rm.summary",
		Usage:   "of browser-bookmark rm --id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--id <id>", "help.flag.bookmarkID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of browser-bookmark rm --id 8",
			"of browser-bookmark rm --id 8 --dry-run --json",
		},
		Run: a.runBrowserBookmarkDelete,
	}
	browserBookmark.Children["import"] = &command{
		Name:    "import",
		Summary: "help.browser-bookmark.import.summary",
		Usage:   "of browser-bookmark import --file <path> [--source <label>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--file <path>", "help.flag.importFile"},
			{"--source <label>", "help.flag.importSource"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.upload.summary",
		Children: map[string]*command{},
	}
	upload.Children["file"] = &command{
		Name:    "file",
		Summary: "help.upload.file.summary",
		Usage:   "of upload file --library-id <id> (--file <path> | --stdin --name <name>) [--parent-id <id>] [--storage-provider <id>] [--conflict-policy <error|auto_rename|replace>] [--content-type <type>] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--file <path>", "help.flag.uploadFile"},
			{"--stdin", "help.flag.uploadStdin"},
			{"--name <name>", "help.flag.uploadName"},
			{"--parent-id <id>", "help.flag.parentNodeID"},
			{"--storage-provider <id>", "help.flag.storageProviderID"},
			{"--conflict-policy <p>", "help.flag.uploadConflictPolicy"},
			{"--content-type <type>", "help.flag.contentType"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of upload file --library-id 1 --file ./big.bin",
			"of upload file --library-id 1 --parent-id 100 --file ./report.pdf --conflict-policy auto_rename",
			"of upload file --library-id 1 --file ./video.mp4 --json",
			"of upload file --library-id 3 --parent-id 100 --storage-provider local --stdin --name video.mp4 --json",
		},
		Run: a.runUploadFile,
	}
	root.Children["upload"] = upload

	resourceMonitor := &command{
		Name:     "resource-monitor",
		Summary:  "help.resource-monitor.summary",
		Children: map[string]*command{},
	}
	resourceMonitor.Children["overview"] = &command{
		Name: "overview", Summary: "help.resource-monitor.overview.summary",
		Usage: "of resource-monitor overview --library-id <id> [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{"of resource-monitor overview --library-id 3 --json"},
		Run:      a.runResourceMonitorOverview,
	}
	resourceMonitor.Children["sample"] = &command{
		Name:    "sample",
		Summary: "help.resource-monitor.sample.summary",
		Usage:   "of resource-monitor sample [--library-id <id>] [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.optionalLibrary"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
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
		Summary:  "help.storage.summary",
		Children: map[string]*command{},
	}
	for _, kind := range []string{"image", "file"} {
		storage.Children["recover-"+kind] = a.recoveryCommand(kind)
	}
	storage.Children["attach-orphans"] = &command{
		Name: "attach-orphans", Summary: "help.storage.attach-orphans.summary",
		Usage: "of storage attach-orphans --library-id <id> --folder-name <name> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--folder-name <name>", "help.flag.attachFolderName"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{"of storage attach-orphans --library-id 3 --folder-name Recovered --dry-run --json"},
		Run:      a.runAttachOrphans,
	}
	storage.Children["cleanup-mounted"] = &command{
		Name: "cleanup-mounted", Summary: "help.storage.cleanup-mounted.summary",
		Usage: "of storage cleanup-mounted --library-id <id> --folder-id <id> --delete-bytes-from <alias> --keep-bytes-from <alias> (--dry-run | --plan <hash>) [--json] [--base-url <url>]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--folder-id <id>", "help.flag.cleanupMountedFolder"},
			{"--delete-bytes-from <alias>", "help.flag.cleanupMountedDelete"},
			{"--keep-bytes-from <alias>", "help.flag.cleanupMountedKeep"},
			{"--plan <hash>", "help.flag.cleanupMountedPlan"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
			{"--base-url <url>", "help.flag.baseURL"},
		},
		Examples: []string{"of storage cleanup-mounted --library-id 3 --folder-id 100 --delete-bytes-from local-minio --keep-bytes-from win-minio --dry-run --json"},
		Run:      a.runCleanupMounted,
	}
	storage.Children["migrate"] = &command{
		Name:    "migrate",
		Summary: "help.storage.migrate.summary",
		Usage:   "of storage migrate --library-id <id> (--node-id <id>|--node-ids <id,id,...>) --target-provider <alias> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.migrationRoot"},
			{"--node-ids <id,id,...>", "help.flag.migrationRoots"},
			{"--target-provider <alias>", "help.flag.targetProvider"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of storage migrate --library-id 3 --node-id 100 --target-provider win-minio --dry-run",
			"of storage migrate --library-id 3 --node-id 100 --target-provider win-minio --json",
			"of storage migrate --library-id 3 --node-ids 100,110 --target-provider local-minio --dry-run --json",
		},
		Run: a.runStorageMigrate,
	}
	storage.Children["distribution"] = &command{
		Name:    "distribution",
		Summary: "help.storage.distribution.summary",
		Usage:   "of storage distribution --library-id <id> --node-id <id> [--group-by provider|bucket] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--node-id <id>", "help.flag.rootNodeID"},
			{"--group-by <kind>", "help.flag.groupBy"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of storage distribution --library-id 1 --node-id 100",
			"of storage distribution --library-id 3 --node-id 100 --group-by bucket --json",
		},
		Run: a.runStorageDistribution,
	}
	migration := &command{
		Name:     "migration",
		Summary:  "help.storage.migration.summary",
		Children: map[string]*command{},
	}
	migration.Children["ls"] = &command{
		Name:    "ls",
		Summary: "help.storage.migration.ls.summary",
		Usage:   "of storage migration ls [--library-id <id>] [--status running,pending] [--limit <n>] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--library-id <id>", "help.flag.libraryFilter"},
			{"--status <list>", "help.flag.statusFilter"},
			{"--limit <n>", "help.flag.maxResults"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of storage migration ls --library-id 1",
			"of storage migration ls --status running,pending --json",
		},
		Run: a.runMigrationList,
	}
	migration.Children["status"] = &command{
		Name:    "status",
		Summary: "help.storage.migration.status.summary",
		Usage:   "of storage migration status --task-id <id> [--items] [--base-url <url>] [--json]",
		Flags: []commandFlag{
			{"--task-id <id>", "help.flag.taskID"},
			{"--items", "help.flag.includeTaskItems"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of storage migration status --task-id mtk_xyz",
			"of storage migration status --task-id mtk_xyz --items --json",
		},
		Run: a.runMigrationStatus,
	}
	migration.Children["cancel"] = &command{
		Name:    "cancel",
		Summary: "help.storage.migration.cancel.summary",
		Usage:   "of storage migration cancel --task-id <id> [--base-url <url>] [--dry-run] [--json]",
		Flags: []commandFlag{
			{"--task-id <id>", "help.flag.taskID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--dry-run", "help.flag.dryRun"},
			{"--json", "help.flag.json"},
		},
		Examples: []string{
			"of storage migration cancel --task-id mtk_xyz",
			"of storage migration cancel --task-id mtk_xyz --dry-run --json",
		},
		Run: a.runMigrationCancel,
	}
	storage.Children["migration"] = migration
	root.Children["storage"] = storage

	root.populateGroupUsage("of")
	return root
}

// 组用法和子命令列表共用命令树。根用法、叶子用法仍保留各自的参数约束。
func (cmd *command) populateGroupUsage(path string) {
	for name, child := range cmd.Children {
		if len(child.Children) != 0 {
			childPath := path + " " + name
			choices := slices.Sorted(maps.Keys(child.Children))
			child.Usage = childPath + " <" + strings.Join(choices, "|") + "> [flags]"
			child.populateGroupUsage(childPath)
		}
	}
}

func (a *App) printCommandHelpTo(cmd *command, out io.Writer, options helpOptions) {
	if cmd == nil {
		return
	}
	if out == nil {
		out = a.stderr
	}

	if cmd.Summary != "" {
		fmt.Fprintf(out, "%s\n\n", a.locale.text(cmd.Summary, nil))
	}

	if usage := strings.TrimSpace(cmd.Usage); usage != "" {
		fmt.Fprintf(out, "%s:\n  %s\n", a.locale.text("help.usage", nil), usage)
	}

	if len(cmd.Children) > 0 {
		fmt.Fprintf(out, "\n%s:\n", a.locale.text("help.commands", nil))
		for _, key := range slices.Sorted(maps.Keys(cmd.Children)) {
			child := cmd.Children[key]
			if child == nil {
				continue
			}
			fmt.Fprintf(out, "  %-12s %s\n", key, a.locale.text(child.Summary, nil))
		}
	}

	if len(cmd.Flags) > 0 {
		fmt.Fprintf(out, "\n%s:\n", a.locale.text("help.flags", nil))
		for _, flag := range cmd.Flags {
			if flag.description == "" {
				fmt.Fprintf(out, "  %s\n", flag.syntax)
				continue
			}
			fmt.Fprintf(out, "  %-28s %s\n", flag.syntax, a.locale.text(flag.description, nil))
		}
	}

	if len(cmd.Examples) > 0 && options.showExamples {
		fmt.Fprintf(out, "\n%s:\n", a.locale.text("help.examples", nil))
		for _, example := range cmd.Examples {
			if strings.TrimSpace(example) == "" {
				continue
			}
			fmt.Fprintf(out, "  %s\n", example)
		}
	} else if len(cmd.Examples) > 0 && len(cmd.Children) == 0 {
		fmt.Fprintf(out, "\n%s:\n", a.locale.text("help.tip", nil))
		fmt.Fprintf(out, "  %s\n", a.locale.text("help.examplesTip", nil))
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
			return nil, nil, cliMessageError{key: "error.unexpectedHelpPath", args: messageArgs{"token": token}}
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
			return helpOptions{}, cliMessageError{key: "error.unknownHelpOption", args: messageArgs{"option": token}}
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
