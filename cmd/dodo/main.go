package main

import (
	"fmt"
	"os"

	"dodo/internal/cli"
	"dodo/internal/daemon"
)

var (
	version = "0.1.6"
	buildID = "dev"
)

func main() {
	if len(os.Args) >= 3 && os.Args[1] == daemon.SpawnHelperArg {
		if err := daemon.RunSpawnHelper(os.Args[2:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	code, err := cli.Run(os.Args[1:], cli.BuildInfo{
		Version: version,
		BuildID: buildID,
	}, buildRuntimeHooks())
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo:", err)
		if code == 0 {
			code = 1
		}
		os.Exit(code)
	}
	if code != 0 {
		os.Exit(code)
	}
}
