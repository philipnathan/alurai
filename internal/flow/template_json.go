package flow

import (
	"fmt"
	"reflect"
	"sort"
	"text/template"
	"text/template/parse"
)

func invalidJSONUse(reason string) error {
	return fmt.Errorf("invalid use of .JSON: %s", reason)
}

func invalidLoopUse(reason string) error {
	return fmt.Errorf("invalid use of .Loop: %s", reason)
}

func invalidFailureUse(reason string) error {
	return fmt.Errorf("invalid use of .Failure: %s", reason)
}

func invalidHumanUse(reason string) error {
	return fmt.Errorf("invalid use of .Human: %s", reason)
}

// validateJSONActions walks every parsed template tree and enforces a
// fail-closed whitelist for .Steps/.JSON access:
//
//   - .Steps.<id>.Output (existing behavior)
//   - .Steps.<id>.JSON.<field> for a declared required field of a previous
//     step with an output contract
//   - index .Steps.<id>.JSON "<literal-field>" for the same fields, including
//     non-identifier names
//
// Every other form that touches .Steps or .JSON (whole maps, aliases, range,
// printf, with, template arguments, chain expressions, dynamic keys) is
// rejected before execution.
func validateJSONActions(t *template.Template, data TemplateData) error {
	templates := t.Templates()
	sort.Slice(templates, func(i, j int) bool { return templates[i].Name() < templates[j].Name() })
	contexts := templateRootContexts(t.Name(), templates)
	for _, tt := range templates {
		if tt.Tree == nil || tt.Tree.Root == nil {
			continue
		}
		w := &jsonActionWalker{data: data, ctx: contexts[tt.Name()]}
		if err := w.walk(tt.Tree.Root); err != nil {
			return err
		}
	}
	return nil
}

// templateDotContext tracks whether the current template tree's `$` variable
// and the current dot refer to the root TemplateData. Inside `with` and `range`
// blocks dot is rebound to a contextual value and safe to print or pass, while
// the root tree's dot and `$` remain rejected to prevent dumping template data.
type templateDotContext struct {
	treeRoot bool
	dotRoot  bool
}

func (c templateDotContext) withDot(dotRoot bool) templateDotContext {
	c.dotRoot = dotRoot
	return c
}

// templateRootContexts infers, for every parsed template tree, whether its
// invocation data may be the root TemplateData. The root template starts as
// root; defined templates are marked root when any invocation can pass root
// dot or `$` (directly or through another template). Unused templates default
// to root so validation stays fail-closed.
func templateRootContexts(rootName string, templates []*template.Template) map[string]templateDotContext {
	known := map[string]bool{rootName: true}
	root := map[string]bool{rootName: true}
	for changed := true; changed; {
		changed = false
		for _, tt := range templates {
			if tt.Tree == nil || tt.Tree.Root == nil || !known[tt.Name()] {
				continue
			}
			base := templateDotContext{treeRoot: root[tt.Name()], dotRoot: root[tt.Name()]}
			collectTemplateInvocations(tt.Tree.Root, base, func(name string, argRoot bool) {
				if !known[name] {
					known[name] = true
					root[name] = argRoot
					changed = true
					return
				}
				if argRoot && !root[name] {
					root[name] = true
					changed = true
				}
			})
		}
	}
	contexts := make(map[string]templateDotContext, len(templates))
	for _, tt := range templates {
		isRoot := true
		if known[tt.Name()] {
			isRoot = root[tt.Name()]
		}
		contexts[tt.Name()] = templateDotContext{treeRoot: isRoot, dotRoot: isRoot}
	}
	return contexts
}

