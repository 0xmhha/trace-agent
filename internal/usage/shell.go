package usage

import (
	"strings"
)

const (
	mcpSeparator          = "__"
	pluginServerSeparator = "_"
	skillPluginSeparator  = ":"
	maxProgramLen         = 32
	maxCommandScan        = 4 << 10
	maxCommandDisplay     = 240
	substitutionOpen      = "$("
	lineContinuation      = "\\\n"
	andOperator           = "&&"
	statementEnds         = ";\n\r"
	shellSpace            = " \t\r\n"
)

const (
	sudoValueOptions = " -u -g -h -p -C -D -R -T -U --user --group --host --prompt --chdir --chroot "
	envValueOptions  = " -u -C -S --unset --chdir --split-string "
	timeValueOptions = " -f -o --format --output "
	noValueOptions   = " "
)

// IsShellTool reports whether a tool executes shell commands across Claude,
// Antigravity CLI or Codex.
func IsShellTool(name string) bool {
	switch name {
	case ToolNameBash, ToolNameRunCommand, ToolNameExecCommand, ToolNameShell, ToolNameShellCommand, ToolNameLocalShell, "container.exec":
		return true
	}
	return false
}

// IsAgentTool reports whether a tool spawns or delegates to a sub-agent.
func IsAgentTool(name string) bool {
	switch name {
	case ToolNameAgent, ToolNameTask, ToolNameInvokeSubagent, ToolNameSpawnAgent, ToolNameSpawnAgentV1:
		return true
	}
	return false
}

// CategoryOf classifies a tool name into builtin, mcp, skill or agent.
func CategoryOf(name string) ToolCategory {
	switch {
	case strings.HasPrefix(name, MCPToolPrefix):
		return ToolMCP
	case name == ToolNameSkill:
		return ToolSkill
	case IsAgentTool(name):
		return ToolAgent
	default:
		return ToolBuiltin
	}
}

// SplitMCP splits mcp__<server>__<tool> and extracts a plugin owner when the
// server part has the shape plugin_<plugin>_<server>.
func SplitMCP(name string) (server, tool, plugin string) {
	server, tool, _ = strings.Cut(strings.TrimPrefix(name, MCPToolPrefix), mcpSeparator)
	rest, ok := strings.CutPrefix(server, MCPPluginPrefix)
	if !ok {
		return server, tool, ""
	}
	owner, inner, ok := strings.Cut(rest, pluginServerSeparator)
	if !ok || owner == "" || inner == "" {
		return server, tool, ""
	}
	return inner, tool, owner
}

// SkillPlugin returns the plugin prefix of "<plugin>:<skill>", or "".
func SkillPlugin(skill string) string {
	plugin, rest, ok := strings.Cut(skill, skillPluginSeparator)
	if !ok || plugin == "" || rest == "" {
		return ""
	}
	return plugin
}

// ClassifyTool populates Category, MCP/Plugin/Skill/SubagentType metadata and
// the shell Target program on call. Every stored label is capped at MaxLabelLen.
func ClassifyTool(call *ToolCall, name, skill, subagentType, command string) {
	call.Name = CutLabel(name)
	call.Category = CategoryOf(name)
	switch call.Category {
	case ToolMCP:
		server, tool, plugin := SplitMCP(name)
		call.MCPServer = CutLabel(server)
		call.MCPTool = CutLabel(tool)
		call.Plugin = CutLabel(plugin)
	case ToolSkill:
		call.Skill = CutLabel(skill)
		call.Plugin = CutLabel(SkillPlugin(skill))
	case ToolAgent:
		call.SubagentType = CutLabel(subagentType)
	default:
		if IsShellTool(name) {
			call.Target = ShellProgram(UnwrapShellCommand(command))
		}
	}
}

// CutLabel trims s to at most MaxLabelLen runes.
func CutLabel(s string) string {
	return CutRunes(s, MaxLabelLen)
}

// CutRunes returns at most n runes from the start of s.
func CutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	seen := 0
	for i := range s {
		if seen == n {
			return s[:i]
		}
		seen++
	}
	return s
}

// MaskCommand prepares a shell command for display on a timeline item: it
// unwraps outer login-shell wrappers, masks secrets and bounds length.
func MaskCommand(command string) string {
	unwrapped := strings.TrimSpace(UnwrapShellCommand(command))
	if unwrapped == "" {
		return ""
	}
	capped := CutRunes(unwrapped, 2*maxCommandDisplay)
	masked, _ := Mask(capped)
	if runes := []rune(masked); len(runes) > maxCommandDisplay {
		return string(runes[:maxCommandDisplay]) + "…"
	}
	return masked
}

// UnwrapShellCommand peels off outer "bash -lc '...'" / "zsh -c '...'" login
// shell invocations used by agent clients such as Codex, returning the inner
// command string when present.
func UnwrapShellCommand(command string) string {
	trimmed := strings.TrimLeft(command, shellSpace)
	if len(trimmed) == 0 || len(trimmed) > maxCommandScan {
		return command
	}
	words := shellWords{text: trimmed}
	first, ok := words.next()
	if !ok {
		return command
	}
	base := first[strings.LastIndexByte(first, '/')+1:]
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh":
	default:
		return command
	}
	sawCommandFlag := false
	for {
		flag, ok := words.next()
		if !ok {
			return command
		}
		if !strings.HasPrefix(flag, "-") {
			if sawCommandFlag && flag != "" {
				return flag
			}
			return command
		}
		// Match -c, -lc, -ic, --command, etc.
		if flag == "--command" || (len(flag) >= 2 && flag[0] == '-' && flag[1] != '-' && strings.ContainsRune(flag[1:], 'c')) {
			sawCommandFlag = true
			inner, ok := words.next()
			if ok && inner != "" {
				return inner
			}
			return command
		}
	}
}

