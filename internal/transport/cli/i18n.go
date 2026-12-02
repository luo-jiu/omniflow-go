package cli

import (
	"embed"
	"encoding/json"
	"strings"
	"text/template"
)

type cliLocale string

const (
	zhCN cliLocale = "zh-CN"
	enUS cliLocale = "en-US"
)

type messageKey string
type messageArgs map[string]any

//go:embed locales/*.json
var cliLocaleFiles embed.FS

type messageCatalog map[messageKey]*template.Template

var cliCatalogs = map[cliLocale]messageCatalog{
	zhCN: loadCLICatalog(zhCN),
	enUS: loadCLICatalog(enUS),
}

func loadCLICatalog(locale cliLocale) messageCatalog {
	data, err := cliLocaleFiles.ReadFile("locales/" + string(locale) + ".json")
	if err != nil {
		panic(err)
	}
	var messages map[messageKey]string
	if err := json.Unmarshal(data, &messages); err != nil {
		panic(err)
	}
	catalog := make(messageCatalog, len(messages))
	for key, text := range messages {
		catalog[key] = template.Must(template.New(string(key)).Option("missingkey=error").Parse(text))
	}
	return catalog
}

func resolveCLILocale(getenv func(string) string) cliLocale {
	for _, name := range []string{"OMNIFLOW_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		value := strings.TrimSpace(getenv(name))
		if value == "" {
			continue
		}
		if end := strings.IndexAny(value, ".@"); end >= 0 {
			value = value[:end]
		}
		base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(value, "_", "-")), "-")
		switch base {
		case "en", "c", "posix":
			return enUS
		default:
			return zhCN
		}
	}
	return zhCN
}

func (locale cliLocale) text(key messageKey, args messageArgs) string {
	candidate := cliCatalogs[locale][key]
	if candidate != nil {
		var text strings.Builder
		if err := candidate.Execute(&text, args); err == nil {
			return text.String()
		}
	}
	if fallback := cliCatalogs[zhCN][key]; fallback != nil {
		var text strings.Builder
		if err := fallback.Execute(&text, args); err == nil {
			return text.String()
		}
	}
	return string(key)
}

// cliMessageError 在最终输出时读取译文，并保留脚本既有的诊断。
type cliMessageError struct {
	key        messageKey
	args       messageArgs
	legacyLang cliLocale
	cause      error
}

func (e cliMessageError) Error() string {
	locale := enUS
	if e.legacyLang == zhCN {
		locale = zhCN
	}
	label := locale.text(e.key, e.args)
	if e.cause != nil {
		return label + ": " + e.cause.Error()
	}
	return label
}

func (e cliMessageError) Unwrap() error {
	return e.cause
}
