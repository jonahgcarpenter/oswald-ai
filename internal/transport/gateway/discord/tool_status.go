package discord

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	toolbrowser "github.com/jonahgcarpenter/oswald-ai/internal/tools/browser"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
	toolcron "github.com/jonahgcarpenter/oswald-ai/internal/tools/cronjob"
	tooldelegate "github.com/jonahgcarpenter/oswald-ai/internal/tools/delegate"
	execcode "github.com/jonahgcarpenter/oswald-ai/internal/tools/execute_code"
	imagegenerate "github.com/jonahgcarpenter/oswald-ai/internal/tools/image_generate"
	toolmemory "github.com/jonahgcarpenter/oswald-ai/internal/tools/memory"
	toolpatch "github.com/jonahgcarpenter/oswald-ai/internal/tools/patch"
	processmanage "github.com/jonahgcarpenter/oswald-ai/internal/tools/process_manage"
	toolread "github.com/jonahgcarpenter/oswald-ai/internal/tools/read_file"
	toolsearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/search_files"
	toolsessionsearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/session_search"
	toolskill "github.com/jonahgcarpenter/oswald-ai/internal/tools/skill_manage"
	toolterminal "github.com/jonahgcarpenter/oswald-ai/internal/tools/terminal"
	videonalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/video_analyze"
	visionanalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/vision_analyze"
	websearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/web_search"
	writefile "github.com/jonahgcarpenter/oswald-ai/internal/tools/write_file"
)

const (
	discordToolInlineValueLimit = 240
	discordToolHeaderBodyLimit  = 600
	discordWritePreviewLines    = 24
	discordWritePreviewUnits    = 1200
)

type discordDetailKind int

const (
	discordDetailNone discordDetailKind = iota
	discordDetailCode
	discordDetailQuote
	discordDetailMarkdown
)

type discordToolStatus struct {
	name           string
	running        string
	completed      string
	failed         string
	detailKind     discordDetailKind
	detailLanguage string
	detailContent  string
	done           bool
	isError        bool
}

func (s discordToolStatus) render() string {
	status := s.running
	if s.done && s.isError {
		status = s.failed
	} else if s.done {
		status = s.completed
	}
	if s.detailKind == discordDetailNone || s.detailContent == "" {
		return truncateDiscordText(status, discordToolStatusRenderLimit)
	}
	if discordContentLength(status) > discordToolHeaderBodyLimit {
		status = truncateDiscordText(status, discordToolHeaderBodyLimit)
	}
	remaining := discordToolStatusRenderLimit - discordContentLength(status) - 2
	if remaining < 12 {
		return status
	}
	var body string
	switch s.detailKind {
	case discordDetailCode:
		body = renderDiscordCodeBlock(s.detailLanguage, s.detailContent, remaining)
	case discordDetailQuote:
		body = renderDiscordBlockquote(s.detailContent, remaining)
	case discordDetailMarkdown:
		body = renderDiscordMarkdownBody(s.detailContent, remaining)
	}
	if body == "" {
		return status
	}
	return status + "\n\n" + body
}

func discordToolStatusFor(tool *agent.ToolStreamPayload, modes ...config.DiscordToolDisplay) discordToolStatus {
	if tool == nil {
		return plainDiscordToolStatus("tool", 0)
	}
	mode := config.DefaultDiscordToolDisplay
	if len(modes) > 0 && modes[0] != "" {
		mode = modes[0]
	}
	if tool.Name == websearch.Name {
		return discordWebSearchStatus(tool, mode)
	}
	if isDiscordVaultTool(tool.Name) || tool.Name == toolclarify.Name || mode == config.DiscordToolDisplayMinimal {
		return plainDiscordToolStatus(tool.Name, tool.DurationMS)
	}
	if tool.Name == toolbrowser.ConsoleName {
		return discordLegacyInlineStatus(tool)
	}
	meta, kind, language, content := discordToolFullDetails(tool)
	return discordDetailedToolStatus(tool.Name, meta, kind, language, content, tool.DurationMS)
}

func plainDiscordToolStatus(toolName string, durationMS int64) discordToolStatus {
	running, completed, failed := discordToolHeaders(toolName, "", durationMS)
	return discordToolStatus{name: toolName, running: running, completed: completed, failed: failed}
}

func discordDetailedToolStatus(toolName, meta string, kind discordDetailKind, language, content string, durationMS int64) discordToolStatus {
	running, completed, failed := discordToolHeaders(toolName, meta, durationMS)
	return discordToolStatus{
		name: toolName, running: running, completed: completed, failed: failed,
		detailKind: kind, detailLanguage: language, detailContent: content,
	}
}

