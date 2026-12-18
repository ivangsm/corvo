// Command corvo is the Corvo command-line client.
package main

import (
	"context"
	"os"

	"github.com/ivangsm/corvo/internal/cli"
)

func main() {
	code := cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv)
	os.Exit(code)
}
