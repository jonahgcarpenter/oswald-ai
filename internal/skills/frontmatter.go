package skills

import (
	"strings"
	"unicode/utf8"
)

// Bounds for selection metadata. Bodies have their own cap in read.go.
const (
	// maxDescriptionRunes caps one skill's index description at 60 chars.
	maxDescriptionRunes = 60
	// maxSkillNameRunes bounds a declared skill name.
	maxSkillNameRunes = 64
	// maxSkillFileBytes caps how much of one SKILL.md is ever read.
	maxSkillFileBytes = 1 << 20
)

// parsedSkill is the frontmatter subset the catalog understands: name,
// description, version, and required_env. Every other key (author, license,
// platforms, tags, metadata, etc.) is ignored so libraries carrying
// richer metadata keep working.
type parsedSkill struct {
	name        string
	description string
	version     string
	requiredEnv []string
}

// maxRequiredEnvVars bounds one skill's declared sandbox passthrough.
const maxRequiredEnvVars = 32

// parseFrontmatter splits raw SKILL.md content into frontmatter and body.
// Without a leading "---" fence the whole file is the body and the name
// falls back to the directory name at scan time. An unclosed fence fails
// closed: the file is skipped by returning ok=false.
func parseFrontmatter(content string) (front parsedSkill, body string, ok bool) {
	firstEnd := strings.IndexByte(content, '\n')
	first := content
	if firstEnd >= 0 {
		first = content[:firstEnd]
	}
	if strings.TrimSpace(first) != "---" {
		return parsedSkill{}, strings.TrimSpace(content), true
	}
	if firstEnd < 0 {
		return parsedSkill{}, "", false
	}
	frontStart := firstEnd + 1
	for lineStart := frontStart; lineStart <= len(content); {
		lineEnd := len(content)
		hasNewline := false
		if i := strings.IndexByte(content[lineStart:], '\n'); i >= 0 {
			lineEnd = lineStart + i
			hasNewline = true
		}
		if strings.TrimSpace(content[lineStart:lineEnd]) == "---" {
			front = parseFrontmatterKeys(content[frontStart:lineStart])
			next := lineEnd
			if hasNewline {
				next++
			}
			return front, strings.TrimSpace(content[next:]), true
		}
		if !hasNewline {
			break
		}
		lineStart = lineEnd + 1
	}
	return parsedSkill{}, "", false
}

// parseFrontmatterKeys reads flat top-level "key: value" pairs for name,
// description, version, and required_env. Only lines starting at column 0
// count as keys: indented lines (nested maps like metadata:, list items) are
// ignored entirely. Values may be bare or single/double quoted; full-line "#"
// comments and trailing comments outside quotes are dropped. required_env
// accepts a comma-separated list with optional surrounding brackets.
func parseFrontmatterKeys(content string) parsedSkill {
	var out parsedSkill
	for start := 0; start <= len(content); {
		lineEnd := len(content)
		next := -1
		if i := strings.IndexByte(content[start:], '\n'); i >= 0 {
			lineEnd = start + i
			next = lineEnd + 1
		}
		line := content[start:lineEnd]
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				if key, value, found := strings.Cut(trimmed, ":"); found {
					key = strings.ToLower(strings.TrimSpace(key))
					value = unquote(strings.TrimSpace(cutComment(value)))
					switch key {
					case "name":
						out.name = value
					case "description":
						out.description = value
					case "version":
						out.version = value
					case "required_env":
						out.requiredEnv = parseEnvList(value)
					}
				}
			}
		}
		if next < 0 {
			break
		}
		start = next
	}
	return out
}

// parseEnvList splits a comma-separated variable list, tolerating one
// surrounding bracket pair. Entries are trimmed and bounded; shape
// validation happens at registration time.
func parseEnvList(value string) []string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		if name := strings.TrimSpace(part); name != "" {
			out = append(out, name)
		}
		if len(out) >= maxRequiredEnvVars {
			break
		}
	}
	return out
}

// cutComment drops a trailing comment: a "#" outside quotes that starts
// the value or follows whitespace.
func cutComment(value string) string {
	var inSingle, inDouble bool
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || value[i-1] == ' ' || value[i-1] == '\t') {
				return strings.TrimRight(value[:i], " \t")
			}
		}
	}
	return value
}

// unquote strips one layer of matching single or double quotes.
func unquote(value string) string {
	if len(value) >= 2 {
		if first, last := value[0], value[len(value)-1]; (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// fallbackDescription is the first non-empty, non-heading body line.
func fallbackDescription(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			return clipRunes(trimmed, maxDescriptionRunes)
		}
	}
	return ""
}

// clipRunes shortens value to at most max runes, appending "..." if cut.
func clipRunes(value string, max int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	return string([]rune(value)[:max]) + "..."
}
