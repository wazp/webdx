// Command webdx is a read-only web diagnostics toolkit.
package main

import (
	"os"

	"github.com/wazp/webdx/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdout, os.Stderr))
}
