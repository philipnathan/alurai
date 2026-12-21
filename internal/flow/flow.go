// Package flow loads, normalizes, validates, and renders YAML v1 flows without
// I/O to a harness or model.
package flow

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// Flow is a single Alurai flow document.
type Flow struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
	Steps   []Step `yaml:"steps"`

	// Raw stores the original YAML bytes used for the flow.yaml snapshot.
	Raw []byte `yaml:"-"`
}

// Step is one ordered step inside a flow.
type Step struct {
	ID     string `yaml:"id"`
	Type   string `yaml:"type"`
	Prompt string `yaml:"prompt"`
	Agent  string `yaml:"agent"`
	Model  string `yaml:"model"`
}

// StepOutput is one step's output available to templates.
type StepOutput struct{ Output string }

// TemplateData is the data passed to text/template when rendering prompts.
type TemplateData struct {
	Input string
	Steps map[string]StepOutput
}

// Parse strictly decodes YAML (unknown fields rejected, single document only),
// then applies the defaults version=1 and type=agent.
func Parse(data []byte) (*Flow, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("flow content is empty")
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var f Flow
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("flow content is empty")
		}
		return nil, fmt.Errorf("invalid YAML format: %w", err)
	}

	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("flow must contain exactly one YAML document")
		}
		return nil, fmt.Errorf("invalid YAML format: %w", err)
	}

	f.Raw = append([]byte(nil), data...)
	applyDefaults(&f)
	return &f, nil
}

// MaxFlowFileBytes bounds how much of a flow file Alurai reads into memory.
const MaxFlowFileBytes = 1 << 20

// LoadFile reads a flow file and parses it. The regular-file check and the
// bounded read are performed on the same open handle so a path swapped after
// an earlier stat check cannot redirect the read to a FIFO/device or exceed the
// size limit.
func LoadFile(path string) (*Flow, error) {
	file, err := openFlowFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read flow file %q: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to read flow file %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("flow path %q is a directory, not a file", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("flow path %q is not a regular file", path)
	}
	if info.Size() > MaxFlowFileBytes {
		return nil, fmt.Errorf("flow file %q is too large (%d bytes; limit %d bytes)", path, info.Size(), MaxFlowFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxFlowFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read flow file %q: %w", path, err)
	}
	if len(data) > MaxFlowFileBytes {
		return nil, fmt.Errorf("flow file %q is too large (limit %d bytes)", path, MaxFlowFileBytes)
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("flow %q is invalid: %w", path, err)
	}
	return f, nil
}

func applyDefaults(f *Flow) {
	if f.Version == 0 {
		f.Version = 1
	}
	for i := range f.Steps {
		if f.Steps[i].Type == "" {
			f.Steps[i].Type = "agent"
		}
	}
}
