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
		Dir:    dataDir(home, os.Getenv("CTX_DIR"), os.Getenv("OBSIDIAN_VAULT"), os.Getenv("XDG_DATA_HOME")),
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

// dataDir resolves the state directory. CTX_DIR wins, then OBSIDIAN_VAULT
// (stored under its .learn/ctx subdirectory), then XDG_DATA_HOME/ctx, and
// finally ~/.local/share/ctx. A relative XDG_DATA_HOME is ignored.
func dataDir(home, override, vault, dataHome string) string {
	if override != "" {
		return override
	}
	if vault != "" {
		return filepath.Join(vault, ".learn", "ctx")
	}
	if !filepath.IsAbs(dataHome) {
		dataHome = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dataHome, "ctx")
}
