package main

import (
	"os"

	"github.com/oioio-ai/ytcrawl/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