func collectTemplateInvocations(n parse.Node, ctx templateDotContext, emit func(name string, argRoot bool)) {
	switch n := n.(type) {
	case nil:
		return
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, child := range n.Nodes {
			collectTemplateInvocations(child, ctx, emit)
		}
	case *parse.IfNode:
		collectTemplateInvocations(n.List, ctx, emit)
		collectTemplateInvocations(n.ElseList, ctx, emit)
	case *parse.RangeNode:
		collectTemplateInvocations(n.List, ctx.withDot(false), emit)
		collectTemplateInvocations(n.ElseList, ctx, emit)
	case *parse.WithNode:
		collectTemplateInvocations(n.List, ctx.withDot(false), emit)
		collectTemplateInvocations(n.ElseList, ctx, emit)
	case *parse.TemplateNode:
		emit(n.Name, templateArgMentionsRoot(n.Pipe, ctx))
	}
}

// templateArgMentionsRoot reports whether a template invocation's argument
// expression mentions root dot or root `$`. It is deliberately conservative:
// any mention marks the invoked template as potentially receiving root data.
func templateArgMentionsRoot(p *parse.PipeNode, ctx templateDotContext) bool {
	if p == nil {
		return false
	}
	for _, cmd := range p.Cmds {
		if nodeMentionsRoot(cmd, ctx) {
			return true
		}
	}
	return false
}

func nodeMentionsRoot(n parse.Node, ctx templateDotContext) bool {
	switch n := n.(type) {
	case nil:
		return false
	case *parse.DotNode:
		return ctx.dotRoot
	case *parse.VariableNode:
		return len(n.Ident) == 1 && n.Ident[0] == "$" && ctx.treeRoot
	case *parse.PipeNode:
		return templateArgMentionsRoot(n, ctx)
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeMentionsRoot(arg, ctx) {
				return true
			}
		}
	case *parse.ChainNode:
		return nodeMentionsRoot(n.Node, ctx)
	}
	return false
}

type jsonActionWalker struct {
	data TemplateData
	ctx  templateDotContext
}

func (w *jsonActionWalker) checkField(ident []string) error {
	if len(ident) == 0 {
		return nil
	}
	if ident[0] == "Steps" {
		return w.checkStepsParts(ident[1:])
	}
	if ident[0] == "Loop" {
		return w.checkLoopParts(ident[1:])
	}
	if ident[0] == "Failure" {
		return w.checkFailureParts(ident[1:])
	}
	if ident[0] == "Human" {
		return w.checkHumanParts(ident[1:])
	}
	for _, part := range ident {
		if part == "JSON" || part == "Steps" {
			return invalidJSONUse("access through aliases or non-standard paths is not allowed")
		}
		if part == "Loop" || part == "Outcome" {
			return invalidLoopUse("access through aliases or non-standard paths is not allowed")
		}
		if part == "Failure" {
			return invalidFailureUse("access through aliases or non-standard paths is not allowed")
		}
		if part == "Human" {
			return invalidHumanUse("access through aliases or non-standard paths is not allowed")
		}
	}
	return nil
}

// checkHumanParts enforces the fail-closed whitelist for .Human access:
// .Human.Feedback, .Human.Round, and .Human.PreviousOutput are allowed.
// Printing or aliasing the whole .Human object and deeper chains are rejected.
func (w *jsonActionWalker) checkHumanParts(parts []string) error {
	switch len(parts) {
	case 0:
		return invalidHumanUse("printing or aliasing the whole .Human object is not allowed")
	case 1:
		switch parts[0] {
		case "Feedback", "Round", "PreviousOutput":
			return nil
		default:
			return invalidHumanUse("only .Human.Feedback, .Human.Round, and .Human.PreviousOutput are supported")
		}
	default:
		return invalidHumanUse("access through nested fields or aliases is not allowed")
	}
}

