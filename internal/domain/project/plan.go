package project

import (
	"os"
	"strings"
)

// Launch is ProviderLaunchPlan: the one command a new terminal is given.
type Launch struct {
	Executable  string
	ProjectRoot string
	Assistant   string
	Arguments   []string
}

// AssistantPathEnv keeps the Node next to an npm-installed Codex ahead of a
// project's Node. The interactive shell may have prepended a project runtime
// after Codex was installed; npm's shim then selects the wrong architecture.
func AssistantPathEnv(assistant, bin string) string {
	if assistant == AssistantCodex {
		return "PATH=" + ShellQuoted(bin) +
			string(os.PathListSeparator) + `"$(dirname "$(command -v codex)")"` +
			string(os.PathListSeparator) + `"$PATH"`
	}
	return PathEnv(bin)
}

// ShellCommandWithEnv applies launch-owned values after inherited identity is cleared.
func (l Launch) ShellCommandWithEnv(set []string, bin string) string {
	prefix := ""
	if keys := InheritedIdentityKeys(l.Assistant); len(keys) > 0 {
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = "-u " + k
		}
		prefix = "env " + strings.Join(append(parts, set...), " ") + " "
	}
	if l.Assistant == AssistantAntigravity {
		// Do not resolve agy in an interactive shell's possibly different PATH.
		return prefix + strings.Join(append([]string{ShellQuoted(l.Executable)}, l.Arguments...), " ")
	}
	return prefix + AssistantPathEnv(l.Assistant, bin) + " " + strings.Join(append([]string{l.Assistant}, l.Arguments...), " ")
}
