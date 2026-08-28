package main

import (
	"os"

	"github.com/nkbud/ytcrawl/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
