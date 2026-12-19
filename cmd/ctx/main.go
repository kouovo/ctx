package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ctx/internal/cli"
)

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ctx: find home dir: %v\n", err)
		os.Exit(1)
	}
	opts := cli.Options{
		Dir:    dataDir(home, os.Getenv("CTX_DIR"), os.Getenv("OBSIDIAN_VAULT")),
		Now:    time.Now(),
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	if err := cli.Run(os.Args[1:], opts); err != nil {
		fmt.Fprintf(os.Stderr, "ctx: %v\n", err)
		os.Exit(1)
	}
}

func dataDir(home, override, vault string) string {
	if override != "" {
		return override
	}
	if vault == "" {
		vault = filepath.Join(home, "dev", "obsidian")
	}
	return filepath.Join(vault, ".learn", "ctx")
}
