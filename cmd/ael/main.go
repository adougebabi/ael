// Command ael is the AEL client for agents and people in a checkout, and
// the server that keeps tasks, decisions, verification and reports.
package main

import (
	"os"

	"ael/internal/cli"
	"ael/internal/webui"
)

func main() {
	cli.Dashboard = webui.FS()
	os.Exit(cli.Run(cli.DefaultEnv(), os.Args[1:]))
}
