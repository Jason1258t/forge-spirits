package main

import (
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Only copy the selected document into OpenCode's temporary profile. Never
// mount the source directory, neighboring credentials or a user configuration.
func registerSkill(skills map[string]string, body string) error {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	header, ok := strings.CutPrefix(body, "---\n")
	header, instructions, closed := strings.Cut(header, "\n---\n")
	var meta struct{ Name, Description string }
	if !ok || !closed || strings.TrimSpace(instructions) == "" || yaml.Unmarshal([]byte(header), &meta) != nil ||
		meta.Name == "" || strings.TrimSpace(meta.Description) == "" {
		return errors.New("expected SKILL.md with name, description and instructions")
	}
	if _, duplicate := skills[meta.Name]; duplicate {
		return errors.New("duplicate OpenCode skill")
	}
	skills[meta.Name] = body
	return nil
}
