package cli

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// 只核对命令路径与选项名。示例可省略必填值或只展示片段，不执行 shell 或命令处理器。
func TestCLIDocExamples(t *testing.T) {
	root := NewApp(io.Discard, io.Discard).root
	const quickstart = "docs/architecture/cli-minimal-quickstart.md"
	const readme = "cmd/cli/README.md"
	repo := os.DirFS("../../..")
	paths, err := fs.Glob(repo, "docs/architecture/*.md")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(paths, quickstart) {
		t.Fatalf("missing %s", quickstart)
	}
	for _, path := range append(paths, readme, "README.md") {
		data, err := fs.ReadFile(repo, path)
		if err != nil {
			t.Fatal(err)
		}
		manual := path == quickstart || path == readme
		count := 0
		lines := strings.Split(string(data), "\n")
		for i := 0; i < len(lines); i++ {
			start, line := i+1, strings.TrimSpace(lines[i])
			for strings.HasSuffix(line, "\\") && i+1 < len(lines) {
				i++
				line = strings.TrimSuffix(line, "\\") + strings.TrimSpace(lines[i])
			}
			parts := strings.Split(line, "`")
			for j, code := range parts {
				if len(parts) > 1 && j%2 == 0 {
					continue
				}
				ok, err := checkDocExample(root, code, manual)
				if err != nil {
					t.Errorf("%s:%d: %s: %v", path, start, code, err)
				}
				if ok {
					count++
				}
			}
		}
		if count > 0 {
			t.Logf("%s: %d examples", path, count)
		} else if manual {
			t.Errorf("%s: no CLI examples found", path)
		}
	}
}

var (
	docLiteral = regexp.MustCompile(`'[^']*'|"(?:\\.|[^"\\])*"`)
	docSuffix  = regexp.MustCompile(`\s+(?:#|>|\|\s+\w).*`)
	docOption  = regexp.MustCompile(`(?:^|[\n\[(|])--?([a-zA-Z][\w-]*)`)
)

// 仅在 CLI 手册中识别省略 of 的片段和前台会话数组，避免误判其他契约的 JSON。
func checkDocExample(root *command, code string, manual bool) (bool, error) {
	if manual && strings.HasPrefix(code, `["`) {
		args, err := parseSessionCommand(code)
		if err != nil {
			return true, err
		}
		return true, checkDocPath(root, args)
	}
	code = docLiteral.ReplaceAllString(code, "_")
	args := strings.Fields(docSuffix.ReplaceAllString(code, ""))
	for len(args) > 0 && strings.Contains(args[0], "=") {
		args = args[1:]
	}
	if len(args) < 2 {
		return false, nil
	}
	if args[0] == "of" || args[0] == "./bin/of" {
		args = args[1:]
	} else if !manual || root.Children[args[0]] == nil {
		return false, nil
	}
	if args[0] == "help" {
		path, flags, err := splitHelpPathAndOptions(args[1:])
		if err != nil {
			return true, err
		}
		if _, err := parseHelpOptions(flags); err != nil {
			return true, err
		}
		args = path
	}
	if len(args) > 0 && strings.HasPrefix(args[0], "<") {
		return false, nil // of <domain> <action> 等通用模板没有可核对的命令路径
	}
	return true, checkDocPath(root, args)
}

func checkDocPath(cmd *command, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "<") {
		return nil
	}
	if isHelpFlag(args[0]) {
		_, err := parseHelpOptions(args)
		return err
	}
	if strings.IndexAny(args[0], "-[(") != 0 {
		// 手册用 ls|create 或 tags/tags-update 并列命令，逐个核对共用选项。
		for _, name := range strings.Split(strings.ReplaceAll(args[0], "/", "|"), "|") {
			child := cmd.Children[name]
			if child == nil {
				return fmt.Errorf("unknown command %q under %s", name, cmd.Name)
			}
			if err := checkDocPath(child, args[1:]); err != nil {
				return err
			}
		}
		return nil
	}
	// TestCLICommandContracts 已双向核对每个命令的 Flags 与实际注册的 FlagSet。
	for _, match := range docOption.FindAllStringSubmatch(strings.Join(args, "\n"), -1) {
		if !slices.ContainsFunc(cmd.Flags, func(f commandFlag) bool {
			name, _, _ := strings.Cut(f.syntax, " ")
			return name == "--"+match[1]
		}) {
			return fmt.Errorf("unknown option --%s for %s", match[1], cmd.Name)
		}
	}
	return nil
}