func discordToolHeaders(toolName, meta string, durationMS int64) (running, completed, failed string) {
	name := "`" + sanitizeDiscordInline(toolName) + "`"
	suffix := ""
	if meta != "" {
		suffix = " · " + meta
	}
	running = "Running " + name + suffix + "..."
	completed = appendToolDuration("Completed "+name, durationMS) + suffix + "."
	failed = appendToolDuration("Failed "+name, durationMS) + suffix + "."
	return running, completed, failed
}

func discordWebSearchStatus(tool *agent.ToolStreamPayload, mode config.DiscordToolDisplay) discordToolStatus {
	name := "`" + sanitizeDiscordInline(tool.Name) + "`"
	query := toolStringArgument(tool.Arguments, "query")
	if tool.WebSearch != nil && tool.WebSearch.Query != "" {
		query = tool.WebSearch.Query
	}
	if mode == config.DiscordToolDisplayMinimal {
		running := "Running " + name + "..."
		completed := "Completed " + name
		if tool.WebSearch != nil && tool.WebSearch.IsDegraded {
			completed += " with limited sources"
		}
		completed = appendToolDuration(completed, tool.DurationMS) + "."
		failed := appendToolDuration("Failed "+name, tool.DurationMS) + "."
		return discordToolStatus{name: tool.Name, running: running, completed: completed, failed: failed}
	}
	queryText := discordInlineCode(query)
	running := "Searching the web..."
	completedPrefix := "Searched the web"
	failedPrefix := "Web search failed"
	if queryText != "" {
		running = "Searching the web for " + queryText + "..."
		completedPrefix += " for " + queryText
		failedPrefix += " for " + queryText
	}
	var notes []string
	if tool.WebSearch != nil {
		notes = append(notes, fmt.Sprintf("%d results", len(tool.WebSearch.Results)))
		if count := len(tool.WebSearch.UnresponsiveEngines); count > 0 {
			label := "engines"
			if count == 1 {
				label = "engine"
			}
			notes = append(notes, fmt.Sprintf("%d unresponsive %s", count, label))
		}
		if tool.WebSearch.IsDegraded {
			notes = append(notes, "limited sources")
		}
	}
	completed := completedPrefix
	if len(notes) > 0 {
		completed += " (" + strings.Join(notes, ", ") + ")"
	}
	completed = appendToolDuration(completed, tool.DurationMS) + "."
	failed := appendToolDuration(failedPrefix, tool.DurationMS) + "."
	return discordToolStatus{name: tool.Name, running: running, completed: completed, failed: failed}
}

func discordLegacyInlineStatus(tool *agent.ToolStreamPayload) discordToolStatus {
	name := sanitizeDiscordInline(tool.Name)
	detail := formatMCPToolArguments(tool.Arguments)
	return actionToolStatus(tool.Name, "Running `"+name+"`"+detail, "Completed `"+name+"`"+detail, "Failed `"+name+"`"+detail, tool.DurationMS)
}

func actionToolStatus(name, running, completed, failed string, durationMS int64) discordToolStatus {
	return discordToolStatus{
		name:      name,
		running:   truncateDiscordText(running+"...", discordToolStatusRenderLimit),
		completed: truncateDiscordText(appendToolDuration(completed, durationMS)+".", discordToolStatusRenderLimit),
		failed:    truncateDiscordText(appendToolDuration(failed, durationMS)+".", discordToolStatusRenderLimit),
	}
}

func isDiscordVaultTool(name string) bool {
	switch name {
	case toolbrowser.VaultListName, toolbrowser.VaultFillName, toolbrowser.VaultSaveLoginName,
		toolbrowser.VaultSaveAddressName, toolbrowser.VaultEnterCodeName, toolbrowser.VaultRemoveName:
		return true
	default:
		return false
	}
}