// ShellProgram returns the primary executable name of a shell command,
// stepping past leading VAR=value assignments, command wrappers (sudo, env,
// time, nohup) and shell setup builtins (cd, export, pushd) followed by
// another statement. Arguments are never returned.
func ShellProgram(command string) string {
	command = strings.TrimLeft(command, shellSpace)
	truncated := len(command) > maxCommandScan
	if truncated {
		command = command[:maxCommandScan]
	}
	words := shellWords{text: command}
	wrapper, assigned := "", false
	for {
		word, ok := words.next()
		if truncated && words.pos >= len(words.text) {
			return wrapper
		}
		if !ok {
			if wrapper != "" || !assigned || !words.nextStatement() {
				return wrapper
			}
			assigned = false
			continue
		}
		if isAssignment(word) {
			assigned = true
			continue
		}
		name := word[strings.LastIndexByte(word, '/')+1:]
		valued, ok := wrapperValueOptions(name)
		if !ok {
			if wrapper == "" && setupBuiltin(name) && words.skipStatement() {
				assigned = false
				continue
			}
			return programName(name)
		}
		wrapper = name
		words.skipOptions(valued)
	}
}

func wrapperValueOptions(name string) (string, bool) {
	switch name {
	case "sudo":
		return sudoValueOptions, true
	case "env":
		return envValueOptions, true
	case "time":
		return timeValueOptions, true
	case "nohup":
		return noValueOptions, true
	}
	return "", false
}

func programName(name string) string {
	if len(name) == 0 || len(name) > maxProgramLen {
		return ""
	}
	for i := 0; i < len(name); i++ {
		if !programChar(name[i]) {
			return ""
		}
	}
	if _, masked := Mask(name); masked > 0 {
		return ""
	}
	return name
}

func programChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '.', c == '_', c == '+', c == '-':
		return true
	}
	return false
}

func setupBuiltin(name string) bool {
	switch name {
	case "cd", "pushd", "popd", "export", "set", "unset", "umask", "ulimit":
		return true
	}
	return false
}

func isAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

type shellWords struct {
	text string
	pos  int
}

func (w *shellWords) next() (string, bool) {
	var word []byte
	started := false
	for w.pos < len(w.text) {
		c := w.text[w.pos]
		switch {
		case isBlank(c) && !started:
			w.pos++
			continue
		case isBlank(c), isOperator(c):
			return string(word), started
		case strings.HasPrefix(w.text[w.pos:], lineContinuation):
			w.pos += len(lineContinuation)
			continue
		case c == '\\':
			w.pos++
			if w.pos < len(w.text) {
				word = append(word, w.text[w.pos])
				w.pos++
			}
		case c == '\'':
			word = w.quoted(word, '\'', false)
		case c == '"':
			word = w.quoted(word, '"', true)
		case c == '`':
			w.pos++
			w.skipSubstitution('`')
			word = append(word, c)
		case c == '$' && strings.HasPrefix(w.text[w.pos:], substitutionOpen):
			w.pos += len(substitutionOpen)
			w.skipSubstitution(')')
			word = append(word, c)
		default:
			word = append(word, c)
			w.pos++
		}
		started = true
	}
	return string(word), started
}

func (w *shellWords) quoted(word []byte, quote byte, escapes bool) []byte {
	w.pos++
	for w.pos < len(w.text) {
		c := w.text[w.pos]
		w.pos++
		switch {
		case c == quote:
			return word
		case escapes && c == '\\' && w.pos < len(w.text):
			word = append(word, w.text[w.pos])
			w.pos++
		default:
			word = append(word, c)
		}
	}
	return word
}

func (w *shellWords) skipSubstitution(closing byte) {
	depth := 1
	for w.pos < len(w.text) {
		c := w.text[w.pos]
		w.pos++
		switch {
		case c == '\\':
			w.pos = min(w.pos+1, len(w.text))
		case c == closing:
			depth--
			if depth == 0 {
				return
			}
		case closing == ')' && c == '(':
			depth++
		case closing == ')' && (c == '\'' || c == '"'):
			w.pos--
			w.quoted(nil, c, c == '"')
		}
	}
}

func (w *shellWords) skipStatement() bool {
	for {
		if _, ok := w.next(); !ok {
			return w.nextStatement()
		}
	}
}

func (w *shellWords) nextStatement() bool {
	rest := w.text[w.pos:]
	switch {
	case strings.HasPrefix(rest, andOperator):
		w.pos += len(andOperator)
	case rest != "" && endsStatement(rest[0]):
		w.pos++
	default:
		return false
	}
	for w.pos < len(w.text) && (isBlank(w.text[w.pos]) || endsStatement(w.text[w.pos])) {
		w.pos++
	}
	return true
}

func endsStatement(c byte) bool {
	return strings.IndexByte(statementEnds, c) >= 0
}

func (w *shellWords) skipOptions(valued string) {
	for {
		before := w.pos
		word, ok := w.next()
		if !ok || !strings.HasPrefix(word, "-") {
			w.pos = before
			return
		}
		if word == "--" {
			return
		}
		if takesValue(word, valued) {
			w.next()
		}
	}
}

func takesValue(option, valued string) bool {
	if strings.HasPrefix(option, "--") || len(option) <= 2 {
		return strings.Contains(valued, " "+option+" ")
	}
	for i := 1; i < len(option); i++ {
		if strings.Contains(valued, " -"+option[i:i+1]+" ") {
			return i == len(option)-1
		}
	}
	return false
}

func isBlank(c byte) bool {
	return c == ' ' || c == '\t'
}

func isOperator(c byte) bool {
	switch c {
	case ';', '|', '&', '(', ')', '<', '>', '\n', '\r':
		return true
	}
	return false
}
