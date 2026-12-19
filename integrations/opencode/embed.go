// Package opencodeassets embeds the OpenCode plugin, skill, and MCP wrapper
// shipped with Corvo so the CLI can install them without external files.
package opencodeassets

import _ "embed"

// Embedded OpenCode integration assets.
var (
	//go:embed corvo-plugin/index.ts
	Plugin []byte
	//go:embed skills/corvo/SKILL.md
	Skill []byte
	//go:embed corvo-mcp-wrapper.sh
	Wrapper []byte
)
