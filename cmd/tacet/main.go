// Command tacet keeps secrets out of repositories: projects declare what
// they need in tacet.yml, values are resolved from a backend at run time.
package main

import (
	"os"

	"github.com/nema-im/tacet/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
