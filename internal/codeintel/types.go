// Package codeintel provides local LSP-backed code intelligence for Corvo MCP
// and CLI clients. Language servers are detected from repository markers,
// started lazily per workspace, and installed on demand into a user cache.
package codeintel

import (
	"fmt"
	"strings"
)

// Position uses 1-based line and column numbers for agent-facing results.
type Position struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Location struct {
	File  string `json:"file"`
	Range Range  `json:"range"`
}

type Symbol struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Detail    string   `json:"detail,omitempty"`
	File      string   `json:"file,omitempty"`
	Range     Range    `json:"range"`
	Children  []Symbol `json:"children,omitempty"`
	Container string   `json:"container,omitempty"`
}

type Diagnostic struct {
	File     string `json:"file"`
	Range    Range  `json:"range"`
	Severity string `json:"severity"`
	Code     string `json:"code,omitempty"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
}

type Hover struct {
	File     string `json:"file"`
	Range    *Range `json:"range,omitempty"`
	Contents string `json:"contents"`
}

type Detection struct {
	Language string `json:"language"`
	Name     string `json:"name"`
	Root     string `json:"root"`
	Marker   string `json:"marker"`
	Server   string `json:"server_path,omitempty"`
	Command  string `json:"command,omitempty"`
	Ready    bool   `json:"server_ready"`
	Auto     bool   `json:"auto_install"`
	Hint     string `json:"install_hint,omitempty"`
}

// Error is a structured code-intelligence failure suitable for MCP tool
// output.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func normalizeLanguage(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ts", "tsx", "typescript", "javascript", "js", "jsx":
		return "typescript"
	case "py", "python":
		return "python"
	case "go", "golang":
		return "go"
	case "ex", "exs", "elixir":
		return "elixir"
	case "dart":
		return "dart"
	case "rs", "rust":
		return "rust"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}