// checkFailureParts enforces the fail-closed whitelist for .Failure access:
// .Failure.Step, .Failure.Round, and .Failure.Error are allowed. Printing or
// aliasing the whole .Failure object and deeper chains are rejected.
func (w *jsonActionWalker) checkFailureParts(parts []string) error {
	switch len(parts) {
	case 0:
		return invalidFailureUse("printing or aliasing the whole .Failure object is not allowed")
	case 1:
		switch parts[0] {
		case "Step", "Round", "Error":
			return nil
		default:
			return invalidFailureUse("only .Failure.Step, .Failure.Round, and .Failure.Error are supported")
		}
	default:
		return invalidFailureUse("access through nested fields or aliases is not allowed")
	}
}

// checkLoopParts enforces the fail-closed whitelist for .Loop access:
// .Loop.From, .Loop.Round, and .Loop.Outcome.<field> are allowed by shape.
// Printing or aliasing .Loop or .Loop.Outcome, unknown subfields, and deeper
// chains are rejected. Field availability in Outcome is checked at runtime by
// missingkey=error and safeIndex.
func (w *jsonActionWalker) checkLoopParts(parts []string) error {
	switch len(parts) {
	case 0:
		return invalidLoopUse("printing or aliasing the whole .Loop object is not allowed")
	case 1:
		switch parts[0] {
		case "From", "Round":
			return nil
		case "Outcome":
			return invalidLoopUse("printing or aliasing the whole .Loop.Outcome object is not allowed; reference a declared required field")
		default:
			return invalidLoopUse("only .Loop.From, .Loop.Round, and .Loop.Outcome.<required-field> are supported")
		}
	case 2:
		if parts[0] == "Outcome" {
			return nil
		}
		return invalidLoopUse("only .Loop.From, .Loop.Round, and .Loop.Outcome.<required-field> are supported")
	default:
		return invalidLoopUse("access through nested fields or aliases is not allowed")
	}
}

func loopPartsFromNode(n parse.Node) ([]string, bool) {
	switch n := n.(type) {
	case *parse.FieldNode:
		if len(n.Ident) > 0 && n.Ident[0] == "Loop" {
			return n.Ident[1:], true
		}
	case *parse.VariableNode:
		if len(n.Ident) >= 2 && n.Ident[0] == "$" && n.Ident[1] == "Loop" {
			return n.Ident[2:], true
		}
	}
	return nil, false
}

func failurePartsFromNode(n parse.Node) ([]string, bool) {
	switch n := n.(type) {
	case *parse.FieldNode:
		if len(n.Ident) > 0 && n.Ident[0] == "Failure" {
			return n.Ident[1:], true
		}
	case *parse.VariableNode:
		if len(n.Ident) >= 2 && n.Ident[0] == "$" && n.Ident[1] == "Failure" {
			return n.Ident[2:], true
		}
	}
	return nil, false
}

func humanPartsFromNode(n parse.Node) ([]string, bool) {
	switch n := n.(type) {
	case *parse.FieldNode:
		if len(n.Ident) > 0 && n.Ident[0] == "Human" {
			return n.Ident[1:], true
		}
	case *parse.VariableNode:
		if len(n.Ident) >= 2 && n.Ident[0] == "$" && n.Ident[1] == "Human" {
			return n.Ident[2:], true
		}
	}
	return nil, false
}

func nodeMentionsHuman(n parse.Node) bool {
	switch n := n.(type) {
	case *parse.FieldNode:
		for _, part := range n.Ident {
			if part == "Human" {
				return true
			}
		}
	case *parse.VariableNode:
		for _, part := range n.Ident[1:] {
			if part == "Human" {
				return true
			}
		}
	case *parse.ChainNode:
		for _, part := range n.Field {
			if part == "Human" {
				return true
			}
		}
		return nodeMentionsHuman(n.Node)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if nodeMentionsHuman(cmd) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeMentionsHuman(arg) {
				return true
			}
		}
	}
	return false
}

