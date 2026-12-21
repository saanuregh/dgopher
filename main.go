// DGopher is a native database client for SQL databases, Redis and MongoDB,
// drawn by MyGo without a webview. docs/engines.md lists the engines it supports.
package main

import (
	"fmt"
	"os"

	"dgopher/internal/app"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

func main() {
	// First, before any work: when an ACP agent started this binary as its
	// tool relay, this serves DGopher's chat tools and exits.
	agent.EnableToolRelay()
	app.Changelog = changelogText
	if err := app.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dgopher:", err)
		os.Exit(1)
	}
}
