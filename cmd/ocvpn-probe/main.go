// ocvpn-probe — отбор живых нод для balanced-пула opencode VPN.
// T1: только разбор CLI; проба не реализована.
package main

import (
	"fmt"
	"os"

	"github.com/OTumanov/ocvpn/internal/config"
)

var exit = os.Exit

func main() {
	exit(run(os.Args[1:]))
}

func run(args []string) int {
	cfg, err := config.Parse(args, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: %v\n", err)
		return 2
	}
	_ = cfg
	fmt.Fprintln(os.Stderr, "not implemented")
	return 0
}