func nodeMentionsFailure(n parse.Node) bool {
	switch n := n.(type) {
	case *parse.FieldNode:
		for _, part := range n.Ident {
			if part == "Failure" {
				return true
			}
		}
	case *parse.VariableNode:
		for _, part := range n.Ident[1:] {
			if part == "Failure" {
				return true
			}
		}
	case *parse.ChainNode:
		for _, part := range n.Field {
			if part == "Failure" {
				return true
			}
		}
		return nodeMentionsFailure(n.Node)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if nodeMentionsFailure(cmd) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeMentionsFailure(arg) {
				return true
			}
		}
	}
	return false
}

func nodeMentionsLoop(n parse.Node) bool {
	switch n := n.(type) {
	case *parse.FieldNode:
		for _, part := range n.Ident {
			if part == "Loop" || part == "Outcome" {
				return true
			}
		}
	case *parse.VariableNode:
		for _, part := range n.Ident[1:] {
			if part == "Loop" || part == "Outcome" {
				return true
			}
		}
	case *parse.ChainNode:
		for _, part := range n.Field {
			if part == "Loop" || part == "Outcome" {
				return true
			}
		}
		return nodeMentionsLoop(n.Node)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if nodeMentionsLoop(cmd) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeMentionsLoop(arg) {
				return true
			}
		}
	}
	return false
}

// checkStepsParts validates a legacy or JSON path below `.Steps`. Existing
// forms such as `.Steps.<id>.Output`, `with .Steps.<id>`, `index .Steps "id"`,
// `len .Steps`, and `range .Steps` remain supported; every form that returns
// a whole `.JSON` object or an unvalidated JSON field is rejected.
func (w *jsonActionWalker) checkStepsParts(parts []string) error {
	switch len(parts) {
	case 0:
		return nil // .Steps itself; StepOutput redacts JSON when formatted
	case 1:
		return nil // .Steps.<id>; safe for with/range/len/index legacy forms
	case 2:
		switch parts[1] {
		case "Output":
			return nil
		case "JSON":
			return invalidJSONUse("printing or aliasing the whole .JSON object is not allowed; reference a declared required field")
		default:
			return invalidTemplateUse("only .Steps.<id>.Output and .Steps.<id>.JSON.<required-field> are supported")
		}
	case 3:
		if parts[1] == "JSON" {
			return w.checkJSONField(parts[0], parts[2])
		}
		return invalidTemplateUse("only .Steps.<id>.Output and .Steps.<id>.JSON.<required-field> are supported")
	default:
		return invalidJSONUse("access through nested fields or aliases is not allowed")
	}
}

func invalidTemplateUse(reason string) error {
	return fmt.Errorf("invalid use of .Steps: %s", reason)
}

func stepsPartsFromNode(n parse.Node) ([]string, bool) {
	switch n := n.(type) {
	case *parse.FieldNode:
		if len(n.Ident) > 0 && n.Ident[0] == "Steps" {
			return n.Ident[1:], true
		}
	case *parse.VariableNode:
		if len(n.Ident) >= 2 && n.Ident[0] == "$" && n.Ident[1] == "Steps" {
			return n.Ident[2:], true
		}
	}
	return nil, false
}

func (w *jsonActionWalker) checkJSONField(stepID, field string) error {
	so, ok := w.data.Steps[stepID]
	if !ok {
		return invalidJSONUse(fmt.Sprintf(".Steps.%s.JSON is not available: step %q is not a previous step", stepID, stepID))
	}
	if so.JSON == nil {
		return invalidJSONUse(fmt.Sprintf(".Steps.%s.JSON is not available: step %q has no output contract", stepID, stepID))
	}
	if _, ok := so.JSON[field]; !ok {
		return invalidJSONUse(fmt.Sprintf(".Steps.%s.JSON field %q is not a declared required output field of step %q", stepID, field, stepID))
	}
	return nil
}

// walkBlock walks a with/range body where dot is rebound to a contextual
// value, then restores the enclosing dot context.
func (w *jsonActionWalker) walkBlock(n parse.Node) error {
	old := w.ctx
	w.ctx.dotRoot = false
	err := w.walk(n)
	w.ctx = old
	return err
}

