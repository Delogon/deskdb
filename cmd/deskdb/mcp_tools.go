package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Delogon/deskdb/internal/mcp"
)

// mcpToolsCommand is `deskdb mcp-tools --markdown [-o file]` (M6-A03): the
// reference of the MCP tools, generated from the registry. scripts/gen-api.sh
// writes docs/mcp-tools.md with it.
func mcpToolsCommand(args []string, stdout io.Writer) error {
	usage := errors.New("usage: deskdb mcp-tools --markdown [-o file]")
	var out string
	markdown := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--markdown":
			markdown = true
		case "-o":
			i++
			if i >= len(args) {
				return usage
			}
			out = args[i]
		default:
			return usage
		}
	}
	if !markdown {
		return usage
	}
	text := mcp.Markdown()
	if out == "" {
		_, err := fmt.Fprint(stdout, text)
		return err
	}
	return os.WriteFile(out, []byte(text), 0o644) //nolint:gosec // a document in the repository
}
