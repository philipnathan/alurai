package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"alurai/examples"
)

const installCommandUsage = `Usage: alurai install-command [-dir string] [-global] [-force]

Install the OpenCode /run-flow plugin. The plugin registers the /run-flow
command (and its alurai_run tool) directly in OpenCode, so no custom agent or
command markdown is needed.

Flags:
  -dir string  project root for the project-local plugin (default ".")
  -global      install into the global OpenCode config instead of a project
  -force       overwrite an existing plugin file
`

type installTarget struct {
	label   string
	path    string
	content string
}

type legacyInstallFile struct {
	label    string
	path     string
	isLegacy func([]byte) bool
}

func installTargets(base string) []installTarget {
	return []installTarget{
		{
			label:   "plugin alurai",
			path:    filepath.Join(base, "plugins", "alurai.ts"),
			content: examples.RunFlowPlugin,
		},
	}
}

// legacyInstallTargets are the files written by older Alurai versions. The
// installer removes them only when their content still matches an old Alurai
// template, so user-authored files are never deleted.
func legacyInstallTargets(base string) []legacyInstallFile {
	return []legacyInstallFile{
		{
			label:    "command /run-flow",
			path:     filepath.Join(base, "commands", "run-flow.md"),
			isLegacy: isLegacyRunFlowCommand,
		},
		{
			label:    "agent alurai-runner",
			path:     filepath.Join(base, "agents", "alurai-runner.md"),
			isLegacy: isLegacyRunFlowAgent,
		},
	}
}

func isLegacyRunFlowCommand(data []byte) bool {
	s := string(data)
	return strings.Contains(s, "agent: alurai-runner") && strings.Contains(s, "/run-flow")
}

func isLegacyRunFlowAgent(data []byte) bool {
	s := string(data)
	return strings.Contains(s, "You are the Alurai flow runner.") && strings.Contains(s, "alurai_run")
}

func resolveGlobalConfigDir(xdgConfigHome, home string) (string, error) {
	if xdgConfigHome != "" {
		return filepath.Join(xdgConfigHome, "opencode"), nil
	}
	if home != "" {
		return filepath.Join(home, ".config", "opencode"), nil
	}
	return "", errors.New("cannot determine global OpenCode config directory")
}

func globalConfigDir() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return resolveGlobalConfigDir(xdg, "")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return resolveGlobalConfigDir("", home)
}

func cmdInstallCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install-command", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, installCommandUsage)
	}

	var dir string
	var global, force bool
	fs.StringVar(&dir, "dir", ".", "project root for the project-local plugin")
	fs.BoolVar(&global, "global", false, "install into the global OpenCode config")
	fs.BoolVar(&force, "force", false, "overwrite an existing plugin file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "error: too many arguments")
		fs.Usage()
		return 2
	}
	dirSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "dir" {
			dirSet = true
		}
	})
	if global && dirSet {
		_, _ = fmt.Fprintln(stderr, "error: -dir cannot be used with -global")
		return 2
	}

	var base string
	if global {
		configDir, err := globalConfigDir()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		base = configDir
	} else {
		info, err := os.Stat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				_, _ = fmt.Fprintf(stderr, "error: -dir directory %q not found\n", dir)
			} else {
				_, _ = fmt.Fprintf(stderr, "error: -dir directory %q cannot be accessed: %v\n", dir, err)
			}
			return 2
		}
		if !info.IsDir() {
			_, _ = fmt.Fprintf(stderr, "error: -dir %q is not a directory\n", dir)
			return 2
		}
		base = filepath.Join(dir, ".opencode")
	}

	targets := installTargets(base)
	if !force {
		for _, target := range targets {
			_, err := os.Stat(target.path)
			switch {
			case err == nil:
				_, _ = fmt.Fprintf(stderr, "error: file already exists: %q (use -force to overwrite)\n", target.path)
				return 1
			case !errors.Is(err, os.ErrNotExist):
				_, _ = fmt.Fprintf(stderr, "error: failed to check file %q: %v\n", target.path, err)
				return 1
			}
		}
	}

	for _, target := range targets {
		if err := os.MkdirAll(filepath.Dir(target.path), 0o755); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: failed to create directory for %s: %v\n", target.label, err)
			return 1
		}
		if err := os.WriteFile(target.path, []byte(target.content), 0o644); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: failed to write %s to %q: %v\n", target.label, target.path, err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "installed OpenCode %s at %s\n", target.label, target.path)
	}
	cleanupLegacyInstallFiles(base, stdout, stderr)
	return 0
}

func cleanupLegacyInstallFiles(base string, stdout, stderr io.Writer) {
	for _, legacy := range legacyInstallTargets(base) {
		data, err := os.ReadFile(legacy.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "warning: failed to inspect legacy %s at %q: %v\n", legacy.label, legacy.path, err)
			continue
		}
		if !legacy.isLegacy(data) {
			_, _ = fmt.Fprintf(stderr, "note: legacy file %q was left in place (content differs from an Alurai template); remove it manually if /run-flow conflicts\n", legacy.path)
			continue
		}
		if err := os.Remove(legacy.path); err != nil {
			_, _ = fmt.Fprintf(stderr, "warning: failed to remove legacy %s at %q: %v\n", legacy.label, legacy.path, err)
			continue
		}
		_, _ = fmt.Fprintf(stdout, "removed legacy OpenCode %s at %s\n", legacy.label, legacy.path)
	}
}