func discordToolFullDetails(tool *agent.ToolStreamPayload) (string, discordDetailKind, string, string) {
	args := tool.Arguments
	switch tool.Name {
	case toolterminal.Name:
		command, ok := rawToolStringArgument(args, "command")
		if !ok || strings.TrimSpace(command) == "" {
			break
		}
		var meta []string
		if value, ok := rawToolStringArgument(args, "workdir"); ok && strings.TrimSpace(value) != "" {
			meta = append(meta, "workdir "+discordInlineCode(value))
		}
		if value, ok := discordNumberArgument(args, "timeout"); ok && value != "0" {
			meta = append(meta, "timeout "+value+"s")
		}
		if value, ok := discordBoolArgument(args, "background"); ok && value {
			meta = append(meta, "background")
		}
		return strings.Join(meta, " · "), discordDetailCode, "bash", command
	case execcode.Name:
		code, ok := rawToolStringArgument(args, "code")
		if !ok || strings.TrimSpace(code) == "" {
			break
		}
		meta := ""
		if reset, ok := discordBoolArgument(args, "reset"); ok && reset {
			meta = "reset=true"
		}
		return meta, discordDetailCode, "python", code
	case toolpatch.Name:
		oldText, _ := rawToolStringArgument(args, "old_string")
		newText, _ := rawToolStringArgument(args, "new_string")
		if oldText == "" && newText == "" {
			break
		}
		var meta []string
		if filePath, ok := rawToolStringArgument(args, "path"); ok && strings.TrimSpace(filePath) != "" {
			meta = append(meta, discordInlineCode(filePath))
		}
		if replaceAll, ok := discordBoolArgument(args, "replace_all"); ok && replaceAll {
			meta = append(meta, "replace_all=true")
		}
		if diff := discordPatchDiff(oldText, newText); diff != "" {
			return strings.Join(meta, " · "), discordDetailCode, "diff", diff
		}
	case writefile.Name:
		content, ok := rawToolStringArgument(args, "content")
		if !ok {
			break
		}
		filePath, _ := rawToolStringArgument(args, "path")
		var meta []string
		if strings.TrimSpace(filePath) != "" {
			meta = append(meta, discordInlineCode(filePath))
		}
		meta = append(meta, discordLineAndByteCounts(content))
		preview := discordWritePreview(content)
		return strings.Join(meta, " · "), discordDetailCode, discordLanguageForPath(filePath), preview
	case toolread.Name:
		filePath, ok := rawToolStringArgument(args, "path")
		if !ok || strings.TrimSpace(filePath) == "" {
			break
		}
		meta := []string{discordInlineCode(filePath)}
		if offset, ok := discordNumberArgument(args, "offset"); ok {
			meta = append(meta, "offset "+offset)
		}
		if limit, ok := discordNumberArgument(args, "limit"); ok {
			meta = append(meta, "limit "+limit)
		}
		return strings.Join(meta, " · "), discordDetailNone, "", ""
	case toolsearch.Name:
		if pattern, ok := rawToolStringArgument(args, "pattern"); ok && strings.TrimSpace(pattern) != "" {
			meta := []string{"pattern " + discordInlineCode(pattern)}
			if value, ok := rawToolStringArgument(args, "path"); ok && strings.TrimSpace(value) != "" {
				meta = append(meta, "path "+discordInlineCode(value))
			}
			if value, ok := rawToolStringArgument(args, "file_glob"); ok && strings.TrimSpace(value) != "" {
				meta = append(meta, "glob "+discordInlineCode(value))
			}
			if value, ok := rawToolStringArgument(args, "output_mode"); ok && strings.TrimSpace(value) != "" {
				switch strings.TrimSpace(value) {
				case "content":
					meta = append(meta, "content mode")
				case "files_only":
					meta = append(meta, "files-only mode")
				case "count":
					meta = append(meta, "count mode")
				default:
					meta = append(meta, "mode "+discordInlineCode(value))
				}
			}
			for _, key := range []string{"context", "limit", "offset"} {
				if value, ok := discordNumberArgument(args, key); ok {
					meta = append(meta, key+" "+value)
				}
			}
			if value, ok := rawToolStringArgument(args, "order"); ok && strings.TrimSpace(value) != "" {
				meta = append(meta, "order "+discordInlineCode(value))
			}
			if value, ok := rawToolStringArgument(args, "target"); ok && strings.TrimSpace(value) != "" {
				meta = append(meta, "target "+discordInlineCode(value))
			}
			return strings.Join(meta, " · "), discordDetailNone, "", ""
		}
	case visionanalyze.Name:
		return discordVisionDetails(args)
	case videonalyze.Name:
		return discordVideoDetails(args)
	case imagegenerate.Name:
		return discordImageGenerateDetails(args)
	case toolbrowser.NavigateName:
		if value, ok := rawToolStringArgument(args, "url"); ok && strings.TrimSpace(value) != "" {
			return discordInlineCode(value), discordDetailNone, "", ""
		}
	case toolbrowser.ActName:
		return discordBrowserActDetails(args)
	case toolbrowser.SnapshotName:
		var meta []string
		for _, flag := range []string{"full", "images", "include_console"} {
			if value, ok := discordBoolArgument(args, flag); ok && value {
				meta = append(meta, flag)
			}
		}
		return strings.Join(meta, " · "), discordDetailNone, "", ""
	case toolbrowser.VisionName:
		question, ok := rawToolStringArgument(args, "question")
		if !ok || strings.TrimSpace(question) == "" {
			break
		}
		meta := ""
		if annotate, ok := discordBoolArgument(args, "annotate"); ok && annotate {
			meta = "annotate"
		}
		return meta, discordDetailQuote, "", question
	case toolbrowser.SessionName:
		if action, ok := rawToolStringArgument(args, "action"); ok && strings.TrimSpace(action) != "" {
			return sanitizeDiscordInline(action), discordDetailNone, "", ""
		}
	case toolmemory.Name:
		meta := ""
		if target, ok := rawToolStringArgument(args, "target"); ok && strings.TrimSpace(target) != "" {
			meta = "target " + discordInlineCode(target)
		}
		body := discordMemoryBody(args)
		if body != "" || meta != "" {
			return meta, discordDetailMarkdown, "", body
		}
	case toolskill.Name:
		return discordSkillDetails(args)
	case toolsessionsearch.Name:
		return discordSessionSearchDetails(args)
	case tooldelegate.Name:
		return discordDelegateDetails(args)
	case processmanage.Name:
		return discordProcessDetails(args)
	case toolcron.Name:
		return discordCronDetails(args)
	case "tool_search":
		return discordToolSearchDetails(args)
	case "tool_describe":
		return discordToolDescribeDetails(args)
	case "tool_call":
		return discordToolCallDetails(args)
	}
	return discordGenericMeta(args, nil), discordDetailNone, "", ""
}

