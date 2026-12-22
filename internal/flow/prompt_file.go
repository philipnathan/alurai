package flow

import (
	"errors"
	"path/filepath"
)

// PromptTemplate returns the prompt template source for a step.
//
// For an inline prompt it returns Step.Prompt. When PromptFile is set, it
// resolves the path against projectRoot (the same root used for {{ .File }}:
// absolute paths are used as-is, relative paths resolve against projectRoot),
// reads a regular readable file of at most MaxPromptFileBytes, and returns the
// literal file content as the template source. The file is loaded on every
// call, so validation and each runtime attempt read the current content.
func (s Step) PromptTemplate(projectRoot string) (string, error) {
	if s.PromptFile == "" {
		return s.Prompt, nil
	}
	if s.Prompt != "" {
		return "", errors.New("step has both prompt and prompt_file")
	}
	root := projectRoot
	if root == "" {
		root = "."
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	resolved := resolvePromptFile(root, s.PromptFile)
	content, err := readBoundedRegularFile(resolved, MaxPromptFileBytes)
	if err != nil {
		return "", promptFileError(s.PromptFile, resolved, err)
	}
	return string(content), nil
}
