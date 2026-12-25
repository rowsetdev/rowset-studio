// Package app is the Rowset executable: its commands, the desktop workspace
// and the server set-up shared by every command.
package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Run runs the command named in args; version is what --version prints.
func Run(args []string, version string) error {
	if name := strings.ToLower(filepath.Base(os.Args[0])); name == "rowsetsh" || name == "rowsetsh.exe" {
		return runCLI("shell", args)
	}
	// CLI flags belong to their subcommand. The launch commands still accept the global --config flag as before.
	if len(args) > 0 {
		switch args[0] {
		case "connections", "query", "shell", "dataset":
			return runCLI(args[0], args[1:])
		}
	}
	command, configPath, err := parseArgs(args, "desktop")
	if err != nil {
		return err
	}
	if configPath != "" {
		if err := os.Setenv("ROWSET_CONFIG", configPath); err != nil {
			return err
		}
	}
	switch command {
	case "--version", "-V", "version":
		fmt.Printf("rowset %s\n", version)
		return nil
	case "--help", "-h", "help":
		printHelp(version)
		return nil
	case "desktop":
		return desktop()
	case "open":
		return launchStudio()
	case "start":
		return startDesktop()
	case "restart":
		return restartDesktop()
	case "desktop-stop", "stop":
		return stopDesktop()
	}
	return fmt.Errorf("unknown command %q; run rowset --help", command)
}

func parseArgs(args []string, defaultCommand string) (string, string, error) {
	command, configPath := defaultCommand, ""
	commandSet := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--config":
			index++
			if index >= len(args) || strings.TrimSpace(args[index]) == "" {
				return "", "", errors.New("--config requires a path")
			}
			configPath = args[index]
		case strings.HasPrefix(argument, "--config="):
			configPath = strings.TrimPrefix(argument, "--config=")
			if strings.TrimSpace(configPath) == "" {
				return "", "", errors.New("--config requires a path")
			}
		case !commandSet:
			command, commandSet = argument, true
		default:
			return "", "", fmt.Errorf("unexpected argument %q", argument)
		}
	}
	return command, configPath, nil
}

func printHelp(version string) {
	fmt.Printf("rowset %s\n\nUSAGE:\n  rowset open           start and open Rowset Studio\n  rowsetsh              select a connection and run queries interactively\n  rowset connections    list saved connections\n  rowset query          run a query from a script or pipeline\n  rowset dataset        add a local file as a DuckDB connection\n  rowset start          start the local service in the background\n  rowset stop           stop the local service and roll back open transactions\n  rowset restart        restart the local service\n  rowset --version\n", version)
}