func (w *jsonActionWalker) walk(n parse.Node) error {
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
		if err := w.walkBlock(n.List); err != nil {
			return err
		}
		return w.walk(n.ElseList)
	case *parse.WithNode:
		if err := w.walkPipe(n.Pipe); err != nil {
			return err
		}
		if err := w.walkBlock(n.List); err != nil {
			return err
		}
		return w.walk(n.ElseList)
	case *parse.TemplateNode:
		return w.walkTemplatePipe(n.Pipe)
	case *parse.DotNode:
		// Contextual dot inside with/range is safe (for example
		// `with .Input`, `with .File "x"`, or `range .Steps`). Root dot would
		// print or pass the whole template data, including validated JSON
		// values and loaded .File contents, so it stays rejected.
		if w.ctx.dotRoot {
			return fmt.Errorf("invalid template expression: printing or passing the root template data is not allowed")
		}
		return nil
	case *parse.FieldNode:
		return w.checkField(n.Ident)
	case *parse.VariableNode:
		if len(n.Ident) == 0 {
			return nil
		}
		if n.Ident[0] == "$" {
			if len(n.Ident) == 1 {
				if w.ctx.treeRoot {
					return fmt.Errorf("invalid template expression: printing or passing the root template data is not allowed")
				}
				return nil
			}
			if n.Ident[1] == "Steps" {
				return w.checkStepsParts(n.Ident[2:])
			}
			if n.Ident[1] == "Loop" {
				return w.checkLoopParts(n.Ident[2:])
			}
			if n.Ident[1] == "Failure" {
				return w.checkFailureParts(n.Ident[2:])
			}
			if n.Ident[1] == "Human" {
				return w.checkHumanParts(n.Ident[2:])
			}
			for _, part := range n.Ident[1:] {
				if part == "Steps" || part == "JSON" {
					return invalidJSONUse("access through variables or aliases is not allowed")
				}
				if part == "Loop" || part == "Outcome" {
					return invalidLoopUse("access through variables or aliases is not allowed")
				}
				if part == "Failure" {
					return invalidFailureUse("access through variables or aliases is not allowed")
				}
				if part == "Human" {
					return invalidHumanUse("access through variables or aliases is not allowed")
				}
			}
			return nil
		}
		for _, part := range n.Ident[1:] {
			if part == "Steps" || part == "JSON" {
				return invalidJSONUse("access through variables or aliases is not allowed")
			}
			if part == "Loop" || part == "Outcome" {
				return invalidLoopUse("access through variables or aliases is not allowed")
			}
			if part == "Failure" {
				return invalidFailureUse("access through variables or aliases is not allowed")
			}
			if part == "Human" {
				return invalidHumanUse("access through variables or aliases is not allowed")
			}
		}
		return nil
	case *parse.ChainNode:
		for _, part := range n.Field {
			if part == "Steps" || part == "JSON" {
				return invalidJSONUse("access through chained expressions is not allowed")
			}
			if part == "Loop" || part == "Outcome" {
				return invalidLoopUse("access through chained expressions is not allowed")
			}
			if part == "Failure" {
				return invalidFailureUse("access through chained expressions is not allowed")
			}
			if part == "Human" {
				return invalidHumanUse("access through chained expressions is not allowed")
			}
		}
		if nodeMentionsLoop(n.Node) {
			return invalidLoopUse("access through chained expressions is not allowed")
		}
		if nodeMentionsFailure(n.Node) {
			return invalidFailureUse("access through chained expressions is not allowed")
		}
		if nodeMentionsHuman(n.Node) {
			return invalidHumanUse("access through chained expressions is not allowed")
		}
		return w.walk(n.Node)
	default:
		return nil
	}
}

