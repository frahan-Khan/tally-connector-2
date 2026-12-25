//go:build !windows

// tally-setup is the Windows setup of the Local Tally Agent; it does nothing on other systems.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "the setup runs on Windows only")
	os.Exit(1)
}
