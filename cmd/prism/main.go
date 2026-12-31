package main

import (
	"os"

	"github.com/provasign/prism/v2/internal/cli"
	"github.com/provasign/prism/v2/internal/grove"
)

func main() {
	grove.LimitMemory()
	os.Exit(cli.Run(os.Args[1:]))
}
