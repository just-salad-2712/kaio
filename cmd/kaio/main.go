// Command kaio is the KAIO command-line interface.
package main

import (
	"os"

	"github.com/just-salad-2712/kaio/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdout, os.Stderr))
}
