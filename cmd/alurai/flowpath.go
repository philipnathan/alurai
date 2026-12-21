package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"alurai/internal/flow"
)

// resolveFlowPath selects the flow file without chdir:
// explicit (if set) -> default flow candidates (project flows, legacy project
// flow, global flows, legacy global flow).
// The returned path for an explicit argument is kept as-is.
func resolveFlowPath(explicit, dir, globalPath string) (string, error) {
	if explicit != "" {
		if err := ensureFlowFile(explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}

	candidates := defaultFlowCandidates(dir, globalPath)
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil {
			if err := checkFlowFileInfo(candidate, info); err != nil {
				return "", err
			}
			return candidate, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("failed to check flow file %q: %w", candidate, err)
		}
	}
	return "", fmt.Errorf("flow file not found; searched: %s", strings.Join(candidates, ", "))
}

func defaultFlowCandidates(dir, globalPath string) []string {
	candidates := []string{
		filepath.Join(dir, ".alurai", "flows", "flow.yaml"),
		filepath.Join(dir, ".alurai", "flow.yaml"),
	}
	if globalPath != "" {
		globalDir := filepath.Dir(globalPath)
		candidates = append(candidates,
			filepath.Join(globalDir, "flows", "flow.yaml"),
			globalPath,
		)
	}
	return candidates
}

// namedFlowCandidates returns the search order for a bare flow filename:
// project flows dir, legacy project .alurai dir, project root (legacy flag
// behavior), then the global flows dir and legacy global dir.
func namedFlowCandidates(name, projectRoot, globalPath string) []string {
	candidates := []string{
		filepath.Join(projectRoot, ".alurai", "flows", name),
		filepath.Join(projectRoot, ".alurai", name),
		filepath.Join(projectRoot, name),
	}
	if globalPath != "" {
		globalDir := filepath.Dir(globalPath)
		candidates = append(candidates,
			filepath.Join(globalDir, "flows", name),
			filepath.Join(globalDir, name),
		)
	}
	return candidates
}

func isBareFlowFilename(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	if filepath.IsAbs(value) {
		return false
	}
	return filepath.Base(value) == value && !strings.ContainsAny(value, `/\`)
}

// resolveFlagFlowPath resolves an explicit flow selected with -flow.
// A bare filename (e.g. ringkas-dokumen.yaml) is searched in the project
// flows directory first, then the global flows directory (with legacy
// locations kept as compatibility fallbacks). A value containing a path
// separator or an absolute path is resolved exactly relative to projectRoot
// (the -dir value for run, or cwd for validate) and never falls back.
// The result is always absolute and clean.
func resolveFlagFlowPath(value, projectRoot, globalPath string) (string, error) {
	if value == "" {
		return "", errors.New("-flow must not be empty")
	}
	if isBareFlowFilename(value) {
		rawCandidates := namedFlowCandidates(value, projectRoot, globalPath)
		candidates := make([]string, 0, len(rawCandidates))
		for _, candidate := range rawCandidates {
			abs, err := filepath.Abs(candidate)
			if err != nil {
				return "", fmt.Errorf("failed to resolve flow path %q: %w", candidate, err)
			}
			candidates = append(candidates, abs)
		}
		for _, candidate := range candidates {
			info, err := os.Stat(candidate)
			if err == nil {
				if err := checkFlowFileInfo(candidate, info); err != nil {
					return "", err
				}
				return candidate, nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("failed to check flow file %q: %w", candidate, err)
			}
		}
		msg := fmt.Sprintf("flow file %q not found", value)
		msg += "\nsearched:"
		for _, candidate := range candidates {
			msg += "\n  - " + candidate
		}
		if available := availableFlowNames(projectRoot, globalPath); len(available) > 0 {
			msg += "\navailable flows: " + strings.Join(available, ", ")
		}
		return "", errors.New(msg)
	}

	candidate := value
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(projectRoot, candidate)
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("failed to resolve flow path %q: %w", candidate, err)
	}
	if err := ensureFlowFile(abs); err != nil {
		return "", err
	}
	return abs, nil
}

// availableFlowNames lists flow YAML files in the project and global flow
// locations so a typo in a filename produces an actionable error.
func availableFlowNames(projectRoot, globalPath string) []string {
	dirs := []string{filepath.Join(projectRoot, ".alurai", "flows"), filepath.Join(projectRoot, ".alurai")}
	if globalPath != "" {
		globalDir := filepath.Dir(globalPath)
		dirs = append(dirs, filepath.Join(globalDir, "flows"), globalDir)
	}
	seen := make(map[string]struct{})
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			lower := strings.ToLower(name)
			if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
				seen[name] = struct{}{}
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// loadValidatedFlow loads and validates a flow file. Errors always name the
// flow file path so the user can trace validation failures to the exact file.
func loadValidatedFlow(path, projectRoot string) (*flow.Flow, error) {
	fl, err := flow.LoadFile(path)
	if err != nil {
		return nil, err
	}
	if err := flow.Validate(fl, projectRoot); err != nil {
		return nil, fmt.Errorf("flow %q is invalid: %w", path, err)
	}
	return fl, nil
}

func checkFlowFileInfo(path string, info fs.FileInfo) error {
	if info.IsDir() {
		return fmt.Errorf("flow path %q is a directory, not a file", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("flow path %q is not a regular file", path)
	}
	return nil
}

func ensureFlowFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("flow file not found: %q", path)
		}
		return fmt.Errorf("failed to check flow file %q: %w", path, err)
	}
	return checkFlowFileInfo(path, info)
}

// resolveGlobalFlowPath determines the legacy global flow location from
// XDG_CONFIG_HOME or the home directory. The canonical location is the flows/
// subdirectory next to it. It is a pure function to keep testing simple.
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
