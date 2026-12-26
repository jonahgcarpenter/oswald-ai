package discord

import (
	"strings"
)

type discordFenceState struct {
	open   bool
	opener string
}

// splitMessage breaks a large string into chunks respecting Discord's 2000-char limit.
// Fenced code blocks stay balanced across chunks by closing an open fence at a
// chunk boundary and reopening it (with its language tag) at the start of the next.
func splitMessage(text string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	var chunks []string
	remaining := []rune(text)
	state := discordFenceState{}

	for len(remaining) > 0 {
		prefix := ""
		if state.open && state.opener != "" {
			candidate := state.opener + "\n"
			if discordContentLength(candidate) < limit {
				prefix = candidate
			}
		}
		prefixUnits := discordContentLength(prefix)
		content := string(remaining)
		fullState := scanDiscordFenceState(content, state)
		fullSuffix := ""
		if fullState.open {
			fullSuffix = "\n```"
		}
		if prefixUnits+discordContentLength(content)+discordContentLength(fullSuffix) <= limit {
			chunks = append(chunks, prefix+content+fullSuffix)
			break
		}

		reserve := 0
		if state.open || strings.Contains(content, "```") {
			reserve = discordContentLength("\n```")
		}
		budget := limit - prefixUnits - reserve
		if budget <= 0 {
			prefix = ""
			prefixUnits = 0
			budget = limit
		}
		splitIdx := discordSplitIndex(remaining, budget)
		if splitIdx <= 0 {
			splitIdx = 1
		}
		if splitIdx > len(remaining) {
			splitIdx = len(remaining)
		}

		content = string(remaining[:splitIdx])
		if state.open {
			content = strings.TrimRight(content, " \t\r\n")
		} else {
			content = strings.TrimSpace(content)
		}
		if content == "" {
			remaining = remaining[splitIdx:]
			if state.open {
				remaining = []rune(strings.TrimLeft(string(remaining), "\n\r"))
			} else {
				remaining = []rune(strings.TrimLeft(string(remaining), " \n\r"))
			}
			continue
		}

		nextState := scanDiscordFenceState(content, state)
		suffix := ""
		if nextState.open {
			suffix = "\n```"
		}
		chunks = append(chunks, prefix+content+suffix)
		state = nextState

		remaining = remaining[splitIdx:]
		if state.open {
			remaining = []rune(strings.TrimLeft(string(remaining), "\n\r"))
		} else {
			remaining = []rune(strings.TrimLeft(string(remaining), " \n\r"))
		}
	}
	return chunks
}

func discordSplitIndex(runes []rune, limit int) int {
	prefixLen := discordPrefixRuneCount(runes, limit)
	if prefixLen == len(runes) {
		return len(runes)
	}
	if prefixLen == 0 {
		prefixLen = 1
	}

	chunkRunes := runes[:prefixLen]
	splitIdx := -1

	for i := len(chunkRunes) - 1; i > 0; i-- {
		if chunkRunes[i] == '\n' {
			splitIdx = i
			break
		}
	}

	if splitIdx == -1 {
		for i := len(chunkRunes) - 1; i > 0; i-- {
			if (chunkRunes[i-1] == '.' || chunkRunes[i-1] == '!' || chunkRunes[i-1] == '?') && chunkRunes[i] == ' ' {
				splitIdx = i
				break
			}
		}
	}

	if splitIdx == -1 {
		for i := len(chunkRunes) - 1; i > 0; i-- {
			if chunkRunes[i] == ' ' {
				splitIdx = i
				break
			}
		}
	}

	if splitIdx == -1 {
		splitIdx = prefixLen
	}
	return splitIdx
}

func scanDiscordFenceState(text string, state discordFenceState) discordFenceState {
	for start := 0; start <= len(text); {
		lineEnd := len(text)
		next := -1
		if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
			lineEnd = start + i
			next = lineEnd + 1
		}
		line := text[start:lineEnd]
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "```") {
			if state.open {
				state = discordFenceState{}
			} else {
				state = discordFenceState{open: true, opener: strings.TrimSpace(trimmed)}
			}
		}
		if next < 0 {
			break
		}
		start = next
	}
	return state
}

func discordTruncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	var result strings.Builder
	remaining := limit
	for _, r := range value {
		units := 1
		if r > 0xffff {
			units = 2
		}
		if units > remaining {
			break
		}
		result.WriteRune(r)
		remaining -= units
	}
	return result.String()
}

func discordContentLength(value string) int {
	units := 0
	for _, r := range value {
		if r > 0xffff {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func discordPrefixRuneCount(runes []rune, limit int) int {
	units := 0
	for i, r := range runes {
		width := 1
		if r > 0xffff {
			width = 2
		}
		if units+width > limit {
			return i
		}
		units += width
	}
	return len(runes)
}
