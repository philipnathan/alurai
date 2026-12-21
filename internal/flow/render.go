package flow

import (
	"bytes"
	"text/template"
)

// Render renders a prompt with text/template and missingkey=error.
// Referencing a step or key that does not exist returns an error.
func Render(tmpl string, data TemplateData) (string, error) {
	t, err := template.New("prompt").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	if data.Steps == nil {
		data.Steps = map[string]StepOutput{}
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
