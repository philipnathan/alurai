package flow

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"
	"text/template/parse"
)

var (
	templateExecPrefix = regexp.MustCompile(`^template: ([^:]+):(\d+)(?::(\d+))?: executing `)
	templateMissingKey = regexp.MustCompile(`^template: ([^:]+):(\d+)(?::(\d+))?: executing "[^"]*" at <[^>]*>: map has no entry for key "([A-Za-z0-9_-]+)"$`)
)

// safeTemplateExecError converts a text/template execution error into a safe
// diagnostic. Runtime errors can include evaluated model values (for example
// "range can't iterate over <value>"), so only the template name/position and
// a fixed set of author-controlled missing-key diagnostics are preserved.
func safeTemplateExecError(err error) error {
	msg := err.Error()
	if m := templateMissingKey.FindStringSubmatch(msg); m != nil {
		return fmt.Errorf("template %q execution failed at line %s, column %s: map has no entry for key %q", m[1], m[2], m[3], m[4])
	}
	if strings.Contains(msg, "error calling index: invalid use of .JSON:") {
		if strings.Contains(msg, ".Loop.Outcome") {
			return errors.New("invalid use of .Loop: field is not available in validated JSON output")
		}
		return errors.New("invalid use of .JSON: field is not available in validated JSON output")
	}
	if strings.Contains(msg, "invalid use of .File: referenced path was not loaded for this render") {
		return errors.New("invalid use of .File: referenced path was not loaded for this render")
	}
	if m := templateExecPrefix.FindStringSubmatch(msg); m != nil {
		line, col := m[2], m[3]
		if col == "" {
			col = "0"
		}
		return fmt.Errorf("template %q execution failed at line %s, column %s", m[1], line, col)
	}
	return errors.New("template execution failed")
}

// File returns the content of a file previously validated and loaded for the
// current render. It never reads the filesystem itself.
func (d TemplateData) File(path string) (string, error) {
	if !d.fileAccess {
		return "", fmt.Errorf("invalid use of .File: file access is not configured; use NewTemplateData with a project root")
	}
	content, ok := d.files[path]
	if !ok {
		// Never echo the argument: it may be dynamic input or model output if a
		// future validation gap ever lets a non-literal receiver reach runtime.
		return "", fmt.Errorf("invalid use of .File: referenced path was not loaded for this render")
	}
	return content, nil
}

// Render renders a prompt with text/template and missingkey=error.
// Referencing a step or key that does not exist returns an error.
//
// Before executing the template, every {{ .File "path" }} action is validated
// and its literal path is read through the bounded regular-file reader. The
// loaded contents are returned by the .File method as literal string data, so
// template delimiters inside the referenced file are never evaluated.
func Render(tmpl string, data TemplateData) (string, error) {
	t, err := template.New("prompt").Funcs(template.FuncMap{"index": safeIndex}).Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}

	refs, err := validateFileActions(t)
	if err != nil {
		return "", err
	}
	if err := validateJSONActions(t, data); err != nil {
		return "", err
	}

	if len(refs) > 0 {
		if !data.fileAccess {
			return "", fmt.Errorf(`invalid use of .File: file access is not configured; use NewTemplateData with a project root`)
		}
		files := make(map[string]string, len(refs))
		for _, ref := range refs {
			resolved := resolvePromptFile(data.projectRoot, ref)
			content, rerr := readBoundedRegularFile(resolved, MaxPromptFileBytes)
			if rerr != nil {
				return "", promptFileError(ref, resolved, rerr)
			}
			files[ref] = string(content)
		}
		data.files = files
	}

	if data.Steps == nil {
		data.Steps = map[string]StepOutput{}
	}
	if data.Loop.Outcome == nil {
		data.Loop.Outcome = JSONObject{}
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", safeTemplateExecError(err)
	}
	return buf.String(), nil
}

func resolvePromptFile(root, ref string) string {
	if filepath.IsAbs(ref) {
		return filepath.Clean(ref)
	}
	return filepath.Join(root, ref)
}

func promptFileError(ref, resolved string, err error) error {
	var fe *boundedFileError
	if errors.As(err, &fe) {
		switch fe.kind {
		case boundedFileNotFound:
			return fmt.Errorf("prompt file %q: file not found (resolved to %q)", ref, resolved)
		case boundedFileDirectory:
			return fmt.Errorf("prompt file %q: is a directory, not a file (resolved to %q)", ref, resolved)
		case boundedFileNotRegular:
			return fmt.Errorf("prompt file %q: is not a regular file (resolved to %q)", ref, resolved)
		case boundedFileTooLarge:
			if fe.size >= 0 {
				return fmt.Errorf("prompt file %q: is too large (%d bytes; limit %d bytes) (resolved to %q)", ref, fe.size, fe.limit, resolved)
			}
			return fmt.Errorf("prompt file %q: is too large (limit %d bytes) (resolved to %q)", ref, fe.limit, resolved)
		default:
			return fmt.Errorf("prompt file %q: %v (resolved to %q)", ref, fe, resolved)
		}
	}
	return fmt.Errorf("prompt file %q: %v (resolved to %q)", ref, err, resolved)
}

