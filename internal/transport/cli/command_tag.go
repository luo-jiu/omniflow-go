package cli

import (
	"context"
	"errors"
	"flag"
	"strings"
)

func (a *App) buildTagCommands() *command {
	group := &command{
		Name:     "tag",
		Summary:  "help.tag.summary",
		Usage:    "of tag <ls|badges|create|update|rm> [flags]",
		Children: map[string]*command{},
	}
	summaries := map[string]messageKey{
		"ls":     "help.tag.ls.summary",
		"badges": "help.tag.badges.summary",
		"create": "help.tag.create.summary",
		"update": "help.tag.update.summary",
		"rm":     "help.tag.rm.summary",
	}
	for action, summary := range summaries {
		flags := []commandFlag{
			{"--library-id <id>", "help.flag.requiredLibraryID"},
			{"--base-url <url>", "help.flag.baseURL"},
			{"--json", "help.flag.json"},
		}
		usage := "of tag " + action + " --library-id <id>"
		switch action {
		case "ls":
			usage += " [--node-id <id>|--path </目录/文件>]"
			flags = append(flags,
				commandFlag{"--path <path>", "help.flag.tagsPath"},
				commandFlag{"--keyword <text>", "help.flag.tagKeyword"},
				commandFlag{"--dimension <text>", "help.flag.dimension"},
				commandFlag{"--limit <n>", "help.flag.pageSizeRange"},
				commandFlag{"--cursor <value>", "help.flag.nextCursor"},
				commandFlag{"--ids <ids>", "help.flag.ids"},
				commandFlag{"--node-id <id>", "help.flag.tagsNodeID"},
				commandFlag{"--enabled <0|1>", "help.flag.optionalStatusFilter"},
				commandFlag{"--usage <content|file_label>", "help.flag.filterTagUsage"},
				commandFlag{"--presets-only", "help.flag.presetsOnly"},
			)
		case "badges":
			flags = append(flags, commandFlag{"--node-ids <ids>", "help.flag.nodeIDs"})
			usage += " --node-ids <ids>"
		case "create", "update":
			flags = append(flags,
				commandFlag{"--name <text>", "help.flag.tagName"},
				commandFlag{"--dimension <text>", "help.flag.dimension"},
				commandFlag{"--color <hex>", "help.flag.tagColor"},
				commandFlag{"--text-color <hex>", "help.flag.tagTextColor"},
				commandFlag{"--description <text>", "help.flag.description"},
				commandFlag{"--sort-order <n>", "help.flag.sortOrder"},
				commandFlag{"--enabled <0|1>", "help.flag.enabled"},
				commandFlag{"--dry-run", "help.flag.dryRun"},
			)
			if action == "update" {
				flags = append(flags, commandFlag{"--id <id>", "help.flag.requiredTagID"})
				usage += " --id <id>"
			} else {
				flags = append(flags,
					commandFlag{"--usage <content|file_label>", "help.flag.tagUsage"},
					commandFlag{"--preset-key <key>", "help.flag.presetKey"},
				)
			}
		case "rm":
			flags = append(flags,
				commandFlag{"--id <id>", "help.flag.requiredTagID"},
				commandFlag{"--dry-run", "help.flag.dryRun"},
			)
			usage += " --id <id>"
		}
		group.Children[action] = &command{
			Name:    action,
			Summary: summary,
			Usage:   usage + " [flags]",
			Flags:   flags,
			Run:     func(args []string) error { return a.runTag(args, action) },
		}
	}
	group.Children["ls"].Examples = []string{"of tag ls --library-id 3 --keyword 日语 --limit 20 --json",
		"of tag ls --library-id 3 --path '/测试/测试说明.md' --usage file_label --json"}
	group.Children["create"].Examples = []string{"of tag create --library-id 3 --name 日语 --dimension language --dry-run --json"}
	group.Children["update"].Examples = []string{"of tag update --library-id 3 --id 12 --enabled 0 --dry-run --json"}
	group.Children["badges"].Examples = []string{"of tag badges --library-id 3 --node-ids 12,15 --json"}
	return group
}

