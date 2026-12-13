package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Canepro/labrig/internal/cli"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	app := cli.NewApp()
	os.Exit(app.Run(ctx, os.Args[1:]))
}
