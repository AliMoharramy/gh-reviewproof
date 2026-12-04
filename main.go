package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/AliMoharramy/gh-reviewproof/internal/cli"
)

func main() {
	os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr *os.File) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return cli.RunContext(ctx, args, stdout, stderr)
}