func invalidFileUse(reason string) error {
	return fmt.Errorf("invalid use of .File: %s", reason)
}

func isFileField(f *parse.FieldNode) bool {
	return f != nil && len(f.Ident) > 0 && f.Ident[0] == "File"
}

func variableSelectsFile(v *parse.VariableNode) bool {
	if v == nil {
		return false
	}
	for _, ident := range v.Ident[1:] {
		if ident == "File" {
			return true
		}
	}
	return false
}

func chainSelectsFile(c *parse.ChainNode) bool {
	if c == nil {
		return false
	}
	for _, field := range c.Field {
		if field == "File" {
			return true
		}
	}
	return false
}

// validateFileActions walks every parsed template tree, including templates
// associated through define/block, and validates all .File uses. It returns the
// literal paths in first-occurrence order without duplicates.
func validateFileActions(t *template.Template) ([]string, error) {
	var refs []string
	seen := make(map[string]bool)
	templates := t.Templates()
	sort.Slice(templates, func(i, j int) bool { return templates[i].Name() < templates[j].Name() })
	for _, tt := range templates {
		if tt.Tree == nil || tt.Tree.Root == nil {
			continue
		}
		w := &fileActionWalker{refs: &refs, seen: seen}
		if err := w.walk(tt.Tree.Root); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

type fileActionWalker struct {
	refs *[]string
	seen map[string]bool
}

func (w *fileActionWalker) addRef(path string) {
	if !w.seen[path] {
		w.seen[path] = true
		*w.refs = append(*w.refs, path)
	}
}

func (w *fileActionWalker) walk(n parse.Node) error {
	switch n := n.(type) {
	case nil:
		return nil
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := w.walk(child); err != nil {
				return err
			}
		}
		return nil
	case *parse.ActionNode:
		return w.walkPipe(n.Pipe)
	case *parse.PipeNode:
		return w.walkPipe(n)
	case *parse.CommandNode:
		return w.walkCommand(n)
	case *parse.IfNode:
		if err := w.walkPipe(n.Pipe); err != nil {
			return err
		}
		if err := w.walk(n.List); err != nil {
			return err
		}
		return w.walk(n.ElseList)
	case *parse.RangeNode:
		if err := w.walkPipe(n.Pipe); err != nil {
			return err
		}
		if err := w.walk(n.List); err != nil {
			return err
		}
		return w.walk(n.ElseList)
	case *parse.WithNode:
		if err := w.walkPipe(n.Pipe); err != nil {
			return err
		}
		if err := w.walk(n.List); err != nil {
			return err
		}
		return w.walk(n.ElseList)
	case *parse.TemplateNode:
		return w.walkPipe(n.Pipe)
	case *parse.FieldNode:
		if isFileField(n) {
			return invalidFileUse(`must be called directly as {{ .File "path" }}`)
		}
		return nil
	case *parse.VariableNode:
		if variableSelectsFile(n) {
			return invalidFileUse(`must be called directly as {{ .File "path" }}`)
		}
		return nil
	case *parse.ChainNode:
		if chainSelectsFile(n) {
			return invalidFileUse(`must be called directly as {{ .File "path" }}`)
		}
		return w.walk(n.Node)
	default:
		return nil
	}
}

func (w *fileActionWalker) walkPipe(p *parse.PipeNode) error {
	if p == nil {
		return nil
	}
	for _, cmd := range p.Cmds {
		if err := w.walkCommand(cmd); err != nil {
			return err
		}
	}
	return nil
}

func (w *fileActionWalker) walkCommand(c *parse.CommandNode) error {
	if c == nil || len(c.Args) == 0 {
		return nil
	}
	if fn, ok := c.Args[0].(*parse.FieldNode); ok && isFileField(fn) {
		if len(fn.Ident) != 1 {
			return invalidFileUse(`must be called directly as {{ .File "path" }}`)
		}
		if len(c.Args) != 2 {
			return invalidFileUse(fmt.Sprintf("expected exactly one string literal argument, got %d", len(c.Args)-1))
		}
		sn, ok := c.Args[1].(*parse.StringNode)
		if !ok {
			return invalidFileUse("path must be a non-empty string literal")
		}
		if sn.Text == "" {
			return invalidFileUse("path must not be empty")
		}
		w.addRef(sn.Text)
		return nil
	}
	for _, arg := range c.Args {
		if err := w.walk(arg); err != nil {
			return err
		}
	}
	return nil
}
