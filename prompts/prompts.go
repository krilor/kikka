// Package prompts provides the Markdown prompts embedded in Kikka.
package prompts

import (
	"embed"
	"strings"
)

//go:embed *.md
var files embed.FS

// Prompt holds a Markdown body and its context type from front matter.
type Prompt struct {
	Type string
	Body string
}

var (
	system      = load("system.md")
	sandbox     = load("sandbox.md")
	toolSummary = load("tool-summary.md")
)

func System() Prompt      { return system }
func Sandbox() Prompt     { return sandbox }
func ToolSummary() Prompt { return toolSummary }

// load reads the built-in front matter format: one `title` line followed by one `type` line.
// A malformed built-in prompt is a source error, not a runtime configuration error.
func load(name string) Prompt {
	data, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	text, opened := strings.CutPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "---\n")
	header, body, closed := strings.Cut(text, "\n---\n")
	titleLine, typeLine, hasTypeLine := strings.Cut(header, "\n")
	title, titled := strings.CutPrefix(titleLine, "title: ")
	kind, typed := strings.CutPrefix(typeLine, "type: ")
	body = strings.TrimSpace(body)
	if !opened || !closed || !titled || strings.TrimSpace(title) == "" || !hasTypeLine || !typed ||
		len(strings.Fields(kind)) != 1 || strings.TrimSpace(kind) != kind || body == "" {
		panic("invalid front matter or empty body in prompts/" + name)
	}
	return Prompt{Type: kind, Body: body}
}
