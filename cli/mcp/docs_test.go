package mcp

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

const toolsDocPath = "../../docs/tools.md"

var update = flag.Bool("update", false, "write docs/tools.md from the tools rather than check it")

// toolsDoc is docs/tools.md: every tool by toolset, with what it does, from the tools themselves.
func toolsDoc(t *testing.T) string {
	t.Helper()

	list, err := Describe(everything)
	if err != nil {
		t.Fatal(err)
	}

	var b strings.Builder
	b.WriteString("# prawn mcp tools\n\n")
	b.WriteString("Made from the tools themselves by `go test ./cli/mcp -run TestToolsDoc -update`: edit the tools, not this file.\n\n")
	b.WriteString("Every tool only reads, except `verdict_record` and `verdict_delete`, which write to prawn's own database, never to GitHub, and load only with `--enable-write`. ")
	b.WriteString("`--toolsets` picks the groups below, and `core` always comes; `--allow-tools` and `--deny-tools` add and take away by name. [audits.md](audits.md) says what each audit finds.\n")

	for _, set := range ToolsetOrder {
		fmt.Fprintf(&b, "\n## %s\n\n| Tool | What it does |\n|---|---|\n", set)
		for _, tool := range list {
			if tool.Toolset != set {
				continue
			}
			name := "`" + tool.Name + "`"
			if tool.Kind != "read" {
				name += " (" + tool.Kind + ")"
			}
			fmt.Fprintf(&b, "| %s | %s |\n", name, strings.ReplaceAll(tool.Description, "|", `\|`))
		}
	}

	return b.String()
}

func TestToolsDoc(t *testing.T) {
	t.Parallel()

	want := toolsDoc(t)
	if *update {
		if err := os.WriteFile(toolsDocPath, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	got, err := os.ReadFile(toolsDocPath)
	if err != nil || string(got) != want {
		t.Error("docs/tools.md is not what the tools say: go test ./cli/mcp -run TestToolsDoc -update")
	}
}