func discordToolSourceLabel(args map[string]interface{}, fallbackKey string) string {
	if label, ok := rawToolStringArgument(args, "source_label"); ok && strings.TrimSpace(label) != "" {
		return label
	}
	source, _ := rawToolStringArgument(args, fallbackKey)
	return discordSourceLabel(source)
}

func discordVisionDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	question, _ := rawToolStringArgument(args, "question")
	meta := []string{}
	if label := discordToolSourceLabel(args, "image_url"); label != "" {
		meta = append(meta, discordInlineCode(label))
	}
	if region, ok := discordArrayMeta(args["region"]); ok {
		meta = append(meta, "region "+region)
	}
	if len(meta) == 0 && strings.TrimSpace(question) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	if strings.TrimSpace(question) == "" {
		return strings.Join(meta, " · "), discordDetailNone, "", ""
	}
	return strings.Join(meta, " · "), discordDetailQuote, "", question
}

func discordVideoDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	question, _ := rawToolStringArgument(args, "question")
	meta := []string{}
	if label := discordToolSourceLabel(args, "source"); label != "" {
		meta = append(meta, discordInlineCode(label))
	}
	if timestamps, ok := discordArrayMeta(args["timestamps"]); ok {
		meta = append(meta, "timestamps "+timestamps)
	} else if frames, ok := discordNumberArgument(args, "frames"); ok {
		meta = append(meta, "frames "+frames)
	}
	if len(meta) == 0 && strings.TrimSpace(question) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	if strings.TrimSpace(question) == "" {
		return strings.Join(meta, " · "), discordDetailNone, "", ""
	}
	return strings.Join(meta, " · "), discordDetailQuote, "", question
}

func discordImageGenerateDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	prompt, _ := rawToolStringArgument(args, "prompt")
	meta := []string{}
	if ratio, ok := rawToolStringArgument(args, "aspect_ratio"); ok && strings.TrimSpace(ratio) != "" {
		meta = append(meta, sanitizeDiscordInline(ratio))
	}
	if label := discordToolSourceLabel(args, "image_url"); label != "" {
		meta = append(meta, "source "+discordInlineCode(label))
	}
	if len(meta) == 0 && strings.TrimSpace(prompt) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	if strings.TrimSpace(prompt) == "" {
		return strings.Join(meta, " · "), discordDetailNone, "", ""
	}
	return strings.Join(meta, " · "), discordDetailQuote, "", prompt
}

func discordBrowserActDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	action, ok := rawToolStringArgument(args, "action")
	if !ok || strings.TrimSpace(action) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	meta := []string{sanitizeDiscordInline(action)}
	if ref, ok := rawToolStringArgument(args, "ref"); ok && strings.TrimSpace(ref) != "" {
		meta = append(meta, discordInlineCode(ref))
	}
	if textValue, ok := rawToolStringArgument(args, "text"); ok && textValue != "" {
		meta = append(meta, "text "+discordQuotedValue(textValue))
	}
	if key, ok := rawToolStringArgument(args, "key"); ok && strings.TrimSpace(key) != "" {
		meta = append(meta, discordInlineCode(key))
	}
	if direction, ok := rawToolStringArgument(args, "direction"); ok && strings.TrimSpace(direction) != "" {
		meta = append(meta, sanitizeDiscordInline(direction))
	}
	if dialogAction, ok := rawToolStringArgument(args, "dialog_action"); ok && strings.TrimSpace(dialogAction) != "" {
		meta = append(meta, sanitizeDiscordInline(dialogAction))
	}
	if promptText, ok := rawToolStringArgument(args, "prompt_text"); ok && promptText != "" {
		meta = append(meta, "prompt_text "+discordQuotedValue(promptText))
	}
	if dialogID, ok := rawToolStringArgument(args, "dialog_id"); ok && strings.TrimSpace(dialogID) != "" {
		meta = append(meta, discordInlineCode(dialogID))
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordSkillDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	action, ok := rawToolStringArgument(args, "action")
	if !ok || strings.TrimSpace(action) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	meta := []string{sanitizeDiscordInline(action)}
	for _, key := range []string{"name", "file_path"} {
		if value, ok := rawToolStringArgument(args, key); ok && strings.TrimSpace(value) != "" {
			meta = append(meta, discordInlineCode(value))
		}
	}
	if category, ok := rawToolStringArgument(args, "category"); ok && strings.TrimSpace(category) != "" {
		meta = append(meta, "category "+discordInlineCode(category))
	}
	if content, ok := rawToolStringArgument(args, "content"); ok && content != "" {
		meta = append(meta, fmt.Sprintf("%d chars", len([]rune(content))))
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordSessionSearchDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	var meta []string
	if query, ok := rawToolStringArgument(args, "query"); ok && strings.TrimSpace(query) != "" {
		meta = append(meta, "query "+discordInlineCode(query))
	}
	if rest := discordGenericMeta(args, map[string]bool{"query": true}); rest != "" {
		meta = append(meta, rest)
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordDelegateDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	action, _ := rawToolStringArgument(args, "action")
	if strings.TrimSpace(action) == "" {
		action = "spawn"
	}
	meta := []string{sanitizeDiscordInline(action)}
	if background, ok := discordBoolArgument(args, "background"); ok {
		if background {
			meta = append(meta, "background")
		} else {
			meta = append(meta, "blocking")
		}
	} else if action == "spawn" {
		meta = append(meta, "blocking")
	}
	if subagentID, ok := rawToolStringArgument(args, "subagent_id"); ok && strings.TrimSpace(subagentID) != "" {
		meta = append(meta, discordInlineCode(subagentID))
	}
	if tasks, ok := args["tasks"].([]interface{}); ok && len(tasks) > 0 {
		meta = append(meta, fmt.Sprintf("%d tasks", len(tasks)))
	}
	if _, ok := args["output_schema"]; ok {
		meta = append(meta, "schema")
	}
	if goal, ok := rawToolStringArgument(args, "goal"); ok && strings.TrimSpace(goal) != "" {
		return strings.Join(meta, " · "), discordDetailQuote, "", goal
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordProcessDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	action, ok := rawToolStringArgument(args, "action")
	if !ok || strings.TrimSpace(action) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	meta := []string{sanitizeDiscordInline(action)}
	if sessionID, ok := rawToolStringArgument(args, "session_id"); ok && strings.TrimSpace(sessionID) != "" {
		meta = append(meta, discordInlineCode(sessionID))
	}
	for _, key := range []string{"limit", "offset", "timeout"} {
		if value, ok := discordNumberArgument(args, key); ok {
			meta = append(meta, key+" "+value)
		}
	}
	if data, ok := rawToolStringArgument(args, "data"); ok && data != "" {
		meta = append(meta, "data "+discordInlineCode(data))
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordCronDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	action, ok := rawToolStringArgument(args, "action")
	if !ok || strings.TrimSpace(action) == "" {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	meta := []string{sanitizeDiscordInline(action)}
	for _, key := range []string{"name", "job_id", "schedule"} {
		if value, ok := rawToolStringArgument(args, key); ok && strings.TrimSpace(value) != "" {
			meta = append(meta, discordInlineCode(value))
		}
	}
	if model, ok := args["model"].(map[string]interface{}); ok {
		provider, _ := rawToolStringArgument(model, "provider")
		name, _ := rawToolStringArgument(model, "model")
		if provider != "" || name != "" {
			meta = append(meta, "model "+discordInlineCode(strings.Trim(provider+"/"+name, "/")))
		}
	}
	if script, ok := rawToolStringArgument(args, "script"); ok && strings.TrimSpace(script) != "" {
		meta = append(meta, "script "+discordInlineCode(script))
	}
	if prompt, ok := rawToolStringArgument(args, "prompt"); ok && strings.TrimSpace(prompt) != "" {
		return strings.Join(meta, " · "), discordDetailQuote, "", prompt
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordToolSearchDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	queries, ok := discordInlineCodeList(args["queries"])
	if !ok {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	meta := []string{"queries " + queries}
	if limit, ok := discordNumberArgument(args, "limit"); ok {
		meta = append(meta, "limit "+limit)
	}
	return strings.Join(meta, " · "), discordDetailNone, "", ""
}

func discordToolDescribeDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	names, ok := discordInlineCodeList(args["names"])
	if !ok {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	return "names " + names, discordDetailNone, "", ""
}

func discordToolCallDetails(args map[string]interface{}) (string, discordDetailKind, string, string) {
	calls, ok := args["calls"].([]interface{})
	if !ok || len(calls) == 0 {
		return discordGenericMeta(args, nil), discordDetailNone, "", ""
	}
	var targets []string
	var meta []string
	for index, raw := range calls {
		call, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := rawToolStringArgument(call, "name")
		if strings.TrimSpace(name) != "" {
			targets = append(targets, discordInlineCode(name))
		}
		if callArgs, ok := call["arguments"].(map[string]interface{}); ok {
			prefix := fmt.Sprintf("call[%d].", index)
			meta = append(meta, discordFlattenMeta(callArgs, prefix, 0)...)
		}
	}
	if len(targets) == 0 {
		return discordGenericMeta(args, map[string]bool{"calls": true}), discordDetailNone, "", ""
	}
	parts := []string{"targets " + strings.Join(targets, ", ")}
	parts = append(parts, meta...)
	return strings.Join(parts, " · "), discordDetailNone, "", ""
}

func discordMemoryBody(args map[string]interface{}) string {
	var operations []map[string]interface{}
	if raw, ok := args["operations"].([]interface{}); ok {
		for _, item := range raw {
			if op, ok := item.(map[string]interface{}); ok {
				operations = append(operations, op)
			}
		}
	}
	if len(operations) == 0 {
		if _, hasAction := args["action"]; hasAction {
			operations = []map[string]interface{}{args}
		}
	}
	var blocks []string
	for _, op := range operations {
		action, _ := rawToolStringArgument(op, "action")
		content, _ := rawToolStringArgument(op, "content")
		if content == "" {
			content, _ = rawToolStringArgument(op, "new_text")
		}
		oldText, _ := rawToolStringArgument(op, "old_text")
		label := discordActionLabel(action)
		content = sanitizeDiscordDisplayText(content, true)
		oldText = sanitizeDiscordDisplayText(oldText, true)
		switch strings.ToLower(strings.TrimSpace(action)) {
		case "add":
			if content != "" {
				blocks = append(blocks, "**Add**\n"+content)
			}
		case "remove":
			if oldText != "" {
				blocks = append(blocks, "**Remove**\n"+oldText)
			}
		case "replace":
			parts := []string{"**Replace**"}
			if oldText != "" {
				parts = append(parts, "Old: "+oldText)
			}
			if content != "" {
				parts = append(parts, "New: "+content)
			}
			if len(parts) > 1 {
				blocks = append(blocks, strings.Join(parts, "\n"))
			}
		default:
			if content != "" && label != "" {
				blocks = append(blocks, "**"+label+"**\n"+content)
			}
		}
	}
	return strings.Join(blocks, "\n\n")
}

func discordActionLabel(action string) string {
	action = strings.TrimSpace(action)
	if action == "" {
		return ""
	}
	return strings.ToUpper(action[:1]) + action[1:]
}

func discordGenericMeta(args map[string]interface{}, skip map[string]bool) string {
	parts := discordFlattenMeta(args, "", 0)
	if len(skip) == 0 {
		return strings.Join(parts, " · ")
	}
	filtered := parts[:0]
	for _, part := range parts {
		key := part
		if index := strings.Index(part, " "); index >= 0 {
			key = part[:index]
		}
		base := key
		if index := strings.Index(base, "."); index >= 0 {
			base = base[:index]
		}
		if !skip[base] {
			filtered = append(filtered, part)
		}
	}
	return strings.Join(filtered, " · ")
}

func discordFlattenMeta(args map[string]interface{}, prefix string, depth int) []string {
	if len(args) == 0 || depth > 3 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys {
		if isSensitiveToolArgument(key) {
			continue
		}
		fullKey := key
		if prefix != "" {
			fullKey = prefix + key
		}
		if isSensitiveToolArgument(fullKey) {
			continue
		}
		value := args[key]
		switch typed := value.(type) {
		case map[string]interface{}:
			parts = append(parts, discordFlattenMeta(typed, fullKey+".", depth+1)...)
		default:
			if formatted, ok := discordMetaValue(typed); ok {
				parts = append(parts, sanitizeDiscordInline(fullKey)+" "+formatted)
			}
		}
	}
	return parts
}

func discordMetaValue(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case string:
		if strings.ContainsAny(typed, " \t") || strings.Contains(typed, "\"") {
			return discordQuotedValue(typed), true
		}
		return discordInlineCode(typed), true
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case []string:
		return discordStringArray(typed), true
	case []interface{}:
		if formatted, ok := discordArrayMeta(typed); ok {
			return formatted, true
		}
	}
	return "", false
}

func discordStringArray(values []string) string {
	limit := min(len(values), 8)
	items := make([]string, 0, limit)
	for _, value := range values[:limit] {
		items = append(items, discordQuotedValue(value))
	}
	return "[" + strings.Join(items, ", ") + "]"
}

func discordArrayMeta(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case []interface{}:
		limit := min(len(typed), 8)
		items := make([]string, 0, limit)
		for _, item := range typed[:limit] {
			switch v := item.(type) {
			case string:
				items = append(items, discordQuotedValue(v))
			case bool:
				items = append(items, strconv.FormatBool(v))
			case float64:
				items = append(items, strconv.FormatFloat(v, 'f', -1, 64))
			default:
				return "", false
			}
		}
		return "[" + strings.Join(items, ", ") + "]", true
	case []string:
		return discordStringArray(typed), true
	default:
		return "", false
	}
}

func discordInlineCodeList(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return "", false
		}
		return discordInlineCode(typed), true
	case []interface{}:
		limit := min(len(typed), 8)
		items := make([]string, 0, limit)
		for _, item := range typed[:limit] {
			text, ok := item.(string)
			if !ok {
				return "", false
			}
			items = append(items, discordInlineCode(text))
		}
		if len(items) == 0 {
			return "", false
		}
		return strings.Join(items, ", "), true
	case []string:
		limit := min(len(typed), 8)
		items := make([]string, 0, limit)
		for _, text := range typed[:limit] {
			items = append(items, discordInlineCode(text))
		}
		if len(items) == 0 {
			return "", false
		}
		return strings.Join(items, ", "), true
	default:
		return "", false
	}
}

func discordInlineCode(value string) string {
	value = truncateDiscordText(sanitizeDiscordDisplayText(value, false), discordToolInlineValueLimit)
	if value == "" {
		return ""
	}
	longest := 0
	run := 0
	for _, r := range value {
		if r != '`' {
			run = 0
			continue
		}
		run++
		if run > longest {
			longest = run
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(value, "`") || strings.HasSuffix(value, "`") || strings.HasPrefix(value, " ") || strings.HasSuffix(value, " ") {
		return fence + " " + value + " " + fence
	}
	return fence + value + fence
}

func discordQuotedValue(value string) string {
	return strconv.Quote(truncateDiscordText(sanitizeDiscordDisplayText(value, false), discordToolInlineValueLimit))
}

func discordSourceLabel(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(strings.ToLower(value), "data:") {
		return ""
	}
	parsed, err := url.Parse(value)
	if err == nil && parsed.Host != "" {
		label := parsed.Host + strings.TrimRight(parsed.Path, "/")
		if label == "" {
			label = parsed.Host
		}
		return label
	}
	cleaned := strings.TrimRight(value, "/\\")
	if base := path.Base(cleaned); base != "." && base != "/" && base != "\\" {
		return base
	}
	return ""
}

func discordPatchDiff(oldText, newText string) string {
	lines := make([]string, 0, 8)
	for _, line := range toolDiffLines(oldText) {
		lines = append(lines, "-"+line)
	}
	for _, line := range toolDiffLines(newText) {
		lines = append(lines, "+"+line)
	}
	return strings.Join(lines, "\n")
}

func toolDiffLines(value string) []string {
	value = normalizeDiscordCode(value)
	value = strings.TrimSuffix(value, "\n")
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

func discordLineAndByteCounts(content string) string {
	normalized := normalizeDiscordCode(content)
	lines := 0
	if normalized != "" {
		lines = strings.Count(normalized, "\n") + 1
	}
	return fmt.Sprintf("%d lines · %d bytes", lines, len(content))
}

func discordWritePreview(value string) string {
	value = normalizeDiscordCode(value)
	if value == "" {
		return ""
	}
	lines := strings.Split(value, "\n")
	truncated := false
	if len(lines) > discordWritePreviewLines {
		lines = lines[:discordWritePreviewLines]
		truncated = true
	}
	preview := strings.Join(lines, "\n")
	if discordContentLength(preview) > discordWritePreviewUnits {
		preview = discordTruncateRunes(preview, discordWritePreviewUnits)
		truncated = true
	}
	if truncated {
		preview = strings.TrimRight(preview, "\n") + "\n… [truncated]"
	}
	return preview
}

func discordLanguageForPath(value string) string {
	switch strings.ToLower(path.Ext(strings.TrimSpace(value))) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".ts", ".tsx":
		return "typescript"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".sh":
		return "bash"
	case ".sql":
		return "sql"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".xml":
		return "xml"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".hpp":
		return "cpp"
	case ".rb":
		return "ruby"
	default:
		return "text"
	}
}

func rawToolStringArgument(args map[string]interface{}, key string) (string, bool) {
	value, ok := args[key].(string)
	return value, ok
}

func discordNumberArgument(args map[string]interface{}, key string) (string, bool) {
	switch value := args[key].(type) {
	case float64:
		if value == 0 {
			return "", false
		}
		return strconv.FormatFloat(value, 'f', -1, 64), true
	case float32:
		if value == 0 {
			return "", false
		}
		return strconv.FormatFloat(float64(value), 'f', -1, 32), true
	case int:
		if value == 0 {
			return "", false
		}
		return strconv.Itoa(value), true
	case int64:
		if value == 0 {
			return "", false
		}
		return strconv.FormatInt(value, 10), true
	default:
		return "", false
	}
}

func discordBoolArgument(args map[string]interface{}, key string) (bool, bool) {
	value, ok := args[key].(bool)
	return value, ok
}

func appendToolDuration(status string, durationMS int64) string {
	if duration := formatDiscordToolDuration(durationMS); duration != "" {
		return status + " in " + duration
	}
	return status
}

func formatDiscordToolDuration(durationMS int64) string {
	if durationMS <= 0 {
		return ""
	}
	if durationMS < 1000 {
		return fmt.Sprintf("%dms", durationMS)
	}
	seconds := float64(durationMS) / 1000
	if seconds < 10 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	return fmt.Sprintf("%.0fs", seconds)
}

func normalizeDiscordCode(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.TrimRight(value, "\n")
}

func sanitizeDiscordCodeBlock(value string) string {
	value = normalizeDiscordCode(value)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\r' {
			return '\n'
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
}

func renderDiscordCodeBlock(language, content string, limit int) string {
	content = sanitizeDiscordCodeBlock(content)
	if strings.TrimSpace(content) == "" {
		return ""
	}
	fence := discordCodeFence(content)
	opening := fence + strings.TrimSpace(sanitizeDiscordInline(language)) + "\n"
	closing := "\n" + fence
	overhead := discordContentLength(opening) + discordContentLength(closing)
	if overhead+1 > limit {
		return ""
	}
	available := limit - overhead
	if discordContentLength(content) > available {
		marker := "\n… [truncated]"
		if available <= discordContentLength(marker)+1 {
			return ""
		}
		content = discordTruncateRunes(content, available-discordContentLength(marker)) + marker
	}
	return opening + content + closing
}

func discordCodeFence(content string) string {
	longest, run := 0, 0
	for _, r := range content {
		if r != '`' {
			run = 0
			continue
		}
		run++
		if run > longest {
			longest = run
		}
	}
	length := 3
	if longest >= length {
		length = longest + 1
	}
	return strings.Repeat("`", length)
}

func renderDiscordBlockquote(content string, limit int) string {
	content = sanitizeDiscordDisplayText(content, true)
	if content == "" || limit <= 2 {
		return ""
	}
	quoted := "> " + strings.ReplaceAll(content, "\n", "\n> ")
	if discordContentLength(quoted) <= limit {
		return quoted
	}
	marker := "\n> … [truncated]"
	available := limit - discordContentLength(marker) - 2
	if available <= 0 {
		return truncateDiscordText(quoted, limit)
	}
	content = strings.TrimRight(discordTruncateRunes(content, available), "\n")
	return "> " + strings.ReplaceAll(content, "\n", "\n> ") + marker
}

func renderDiscordMarkdownBody(content string, limit int) string {
	content = strings.TrimSpace(content)
	if content == "" || limit <= 0 {
		return ""
	}
	if discordContentLength(content) <= limit {
		return content
	}
	marker := "\n… [truncated]"
	if limit <= discordContentLength(marker)+1 {
		return discordTruncateRunes(content, limit)
	}
	return strings.TrimRight(discordTruncateRunes(content, limit-discordContentLength(marker)), " \n\t") + marker
}

func toolStringArgument(args map[string]interface{}, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func quoteToolDetail(value string) string {
	value = sanitizeDiscordDisplayText(value, false)
	if value == "" {
		value = "the requested information"
	}
	return strconv.Quote(truncateDiscordText(value, discordToolArgumentValueLimit))
}

func formatMCPToolArguments(args map[string]interface{}) string {
	keys := make([]string, 0, len(args))
	for key := range args {
		if !isSensitiveToolArgument(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value, ok := formatToolArgumentValue(args[key])
		if !ok {
			continue
		}
		parts = append(parts, sanitizeDiscordInline(key)+"="+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return " with " + strings.Join(parts, ", ")
}

func formatToolArgumentValue(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case string:
		return quoteToolDetail(typed), true
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case []string:
		values := make([]string, 0, min(len(typed), 4))
		for i, item := range typed {
			if i == 4 {
				break
			}
			values = append(values, quoteToolDetail(item))
		}
		return "[" + strings.Join(values, ", ") + "]", true
	case []interface{}:
		values := make([]string, 0, min(len(typed), 4))
		for i, item := range typed {
			if i == 4 {
				break
			}
			formatted, ok := formatToolArgumentValue(item)
			if !ok {
				return "", false
			}
			values = append(values, formatted)
		}
		return "[" + strings.Join(values, ", ") + "]", true
	default:
		return "", false
	}
}

func isSensitiveToolArgument(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(normalized)
	for _, fragment := range []string{"auth", "bearer", "credential", "password", "passwd", "passphrase", "secret", "token", "cookie", "header", "key", "jwt", "session"} {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}
