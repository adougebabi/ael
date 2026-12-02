// Command ael-v3 is the v3 client and server while the v2 command still
// lives in cmd/ael. It replaces cmd/ael when the old code is removed.
package main

import (
	"os"

	"ael/internal/cli"
)

func main() { os.Exit(cli.Run(cli.DefaultEnv(), os.Args[1:])) }
