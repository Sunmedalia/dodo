package main

import (
	"flag"
	"fmt"
	"os"

	"dodo/internal/archcheck"
)

func main() {
	root := flag.String("root", ".", "module root directory")
	flag.Parse()

	violations, err := archcheck.CheckModule(*root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "archcheck error: %v\n", err)
		os.Exit(2)
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, v.String())
		}
		os.Exit(1)
	}
}
