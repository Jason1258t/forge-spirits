package storage

import "regexp"

// Reject a suspect message as a unit, including its continuation lines.
var sensitive = regexp.MustCompile(`(?i)(bearer\s+|basic\s+|(?:secret|password|passwd|authorization|cookie|token|api[_-]?key|credential|signature)["']?\s*[:=]|-----BEGIN .*PRIVATE KEY|://[^/\s]+@|sk-[a-z0-9_-]{12,}|gh[pousr]_[a-z0-9]+|https?://\S+\?|github_pat_|nvapi-|sb_secret_|AKIA[A-Z0-9]{16}|eyJ[\w-]+\.[\w-]+\.)`)

func Sensitive(s string) bool { return sensitive.MatchString(s) }

// Only fixed labels may cross the tool boundary. Never relay arguments,
// titles, command output or arbitrary names supplied by a tool.
func ToolLabel(name string) string {
	switch name {
	case "read", "write", "edit", "bash", "grep", "glob", "list", "execute", "apply_patch", "subagent", "webfetch", "websearch", "todowrite", "skill":
		return name
	default:
		return "tool"
	}
}