// walkTemplatePipe allows the legacy `{{ template "name" . }}` form, which
// passes the root data to a defined template. The defined template body is
// walked separately, so it still cannot print root data or whole JSON objects.
func (w *jsonActionWalker) walkTemplatePipe(p *parse.PipeNode) error {
	if p != nil && len(p.Cmds) == 1 && len(p.Cmds[0].Args) == 1 {
		switch arg := p.Cmds[0].Args[0].(type) {
		case *parse.DotNode:
			return nil
		case *parse.VariableNode:
			if len(arg.Ident) == 1 && arg.Ident[0] == "$" {
				return nil
			}
		}
	}
	return w.walkPipe(p)
}

func (w *jsonActionWalker) walkPipe(p *parse.PipeNode) error {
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

func (w *jsonActionWalker) walkCommand(c *parse.CommandNode) error {
	if c == nil || len(c.Args) == 0 {
		return nil
	}
	if id, ok := c.Args[0].(*parse.IdentifierNode); ok && id.Ident == "index" {
		return w.walkIndexCommand(c)
	}
	for _, arg := range c.Args {
		if err := w.walk(arg); err != nil {
			return err
		}
	}
	return nil
}

func (w *jsonActionWalker) walkIndexCommand(c *parse.CommandNode) error {
	if len(c.Args) >= 2 {
		if parts, ok := loopPartsFromNode(c.Args[1]); ok {
			// The only allowed index form for .Loop is
			// index .Loop.Outcome "<literal field>". Every other .Loop target
			// (whole objects, scalar fields, Outcome fields, extra args) is
			// rejected fail-closed.
			if len(parts) == 1 && parts[0] == "Outcome" {
				if len(c.Args) != 3 {
					return invalidLoopUse("index on .Loop.Outcome requires exactly one string literal field name")
				}
				if _, ok := c.Args[2].(*parse.StringNode); !ok {
					return invalidLoopUse("index on .Loop.Outcome requires a string literal field name")
				}
				return nil
			}
			return invalidLoopUse(`only index .Loop.Outcome "<literal-field>" is allowed`)
		}
		if parts, ok := failurePartsFromNode(c.Args[1]); ok {
			if len(parts) == 1 && (parts[0] == "Step" || parts[0] == "Round" || parts[0] == "Error") {
				return invalidFailureUse("index is not supported for .Failure fields; use dot access such as .Failure.Step")
			}
			return invalidFailureUse("printing or aliasing the whole .Failure object is not allowed")
		}
		if _, ok := humanPartsFromNode(c.Args[1]); ok {
			return invalidHumanUse("index is not supported for .Human fields; use dot access such as .Human.Feedback")
		}
		if parts, ok := stepsPartsFromNode(c.Args[1]); ok {
			// index .Steps.<id>.JSON "<literal field>"
			if len(parts) == 2 && parts[1] == "JSON" {
				if len(c.Args) != 3 {
					return invalidJSONUse("index on .Steps.<id>.JSON requires exactly one string literal field name")
				}
				sn, ok := c.Args[2].(*parse.StringNode)
				if !ok {
					return invalidJSONUse("index on .Steps.<id>.JSON requires a string literal field name")
				}
				return w.checkJSONField(parts[0], sn.Text)
			}
			// Any other .Steps target (including legacy .Steps and allowed
			// .Output/.Output field access) is validated before walking the
			// remaining args.
			if err := w.checkStepsParts(parts); err != nil {
				return err
			}
			for _, extra := range c.Args[2:] {
				if err := w.walk(extra); err != nil {
					return err
				}
			}
			return nil
		}
	}
	for _, arg := range c.Args {
		if err := w.walk(arg); err != nil {
			return err
		}
	}
	return nil
}

// safeIndex overrides text/template's index builtin only for validated JSON
// objects: the key must be a string present in the map, and the error never
// echoes the key. All other types use builtin-equivalent semantics.
func safeIndex(item reflect.Value, indexes ...reflect.Value) (reflect.Value, error) {
	item = tplIndirectInterface(item)
	if !item.IsValid() {
		return reflect.Value{}, fmt.Errorf("index of untyped nil")
	}
	if item.Type() == reflect.TypeOf(JSONObject{}) {
		if len(indexes) != 1 {
			return reflect.Value{}, fmt.Errorf("invalid use of .JSON: expected exactly one field name")
		}
		keyVal := tplIndirectInterface(indexes[0])
		if !keyVal.IsValid() || keyVal.Kind() != reflect.String {
			return reflect.Value{}, fmt.Errorf("invalid use of .JSON: field is not available in validated JSON output")
		}
		result := item.MapIndex(reflect.ValueOf(keyVal.String()))
		if !result.IsValid() {
			return reflect.Value{}, fmt.Errorf("invalid use of .JSON: field is not available in validated JSON output")
		}
		return result, nil
	}
	return builtinIndex(item, indexes...)
}

func builtinIndex(item reflect.Value, indexes ...reflect.Value) (reflect.Value, error) {
	item = tplIndirectInterface(item)
	if !item.IsValid() {
		return reflect.Value{}, fmt.Errorf("index of untyped nil")
	}
	for _, index := range indexes {
		index = tplIndirectInterface(index)
		var isNil bool
		if item, isNil = tplIndirect(item); isNil {
			return reflect.Value{}, fmt.Errorf("index of nil pointer")
		}
		if !item.IsValid() {
			return reflect.Value{}, fmt.Errorf("index of untyped nil")
		}
		switch item.Kind() {
		case reflect.Array, reflect.Slice, reflect.String:
			x, err := tplIndexArg(index, item.Len())
			if err != nil {
				return reflect.Value{}, err
			}
			item = item.Index(x)
		case reflect.Map:
			key, err := tplPrepareArg(index, item.Type().Key())
			if err != nil {
				return reflect.Value{}, err
			}
			if x := item.MapIndex(key); x.IsValid() {
				item = x
			} else {
				item = reflect.Zero(item.Type().Elem())
			}
		default:
			return reflect.Value{}, fmt.Errorf("can't index item of type %s", item.Type())
		}
	}
	return item, nil
}

func tplIndirect(v reflect.Value) (reflect.Value, bool) {
	for ; v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface; v = v.Elem() {
		if v.IsNil() {
			return v, true
		}
	}
	return v, false
}

func tplIndirectInterface(v reflect.Value) reflect.Value {
	if v.Kind() != reflect.Interface {
		return v
	}
	if v.IsNil() {
		return reflect.Value{}
	}
	return v.Elem()
}

func tplPrepareArg(value reflect.Value, argType reflect.Type) (reflect.Value, error) {
	if !value.IsValid() {
		if !tplCanBeNil(argType) {
			return reflect.Value{}, fmt.Errorf("value is nil; should be of type %s", argType)
		}
		value = reflect.Zero(argType)
	}
	if value.Type().AssignableTo(argType) {
		return value, nil
	}
	if tplIntLike(value.Kind()) && tplIntLike(argType.Kind()) && value.Type().ConvertibleTo(argType) {
		value = value.Convert(argType)
		return value, nil
	}
	return reflect.Value{}, fmt.Errorf("value has type %s; should be %s", value.Type(), argType)
}

func tplCanBeNil(typ reflect.Type) bool {
	switch typ.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return true
	}
	return false
}

func tplIntLike(typ reflect.Kind) bool {
	switch typ {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	}
	return false
}

func tplIndexArg(index reflect.Value, cap int) (int, error) {
	var x int64
	switch index.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		x = index.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		x = int64(index.Uint())
	case reflect.Invalid:
		return 0, fmt.Errorf("cannot index slice/array with nil")
	default:
		return 0, fmt.Errorf("cannot index slice/array with type %s", index.Type())
	}
	if x < 0 || int(x) < 0 || int(x) > cap {
		return 0, fmt.Errorf("index out of range: %d", x)
	}
	return int(x), nil
}
