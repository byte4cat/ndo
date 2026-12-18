// Package skill holds the agent skill file that `ndo --skill` prints.
package skill

import _ "embed"

//go:embed SKILL.md
var text string

// Text is the skill file: instructions that teach a coding agent to use ndo.
func Text() string {
	return text
}
