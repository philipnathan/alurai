// Package examples holds ready-to-copy integration templates shipped with
// Alurai.
package examples

import _ "embed"

// RunFlowPlugin is the OpenCode server plugin that registers the /run-flow
// command and the alurai_run tool. Each flow step runs as a native OpenCode
// child session.
//
//go:embed opencode/plugins/alurai.ts
var RunFlowPlugin string