func (a *App) runTag(args []string, action string) error {
	fs := a.newFlagSet("tag " + action)
	var libraryID, tagID, nodeID uint64
	var baseURL, name, dimension, color, textColor, description, keyword, cursor, ids, enabled string
	var usage, presetKey, nodeIDs, nodePath string
	var limit, sortOrder int
	var dryRun, jsonOut, presetsOnly bool
	fs.Uint64Var(&libraryID, "library-id", 0, "required library id")
	fs.StringVar(&baseURL, "base-url", "", "API base URL")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if action == "ls" {
		fs.StringVar(&keyword, "keyword", "", "literal name search")
		fs.StringVar(&dimension, "dimension", "", "category")
		fs.StringVar(&cursor, "cursor", "", "pagination cursor")
		fs.StringVar(&ids, "ids", "", "comma-separated IDs")
		fs.StringVar(&enabled, "enabled", "", "0 or 1")
		fs.Uint64Var(&nodeID, "node-id", 0, "direct node tags")
		fs.StringVar(&nodePath, "path", "", "direct tags on a file or folder at this path")
		fs.IntVar(&limit, "limit", 50, "page size")
		fs.StringVar(&usage, "usage", "", "content or file_label")
		fs.BoolVar(&presetsOnly, "presets-only", false, "list file label presets")
	} else if action == "badges" {
		fs.StringVar(&nodeIDs, "node-ids", "", "comma-separated node IDs")
	} else {
		fs.BoolVar(&dryRun, "dry-run", false, "validate without committing")
		if action != "create" {
			fs.Uint64Var(&tagID, "id", 0, "required tag id")
		} else {
			fs.StringVar(&usage, "usage", "", "content or file_label")
			fs.StringVar(&presetKey, "preset-key", "", "stable file label preset")
		}
		if action != "rm" {
			fs.StringVar(&name, "name", "", "tag name")
			fs.StringVar(&dimension, "dimension", "", "category")
			fs.StringVar(&color, "color", "", "tag color")
			fs.StringVar(&textColor, "text-color", "", "text color")
			fs.StringVar(&description, "description", "", "description")
			fs.StringVar(&enabled, "enabled", "", "0 or 1")
			fs.IntVar(&sortOrder, "sort-order", 0, "display order")
		}
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("--library-id is required")
	}
	if (action == "update" || action == "rm") && tagID == 0 {
		return errors.New("--id is required")
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if (action == "create" || provided["name"]) && strings.TrimSpace(name) == "" {
		return errors.New("--name must not be blank")
	}
	if provided["enabled"] && enabled != "0" && enabled != "1" {
		return errors.New("--enabled must be 0 or 1")
	}
	if usage != "" && usage != "content" && usage != "file_label" {
		return errors.New("--usage must be content or file_label")
	}
	if action == "badges" {
		parsed, err := parseTagDeltaIDs(nodeIDs)
		if err != nil || len(parsed) == 0 {
			return errors.New("--node-ids must contain 1 to 100 positive integers")
		}
	}
	if action == "ls" {
		if limit < 1 || limit > 100 {
			return errors.New("--limit must be between 1 and 100")
		}
		if provided["ids"] {
			parsed, err := parseTagDeltaIDs(ids)
			if err != nil {
				return err
			}
			if len(parsed) == 0 {
				return errors.New("--ids must not be empty")
			}
		}
		if provided["node-id"] || provided["path"] {
			if err := validateNodeSelector(fs, nodeID, nodePath); err != nil {
				return err
			}
		}
	}
	input := LibraryTagMutation{LibraryID: libraryID}
	if provided["name"] {
		input.Name = &name
	}
	if provided["dimension"] {
		input.Dimension = &dimension
	}
	if provided["usage"] {
		input.Usage = &usage
	}
	if provided["preset-key"] {
		input.PresetKey = &presetKey
	}
	if provided["color"] {
		input.Color = &color
	}
	if provided["text-color"] {
		input.TextColor = &textColor
	}
	if provided["description"] {
		input.Description = &description
	}
	if provided["sort-order"] {
		input.SortOrder = &sortOrder
	}
	if provided["enabled"] {
		value := 0
		if enabled == "1" {
			value = 1
		}
		input.Enabled = &value
	}
	if action == "update" && input.Name == nil && input.Dimension == nil && input.Color == nil && input.TextColor == nil && input.Description == nil && input.SortOrder == nil && input.Enabled == nil {
		return errors.New("provide at least one tag field to update")
	}
	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}
	var out map[string]any
	switch action {
	case "ls":
		ctx := context.Background()
		if provided["path"] {
			nodeID, err = client.resolveNodeDisplayPath(ctx, libraryID, nodePath, "")
			if err != nil {
				return err
			}
		}
		out, err = client.ListLibraryTags(ctx, LibraryTagQuery{
			LibraryID: libraryID, NodeID: nodeID, Keyword: keyword, Dimension: dimension, Usage: usage,
			PresetsOnly: presetsOnly, Cursor: cursor, IDs: ids, Enabled: enabled, Limit: limit,
		})
	case "badges":
		out, err = client.ListFileLabelBadges(context.Background(), libraryID, nodeIDs)
	case "rm":
		err = client.DeleteLibraryTag(context.Background(), libraryID, tagID, dryRun)
		out = map[string]any{"libraryId": libraryID, "tagId": tagID, "dryRun": dryRun}
	default:
		out, err = client.SaveLibraryTag(context.Background(), tagID, input, dryRun)
	}
	if err != nil {
		return err
	}
	if jsonOut || action == "badges" {
		return a.printJSON(out)
	}
	if action == "ls" {
		if entries, ok := out["entries"].([]any); ok {
			for _, entry := range entries {
				if item, ok := entry.(map[string]any); ok {
					a.printf("%v\t%v\t%v\n", item["id"], item["name"], item["dimension"])
				}
			}
		}
		if out["hasMore"] == true {
			a.printMessage("output.list.nextCursor", messageArgs{"cursor": out["nextCursor"]})
		}
		return nil
	}
	a.printMessage("output.tag.mutation.result", messageArgs{"action": action, "libraryID": libraryID, "dryRun": dryRun})
	return nil
}
