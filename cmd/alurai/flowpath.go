package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// resolveFlowPath selects the flow file without chdir:
// explicit (if set) -> <dir>/.alurai/flow.yaml -> globalPath.
// The returned path for an explicit argument is kept as-is.
func resolveFlowPath(explicit, dir, globalPath string) (string, error) {
	if explicit != "" {
		if err := ensureFlowFile(explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}

	projectPath := filepath.Join(dir, ".alurai", "flow.yaml")
	candidates := []string{projectPath}
	if globalPath != "" {
		candidates = append(candidates, globalPath)
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil {
			if info.IsDir() {
				return "", fmt.Errorf("flow path %q is a directory, not a file", candidate)
			}
			return candidate, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("failed to check flow file %q: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("flow file not found; searched: %s", strings.Join(candidates, ", "))
}

func ensureFlowFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("flow file not found: %q", path)
		}
		return fmt.Errorf("failed to check flow file %q: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("flow path %q is a directory, not a file", path)
	}
	return nil
}

// resolveGlobalFlowPath determines the global flow location from XDG_CONFIG_HOME
// or the home directory. It is a pure function to keep testing simple.
func resolveGlobalFlowPath(xdgConfigHome, home string) string {
	if xdgConfigHome != "" {
		return filepath.Join(xdgConfigHome, "opencode", "alurai", "flow.yaml")
	}
	if home != "" {
		return filepath.Join(home, ".config", "opencode", "alurai", "flow.yaml")
	}
	return ""
}

// globalFlowPath reads the environment and the current process's home directory.
func globalFlowPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return resolveGlobalFlowPath(xdg, "")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return resolveGlobalFlowPath("", home)
}
