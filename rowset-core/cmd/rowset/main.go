package main

import (
	"log/slog"
	"os"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/app"
)

var version = "dev"

func main() {
	if err := app.Run(os.Args[1:], version); err != nil {
		slog.Error("rowset stopped", "error", err)
		os.Exit(1)
	}
}
