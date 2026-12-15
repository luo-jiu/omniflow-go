package cli

import (
	"flag"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCLICommandContracts(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(envBaseURL, "disabled://test")
	t.Setenv(envToken, "")
	t.Setenv(envUsername, "")
	app := NewApp(io.Discard, io.Discard)
	app.stdin = strings.NewReader("")
	kebab := regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	option := regexp.MustCompile(`--[A-Za-z0-9_-]+`)
	var visit func(*testing.T, *command, string)
	visit = func(t *testing.T, cmd *command, path string) {
		if cmd == nil || !strings.HasPrefix(cmd.Usage, path+" ") {
			t.Fatalf("expected usage for %s", path)
		}
		if len(cmd.Children) != 0 {
			if cmd.Run != nil {
				t.Errorf("command group %s is also executable", path)
			}
			names := slices.Sorted(maps.Keys(cmd.Children))
			if cmd != app.root {
				_, rest, _ := strings.Cut(cmd.Usage, "<")
				choices, _, _ := strings.Cut(rest, ">")
				actual := strings.Split(choices, "|")
				slices.Sort(actual)
				if !slices.Equal(actual, names) {
					t.Errorf("usage %q should list %v", cmd.Usage, names)
				}
			}
			for _, name := range names {
				t.Run(name, func(t *testing.T) {
					child := cmd.Children[name]
					if child == nil || child.Name != name || !kebab.MatchString(name) {
						t.Fatalf("invalid command %q", name)
					}
					visit(t, child, path+" "+name)
				})
			}
			return
		}
		if cmd.Run == nil {
			t.Fatal("missing command handler")
		}

		// 多余的位置参数必须在会话、文件或网络操作前被拒绝。保留处理器实际注册的 FlagSet 做双向核对。
		app.commandFlags = nil
		err := cmd.Run([]string{"unexpected-positional"})
		if failure, ok := err.(cliMessageError); !ok || failure.key != "error.unexpectedArguments" {
			t.Fatalf("unexpected positional argument: %v", err)
		}
		flags := app.commandFlags
		if flags == nil {
			t.Fatal("missing command flag set")
		}
		listed := make(map[string]bool)
		for _, help := range cmd.Flags {
			raw, _, hasValue := strings.Cut(help.syntax, " ")
			name, ok := strings.CutPrefix(raw, "--")
			if !ok || !kebab.MatchString(name) || listed[name] || help.description == "" {
				t.Errorf("invalid, duplicate or untranslated help flag: %q", help.syntax)
			}
			listed[name] = true
			registered := flags.Lookup(name)
			if registered == nil {
				t.Errorf("help advertises unsupported flag %s", raw)
				continue
			}
			boolean, ok := registered.Value.(interface{ IsBoolFlag() bool })
			if hasValue == (ok && boolean.IsBoolFlag()) {
				t.Errorf("help disagrees with flag value type: %q", help.syntax)
			}
		}
		usageOptions := option.FindAllString(cmd.Usage, -1)
		var registered []string
		flags.VisitAll(func(f *flag.Flag) {
			registered = append(registered, "--"+f.Name)
			if !listed[f.Name] {
				t.Errorf("--%s missing from help", f.Name)
			}
			if !strings.Contains(cmd.Usage, "[flags]") && !slices.Contains(usageOptions, "--"+f.Name) {
				t.Errorf("--%s missing from usage", f.Name)
			}
		})
		t.Logf("%s %s", path, strings.Join(registered, " "))
		// recover-* 预演的是本机文件写入，专用测试验证不落盘，不给 GET 请求添加提交语义。
		if listed["dry-run"] && path != "of storage recover-image" && path != "of storage recover-file" {
			if _, ok := previewInputs[strings.TrimPrefix(path, "of ")]; !ok {
				t.Errorf("missing dry-run transport test for %s", path)
			}
		}
		for _, line := range append([]string{cmd.Usage}, cmd.Examples...) {
			for _, raw := range option.FindAllString(line, -1) {
				if flags.Lookup(strings.TrimPrefix(raw, "--")) == nil {
					t.Errorf("unknown flag %s in %q", raw, line)
				}
			}
		}
	}
	visit(t, app.root, "of")
}
