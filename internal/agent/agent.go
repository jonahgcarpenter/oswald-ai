package agent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/plugins"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/compaction"
	tokenbudget "github.com/jonahgcarpenter/oswald-ai/internal/session/compaction/budget"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	toolbrowser "github.com/jonahgcarpenter/oswald-ai/internal/tools/browser"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/exposure"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	imagegenerate "github.com/jonahgcarpenter/oswald-ai/internal/tools/image_generate"
	toolskill "github.com/jonahgcarpenter/oswald-ai/internal/tools/skill_manage"
	visionanalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/vision_analyze"
	websearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/web_search"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	sessionHistoryCandidateLimit  = 1000
	sessionTurnTTL                = config.DefaultSessionInactivity
	emptyResponseRetryPrompt      = "Your previous completion contained no visible response. Review the question and continue where you left off."
	emptyResponseFallback         = "I blanked on the actual answer. Try again and I'll take another shot."
	commentaryResponseRetryPrompt = "Your previous message was only a commentary update without a final answer or tool call. Continue now: call the needed tool, or give the complete final answer to the user."
	contextCompactionFallback     = "I cannot continue because I ran out of context. Any completed actions have not been undone. Try splitting the remaining task into smaller steps."
	generatedImagePartialResponse = "The model could not finish the request. The generated images were cached but not delivered; any completed actions have not been undone. Ask again to continue editing."
	sessionPromptPressurePrefix   = "session-prompt-pressure-v1"
	// maxConsecutiveEmptyRetries bounds nudges per blank occurrence: each
	// blank gets up to this many continues with the same prompt.
	maxConsecutiveEmptyRetries = 2
	// maxEmptyRetriesPerTurn backstops the per-occurrence budget so a
	// blank-work-blank cycle still terminates at the hardcoded fallback.
	maxEmptyRetriesPerTurn = 4
	// providerErrorMarkerPrefix marks persisted provider failures as an
	// explicit error stub (OpenCode-style) so the next turn sees the failed
	// user prompt plus partial tool history instead of a silent gap.
	providerErrorMarkerPrefix = "[Provider error] "
	// interruptedByUserFallback marks turns canceled by the user (/stop,
	// shutdown, transport cancellation) so retries see the prompt plus the
	// tool results that completed before the stop instead of a silent gap.
	interruptedByUserFallback = "[Interrupted by user — partial results above are complete, work after this point never ran.]"
	// toolBudgetExhaustedNotice tells the model the safety-valve limit is
	// spent so it answers from gathered results instead of planning calls.
	toolBudgetExhaustedNotice = "The tool budget for this request is exhausted: no further tool calls are available. Review the results gathered so far and give your final answer now."
	// toolStuckNotice tells the model progress signals halted the loop so it
	// answers from gathered results instead of repeating unproductive calls.
	toolStuckNotice = "Tool progress stalled: further calls are repeating without productive results, so no further tool calls are available. Review the results gathered so far and give your final answer now."
	// iterationBudgetExhaustedNotice tells a subagent the per-request model
	// iteration cap is spent: summarize gathered results now and flag the
	// cutoff explicitly instead of starting new work.
	iterationBudgetExhaustedNotice = "The subagent iteration budget for this request is exhausted (maximum model responses reached): no further tool calls are available. Review the results gathered so far and give your final answer now, stating clearly that results above may be partial."
	// iterationBudgetStopReason marks a turn halted by the per-request model
	// iteration cap rather than by governance progress signals.
	iterationBudgetStopReason = "iteration_budget_exhausted"
)

func (a *Agent) Process(ctx context.Context, request Request) (response *Response, processErr error) {
	if !request.Principal.Authenticated() {
		return nil, errNoPrincipal
	}
	if !request.Stateless && len(request.ClientHistory) != 0 {
		return nil, errHistoryMode
	}
	historyContext, err := clientHistoryContext(request.ClientHistory)
	if err != nil {
		return nil, err
	}
	requestID := request.RequestID
	gateway := request.Principal.Gateway
	sessionKey := request.SessionKey
	senderID := request.Principal.CanonicalUserID
	displayName := request.DisplayName
	userPrompt := request.Prompt
	userImages := request.Images
	userDocuments := request.Documents
	streamCallback := request.StreamFunc
	startedAt := time.Now()
	// Resolve the turn's model target exactly once. Every provider call,
	// ledger row, snapshot, and persisted attribute below reads this turn-local
	// value, so pins, overrides, and config swaps mid-turn cannot split one
	// turn across transports.
	var target Target
	var degradations []LinkDegradation
	if request.ModelOverride != nil {
		if a.router == nil {
			return nil, errExplicitOverrideUnavailable
		}
		resolved, err := a.router.ResolveExplicit(request.ModelOverride.Provider, request.ModelOverride.Model)
		if err != nil {
			return nil, err
		}
		target = resolved
	} else if a.router != nil {
		target, degradations = a.router.Resolve(ctx, senderID, sessionKey, gateway, strings.TrimSpace(request.ChatID))
	} else {
		target = FixedTarget(a.model, a.provider, string(config.TransportChatCompletions), a.billingBaseURL, a.chatClient)
	}
	reqLog := a.log.Agent("agent", requestID, senderID, gateway, target.Model)
	if name := strings.TrimSpace(displayName); name != "" {
		reqLog = reqLog.With(config.F("user_id", name))
	}
	for _, degradation := range degradations {
		reqLog.Warn("agent.model.pin_invalid", "conversation model routing link skipped; falling back",
			config.F("link", degradation.Link), config.F("reason", degradation.Reason))
	}
	// Delegated children mirror this turn's resolved routing unless
	// delegation.* overrides it. Empty values attach nothing, so a turn with
	// no usable target keeps the delegate's default path.
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = requestctx.WithParentModel(ctx, target.Model, target.Provider)
	modelIterations, toolExecutionCount, toolBlockedCount := 0, 0, 0
	persistenceStatus := "not_attempted"
	usage := requestctx.UsageCollectorFromContext(ctx)
	usage.SetExecution(requestctx.ExecutionSnapshot{Model: target.Model, PersistenceStatus: "unknown"})
	defer func() {
		kind, status := "answer", "ok"
		if processErr != nil {
			kind, status = "error", "error"
		}
		if errors.Is(processErr, context.Canceled) {
			kind, status = "canceled", "ok"
		}
		if response != nil {
			response.ToolExecutionCount, response.ToolBlockedCount = toolExecutionCount, toolBlockedCount
			if response.Kind == "" {
				response.Kind = "answer"
			}
			if response.Error != "" {
				response.Kind = "provider_error"
			}
			kind = response.Kind
			response.PersistenceStatus = persistenceStatus
			if kind != "answer" {
				status = "degraded"
			}
			if kind == "provider_error" {
				status = "error"
			}
		}
		usage.SetExecution(requestctx.ExecutionSnapshot{ToolExecutionCount: toolExecutionCount, BlockedCount: toolBlockedCount,
			PersistenceStatus: persistenceStatus, ResponseKind: kind, Model: target.Model, IsComplete: true})
		reqLog.Debug("agent.response.complete", "completed agent generation", config.F("iteration_count", modelIterations),
			config.F("is_execution_complete", true), config.F("tool_blocked_count", toolBlockedCount),
			config.F("tool_execution_count", toolExecutionCount), config.F("duration_ms", time.Since(startedAt).Milliseconds()),
			config.F("response_kind", kind), config.F("persistence_status", persistenceStatus), config.F("status", status))
	}()
	reqLog.Debug("agent.request.start", "agent request started",
		config.F("prompt_chars", len(userPrompt)),
		config.F("image_count", len(userImages)),
		config.F("document_count", len(userDocuments)),
	)
	if a.pluginHooks != nil {
		// Observer only: session lifecycle never blocks admission.
		_ = a.pluginHooks.InvokeHook(ctx, plugins.HookSessionStart, map[string]any{"profile": senderID, "session_key": sessionKey}, 5*time.Second)
		defer func() {
			_ = a.pluginHooks.InvokeHook(context.Background(), plugins.HookSessionEnd, map[string]any{"profile": senderID, "session_key": sessionKey}, 5*time.Second)
		}()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Inject the resolved actor so tool handlers derive ownership from the same
	// principal used by gateways, commands, and the broker.
	ctx = requestctx.WithPrincipal(ctx, request.Principal)
	formationSourceText, _ := stripReplyContext(userPrompt)
	inherited := requestctx.MetadataFromContext(ctx)
	inherited.RequestID, inherited.SessionID, inherited.Model, inherited.CurrentUserText = requestID, sessionKey, target.Model, formationSourceText
	if inherited.Workload == "" {
		inherited.Workload = "foreground"
	}
	ctx = requestctx.WithMetadata(ctx, inherited)
	reqLog = reqLog.With(requestctx.LogFields(ctx)...)
	contextImages := make([]requestctx.InputImage, 0, len(userImages))
	for i, image := range userImages {
		contextImages = append(contextImages, requestctx.InputImage{ID: fmt.Sprintf("current-%d", i+1), MIMEType: image.MimeType, Data: image.Data, Source: image.Source})
	}
	ctx = requestctx.WithInputImages(ctx, contextImages)
	toolExposure := exposure.NewExposure()
	if strings.EqualFold(strings.TrimSpace(gateway), "openai") {
		toolExposure.HideBuiltins(imagegenerate.Name)
		toolExposure.HideBuiltins(toolclarify.Name)
	}
	ctx = requestctx.WithToolExposer(ctx, toolExposure)
	// Delegated children inherit the calling turn's tool visibility (and
	// narrow it further) so a child can never exceed what the parent may
	// call. The delegate manager reads this scope from the tool context.
	ctx = requestctx.WithParentToolScope(ctx, request.EnabledToolsets, request.MCPServers)
	// Background delivery routes its follow-up turn to the origin
	// conversation; ownership still comes from the principal.
	ctx = requestctx.WithTransportRouting(ctx, requestctx.TransportRouting{
		ChatID: request.ChatID, ChatLabel: request.ChatLabel,
		ChatDisplayName: request.ChatDisplayName, TransportProfile: request.TransportProfile,
		PlatformMessage: request.PlatformMessageID, IsDirect: request.IsDirect,
	})
	ctx = workspace.WithReviewer(ctx, workspace.NewLLMReviewer(target.Client, target.Model))
	// Parked approval asks surface while the tool call blocks: keep a
	// gateway-provided asker (real message on transports without live
	// progress), else fall back to a streaming status chunk.
	ctx = ensureEscalationNotify(ctx, streamCallback, gateway)
	// Parked clarify asks surface the same way while the tool call blocks.
	ctx = ensureClarifyAsk(ctx, streamCallback)
	// MCP form elicitation approvals reuse the same parked-ask path.
	ctx = ensureMCPElicitationAsk(ctx, streamCallback)
	toolGovernor := governance.New(a.toolPolicy)

	// Read the canonical user's operator-managed soul fresh on every request.
	soulStarted := time.Now()
	soulContent, soulErr := a.soul.Read(ctx, senderID)
	if soulErr != nil {
		reqLog.Warn("agent.soul.read_failed", "failed to read soul file", config.F("status", "error"), config.F("duration_ms", time.Since(soulStarted).Milliseconds()), config.ErrorField(soulErr))
		return nil, fmt.Errorf("read user soul: %w", soulErr)
	}
	reqLog.Debug("agent.soul.loaded", "loaded private soul file", config.F("duration_ms", time.Since(soulStarted).Milliseconds()), config.F("soul_chars", utf8.RuneCountInString(soulContent)))

	// The session-bound memory snapshot joins the operator soul in the system message.
	// Code-owned operating directives sit between the soul and the memory blocks.
	// Soul, file memory, and skills re-read before every model call so edits
	// land mid-turn; the runtime/env/session suffix below is turn-stable.
	directives := operatingDirectivesBlock()
	buildDynamicPrompt := func(soulText string) string {
		if strings.TrimSpace(soulText) == "" {
			return directives
		}
		if directives == "" {
			return soulText
		}
		return soulText + "\n\n" + directives
	}
	dynamicSystemPrompt := buildDynamicPrompt(soulContent)
	speakerLine := ""
	fileMemoryBlock := ""
	fileUserContent, fileMemoryContent := "", ""
	contextBlock := ""
	suffixBlocks := ""
	sessionGeneration := 0
	var sessionStartedAt time.Time
	if a.userMemory != nil && !request.Stateless {
		session, err := a.userMemory.ResolveSessionContext(ctx, senderID, sessionKey, sessionTurnTTL)
		if err != nil {
			return nil, fmt.Errorf("resolve tenant session: %w", err)
		} else {
			speakerLine = session.SpeakerIntro
			sessionGeneration = session.Generation
			sessionStartedAt = session.StartedAt
			reqLog.Debug("agent.session.loaded", "loaded tenant session context",
				config.F("session_generation", session.Generation),
				config.F("is_session_new", session.IsNewSession))
			if session.IsNewSession {
				reqLog.Debug("agent.session.bound", "bound tenant session context",
					config.F("session_generation", session.Generation))
			}
		}
	}
	if a.fileMemory != nil && !request.SkipMemory {
		filesStarted := time.Now()
		var userContent, memoryContent string
		bound := false
		if a.userMemory != nil && !request.Stateless && sessionGeneration > 0 {
			var err error
			userContent, memoryContent, bound, err = a.userMemory.SessionFileMemory(ctx, senderID, sessionKey, sessionGeneration)
			if err != nil {
				reqLog.Warn("agent.memory.files.bind_failed", "failed to load session file memory", config.F("status", "error"), config.F("duration_ms", time.Since(filesStarted).Milliseconds()), config.ErrorField(err))
				return nil, fmt.Errorf("load session file memory: %w", err)
			}
		}
		if !bound {
			var err error
			userContent, memoryContent, err = a.fileMemory.Read(ctx, senderID)
			if err != nil {
				reqLog.Warn("agent.memory.files.load_failed", "failed to load private memory files", config.F("status", "error"), config.F("duration_ms", time.Since(filesStarted).Milliseconds()), config.ErrorField(err))
				return nil, fmt.Errorf("read file memory: %w", err)
			}
			if a.userMemory != nil && !request.Stateless && sessionGeneration > 0 {
				userContent, memoryContent, err = a.userMemory.BindSessionFileMemory(ctx, senderID, sessionKey, sessionGeneration, userContent, memoryContent)
				if err != nil {
					reqLog.Warn("agent.memory.files.bind_failed", "failed to bind session file memory", config.F("status", "error"), config.F("duration_ms", time.Since(filesStarted).Milliseconds()), config.ErrorField(err))
					return nil, fmt.Errorf("bind session file memory: %w", err)
				}
			}
		}
		contextBlock = renderFileMemory(userContent, memoryContent)
		fileMemoryBlock = contextBlock
		fileUserContent, fileMemoryContent = userContent, memoryContent
		reqLog.Debug("agent.memory.files.loaded", "loaded private memory files", config.F("user_chars", utf8.RuneCountInString(userContent)), config.F("memory_chars", utf8.RuneCountInString(memoryContent)), config.F("is_session_snapshot", a.userMemory != nil && !request.Stateless && sessionGeneration > 0), config.F("duration_ms", time.Since(filesStarted).Milliseconds()))
	}
	appendContext := func(block string) {
		if block == "" {
			return
		}
		if strings.TrimSpace(suffixBlocks) == "" {
			suffixBlocks = block
		} else {
			suffixBlocks += "\n\n" + block
		}
	}
	appendContext(runtimeInfoBlock(request.Stateless, sessionStartedAt, time.Now(), time.Local, target.Model, target.Provider, gateway))
	appendContext(environmentInfoBlock(a.workspaceRoot))
	if !request.Stateless {
		appendContext(sessionContextBlock(gateway, request.ChatLabel, request.DisplayName))
	}
	appendContext(platformNotes(gateway))
	joinContext := func(blocks ...string) string {
		var kept []string
		for _, block := range blocks {
			if strings.TrimSpace(block) != "" {
				kept = append(kept, block)
			}
		}
		return strings.Join(kept, "\n\n")
	}
	contextBlock = joinContext(fileMemoryBlock, suffixBlocks)
	requestUser := providerUserValue(firstNonEmpty(speakerLine, displayName, senderID))
	meta := requestctx.MetadataFromContext(ctx)
	meta.SessionGeneration = sessionGeneration
	ctx = requestctx.WithMetadata(ctx, meta)
	if a.userMemory != nil && !request.Stateless && sessionGeneration > 0 && a.registry.HasHandler(imagegenerate.Name) {
		imagesStarted := time.Now()
		priorImages, err := a.userMemory.SessionImages(ctx, senderID, sessionKey, sessionGeneration)
		if err != nil {
			reqLog.Warn("agent.images.load_failed", "failed to load session images", config.F("status", "degraded"), config.ErrorField(err))
		} else {
			contextImages = append(contextImages, priorImages...)
			reqLog.Debug("agent.images.loaded", "loaded session images", config.F("image_count", len(priorImages)), config.F("duration_ms", time.Since(imagesStarted).Milliseconds()))
		}
		ctx = requestctx.WithInputImages(ctx, contextImages)
	}
	if gateway != "openai" && len(contextImages) > 0 && (a.registry.HasHandler(imagegenerate.Name) || a.registry.HasHandler(visionanalyze.Name) || a.registry.HasHandler(toolbrowser.VisionName)) {
		if a.imageCache == nil {
			return nil, errImageCacheDown
		}
		for i := range contextImages {
			if contextImages[i].Path != "" {
				if _, _, err := a.imageCache.Resolve(ctx, senderID, contextImages[i].Path); err != nil {
					return nil, fmt.Errorf("resolve image catalog source: %w", err)
				}
				continue
			}
			data, err := base64.StdEncoding.DecodeString(contextImages[i].Data)
			if err != nil {
				return nil, fmt.Errorf("decode image catalog source: %w", err)
			}
			assetID := contextImages[i].ID
			if contextImages[i].Source != "generated" {
				assetID = config.NewRequestID()
			}
			path, err := a.imageCache.SaveAsset(ctx, senderID, assetID, data, contextImages[i].MIMEType)
			if err != nil {
				return nil, fmt.Errorf("cache image catalog source: %w", err)
			}
			contextImages[i].Path = path
		}
		ctx = requestctx.WithInputImages(ctx, contextImages)
	}
	var recentTurns []memory.SessionTurn
	if a.userMemory != nil && !request.Stateless && sessionGeneration > 0 {
		var err error
		recentTurns, err = a.userMemory.RecentCompletedExchangesAfter(ctx, senderID, sessionKey, sessionGeneration, 0, sessionHistoryCandidateLimit)
		if err != nil {
			reqLog.Warn("agent.session_memory.context.failed", "failed to build session-memory context", config.F("status", "degraded"), config.ErrorField(err))
			recentTurns = nil
		} else {
			reqLog.Debug("agent.session_memory.context.loaded", "loaded session-memory context",
				config.F("candidate_turn_count", len(recentTurns)),
			)
		}
	}

	initialCatalog := a.toolsForRequest(ctx, request.Principal, toolExposure, request.EnabledToolsets, request.MCPServers, request.HideTools)
	mcpView := a.mcpProviderForRequest(request.MCPServers)
	if request.Stateless {
		var choiceErr error
		initialCatalog, choiceErr = a.toolsForStatelessRequest(initialCatalog, request.ClientTools, request.ClientToolChoice)
		if choiceErr != nil {
			reqLog.Debug("agent.loop.client_tool_choice", "rejected stateless tool choice",
				config.F("mode", request.ClientToolChoice.Mode),
				config.ErrorField(choiceErr))
			errCode := "named_tool_missing"
			if errors.Is(choiceErr, errNoToolsAvailable) {
				errCode = "no_tools_available"
			}
			return &Response{Kind: "invalid_tool_choice", Model: target.Model, ToolChoiceError: errCode}, nil
		}
	}
	// The skills index joins the trusted context only when its tool is
	// offered: an index without a load path would be a dangling pointer.
	// It prepends above memory so procedures are visible before personal notes.
	buildSkillBlocks := func(offered bool) string {
		return strings.TrimSpace(strings.TrimSpace(a.skillsGuidanceBlock(offered)) + "\n\n" + strings.TrimSpace(a.skillsIndexBlock(gateway, offered)))
	}
	skillOffered := catalogHas(initialCatalog, toolskill.Name)
	skillBlocks := buildSkillBlocks(skillOffered)
	contextBlock = joinContext(skillBlocks, fileMemoryBlock, suffixBlocks)
	inputLimit := a.inputLimitForTarget(ctx, target)
	reqLog.Debug("agent.context.budget_selected", "selected prompt budget for resolved model",
		config.F("model", target.Model),
		config.F("provider", target.Provider),
		config.F("prompt_budget", inputLimit))
	kept, _ := compaction.SplitKeepTail(recentTurns, tokenbudget.KeepTokens)
	minimumTail := len(kept)
	modelUserPrompt := promptWithAttachedImages(userPrompt, contextImages[:len(userImages)])
	userMemoryContent := sessionMemoryUserContent(userPrompt, contextImages[:len(userImages)])
	cachedMarkdown := ""
	if a.summarizer != nil && !request.Stateless && sessionGeneration > 0 {
		cachedMarkdown = a.summarizer.Get(senderID, sessionKey, sessionGeneration)
	}
	assemblePromptContext := func(prompt string) PromptContext {
		return AssemblePromptContext(dynamicSystemPrompt, contextBlock, prompt, userImages, cachedMarkdown, minimumTail, recentTurns, initialCatalog.Tools, inputLimit)
	}
	promptContext := assemblePromptContext(modelUserPrompt)
	// A reply block adds no information when it only repeats the assistant
	// message directly before this user turn. Require that message to survive
	// verbatim in the selected context; otherwise keep the explicit quote.
	if len(recentTurns) > 0 && replyQuoteMatchesAssistant(request.ReplyQuote, recentTurns[0].AssistantText) {
		if stripped, ok := stripReplyContext(userPrompt); ok && strings.TrimSpace(stripped) != "" {
			strippedModelPrompt := promptWithAttachedImages(stripped, contextImages[:len(userImages)])
			strippedContext := assemblePromptContext(strippedModelPrompt)
			if len(strippedContext.SelectedTurns) > 0 {
				userPrompt = stripped
				modelUserPrompt = strippedModelPrompt
				userMemoryContent = sessionMemoryUserContent(stripped, contextImages[:len(userImages)])
				promptContext = strippedContext
			}
		}
	}
	// Trim-then-compact for large->small swaps (issue #295): over budget (only
	// possible after a window shrink) drop oldest turns beyond the keep tail
	// unsummarized (still searchable) to the 70% line, then run the normal
	// single compaction on the session model. Never trims the keep tail or the
	// required prompt; if those alone exceed the trim line there is nothing
	// safe to drop.
	trimmed := false
	if !request.Stateless && a.summarizer != nil && sessionGeneration > 0 && len(recentTurns) > len(kept) &&
		promptContext.EstimatedBefore*100 > inputLimit*tokenbudget.TrimThresholdPercent {
		originalBefore := promptContext.EstimatedBefore
		trimTarget := inputLimit * tokenbudget.CompactionTriggerPercent / 100
		excess := originalBefore - trimTarget
		var dropIDs []int64
		dropCount := 0
		freed := 0
		for i := len(recentTurns) - 1; i >= len(kept) && freed < excess; i-- {
			turn := recentTurns[i]
			if turn.ID > 0 {
				dropIDs = append(dropIDs, turn.ID)
			}
			dropCount++
			freed += tokenbudget.EstimateMessagesTokens(memory.SessionTurnMessages(turn))
		}
		if dropCount > 0 {
			if len(dropIDs) > 0 {
				if markErr := a.userMemory.MarkSessionTurnsCompacted(ctx, senderID, sessionKey, sessionGeneration, dropIDs); markErr != nil {
					reqLog.Warn("agent.context.trim_mark_failed", "failed to mark trimmed turns",
						config.F("turn_count", len(dropIDs)),
						config.F("status", "degraded"), config.ErrorField(markErr))
				}
			}
			recentTurns = recentTurns[:len(recentTurns)-dropCount]
			kept, _ = compaction.SplitKeepTail(recentTurns, tokenbudget.KeepTokens)
			minimumTail = len(kept)
			promptContext = AssemblePromptContext(dynamicSystemPrompt, contextBlock, modelUserPrompt, userImages, cachedMarkdown, minimumTail, recentTurns, initialCatalog.Tools, inputLimit)
			trimmed = true
			reqLog.Debug("agent.context.trimmed", "trimmed oldest turns before compaction",
				config.F("trimmed_turn_count", dropCount),
				config.F("estimated_before", originalBefore),
				config.F("estimated_after", promptContext.EstimatedAfter),
				config.F("prompt_budget", inputLimit))
		}
	}
	// 70% trigger: blocking markdown compaction inside the lane head so the
	// next message in the same conversation queues behind it. The keep tail
	// stays verbatim beside the summary; older turns compact on the session's
	// resolved target (issue #295), so mid-session model switches and
	// large->small swaps take effect on the next turn. A trim in the same turn
	// forces the compaction below even if the estimate landed just under the line.
	candidates := recentTurns[len(kept):]
	if !request.Stateless && a.summarizer != nil && sessionGeneration > 0 && len(candidates) > 0 &&
		(promptContext.EstimatedBefore*100 >= inputLimit*tokenbudget.CompactionTriggerPercent || trimmed) {
		if streamCallback != nil {
			streamCallback(StreamChunk{Type: ChunkStatus, Text: "Compacting context..."})
		}
		markdown, usage, compactErr := summarizeForTarget(ctx, a.summarizer, candidates, target, cachedMarkdown)
		if compactErr != nil {
			reqLog.Warn("agent.context.compaction_failed", "failed to compact session context",
				config.F("status", "degraded"), config.ErrorField(compactErr))
		} else {
			a.summarizer.Set(senderID, sessionKey, sessionGeneration, markdown)
			if markErr := a.userMemory.MarkSessionTurnsCompacted(ctx, senderID, sessionKey, sessionGeneration, turnIDs(candidates)); markErr != nil {
				reqLog.Warn("agent.context.compaction_mark_failed", "failed to mark compacted turns",
					config.F("status", "degraded"), config.ErrorField(markErr))
			}
			a.recordChatUsage(ctx, reqLog, senderID, sessionKey, sessionGeneration, usage, target.Model, target.Provider, target.BillingBaseURL)
			cachedMarkdown = markdown
			promptContext = AssemblePromptContext(dynamicSystemPrompt, contextBlock, modelUserPrompt, userImages, cachedMarkdown, minimumTail, recentTurns, initialCatalog.Tools, inputLimit)
			reqLog.Debug("agent.context.compacted", "compacted session context to markdown",
				config.F("estimated_before", promptContext.EstimatedBefore),
				config.F("estimated_after", promptContext.EstimatedAfter),
				config.F("prompt_budget", inputLimit),
				config.F("compacted_turn_count", len(candidates)))
		}
	} else if !request.Stateless && a.summarizer != nil && sessionGeneration > 0 && len(recentTurns) > 0 &&
		promptContext.EstimatedBefore*100 >= inputLimit*tokenbudget.CompactionTriggerPercent {
		reqLog.Debug("agent.context.compaction_skipped", "skipped session compaction: history fits the keep tail")
	}
	messages := promptContext.Messages
	if request.Stateless {
		if historyContext != "" {
			messages = append(messages[:len(messages)-1], llm.ChatMessage{Role: "user", Content: historyContext}, messages[len(messages)-1])
		}
	}
	// Steered follow-ups ride the running turn instead of queueing behind it.
	// Drains happen at iteration boundaries so every extra model call carries
	// new user input and no dead call fires on unchanged messages. Entries
	// still pending when the host finishes auto-run as the next turn.
	steerInbox := request.Steer
	steeredCount := 0
	drainSteers := func() int {
		if steerInbox == nil || request.Stateless {
			return 0
		}
		// Steered media that would overflow the per-request image bound is
		// left pending: entries still pending when the host finishes
		// auto-run as the next turn, so overflow degrades to queuing.
		if steerImagesOverflow(steerInbox.Pending(), len(userImages)) {
			return 0
		}
		steers := steerInbox.Drain()
		if len(steers) == 0 {
			return 0
		}
		added := 0
		lastPlatformMessageID := ""
		for _, st := range steers {
			text := strings.TrimSpace(st.Text)
			steerCtxImages := a.cacheSteerImages(ctx, senderID, reqLog, st.Images)
			if text == "" && len(st.Images) == 0 {
				continue
			}
			content := strings.TrimSpace(promptWithAttachedImages(text, steerCtxImages))
			if content == "" && len(st.Images) > 0 {
				content = fmt.Sprintf("[User sent %d steered image(s)]", len(st.Images))
			}
			messages = append(messages, llm.ChatMessage{Role: "user", Content: content, Images: st.Images})
			memContent := strings.TrimSpace(sessionMemoryUserContent(text, steerCtxImages))
			if strings.TrimSpace(userMemoryContent) == "" {
				userMemoryContent = memContent
			} else if memContent != "" {
				userMemoryContent = userMemoryContent + "\n\n" + memContent
			}
			if st.PlatformMessageID != "" {
				lastPlatformMessageID = st.PlatformMessageID
			}
			added++
		}
		if added > 0 {
			steeredCount += added
			reqLog.Debug("agent.steer.consumed", "consumed steered follow-ups", config.F("steer_count", added), config.F("steered_total_count", steeredCount))
			if streamCallback != nil {
				streamCallback(StreamChunk{Type: ChunkSteer, PlatformMessageID: lastPlatformMessageID})
			}
		}
		return added
	}
	if request.Stateless {
		promptContext.RequiredEstimate = tokenbudget.EstimateRequest(messages, initialCatalog.Tools)
		promptContext.EstimatedBefore = promptContext.RequiredEstimate
		promptContext.EstimatedAfter = promptContext.RequiredEstimate
		promptContext.RequiredOverBudget = promptContext.RequiredEstimate > inputLimit
		if promptContext.RequiredOverBudget {
			return &Response{Kind: "over_budget", Model: target.Model}, nil
		}
	}
	if promptContext.RequiredOverBudget {
		reqLog.Warn("agent.context.over_budget", "prompt still exceeds budget after compaction",
			config.F("estimated_after", promptContext.EstimatedAfter),
			config.F("prompt_budget", promptContext.InputLimit),
		)
	}
	reqLog.Debug("agent.context.selected", "selected complete session exchanges",
		config.F("selected_turn_count", promptContext.SelectedTurnCount),
		config.F("omitted_turn_count", promptContext.OmittedTurnCount),
		config.F("is_summary_included", promptContext.SummaryIncluded),
		config.F("summary_chars", promptContext.SummaryChars),
		config.F("minimum_tail_count", promptContext.MinimumTailCount),
		config.F("estimated_before", promptContext.EstimatedBefore),
		config.F("estimated_after", promptContext.EstimatedAfter),
	)

	req := llm.ChatRequest{
		Model: target.Model,
		User:  requestUser,
		// Session affinity for providers that require it (OpenCode Go's
		// x-opencode-session). Stable per conversation so routing and
		// prompt-cache stay pinned; falls back to the request ID.
		SessionID: chatSessionID(sessionKey, requestID),
		// Model transport is independent of whether the gateway displays progress.
		Stream: true,
	}

	// Track content for the response and thinking for the current iteration.
	// Each iteration's reasoning belongs to its own tool-call batch; only the
	// final iteration's reasoning is stored on the final assistant row.
	var iterationThinking strings.Builder
	var accumulatedContent strings.Builder

	// toolAnnotations collects brief notes about tools used this request.
	// These are appended to the stored assistant message so future turns
	// show what tools were called without ballooning history size.
	var toolAnnotations []string
	toolHistory := memory.EmptyToolHistory()
	// providerErrorText records a hard provider failure persisted as an
	// annotated error turn so retries retain context. Empty on success.
	var providerErrorText string
	// storedTurn is hoisted so the cancellation handler below can persist
	// an interrupted stub when the turn never reaches finalize.
	var storedTurn memory.StoredSessionTurn
	// oswaldTimeline records server-side tool calls/results for API UIs.
	// It is populated whether or not a stream callback exists so stateless
	// non-streaming responses carry the same details timeline.
	var oswaldTimeline []OswaldToolEvent

	// Build the streaming callback that routes thinking vs content chunks.
	// Tool-call iterations are streamed too — the model may reason aloud before
	// deciding to call a tool. The stream pauses naturally while tools execute.
	var chatCallback func(llm.ChatMessage)
	if streamCallback != nil {
		chatCallback = func(chunk llm.ChatMessage) {
			if chunk.Thinking != "" {
				iterationThinking.WriteString(chunk.Thinking)
				streamCallback(StreamChunk{Type: ChunkThinking, Text: chunk.Thinking})
			}
			if chunk.Content != "" {
				if chunk.Phase != "commentary" {
					accumulatedContent.WriteString(chunk.Content)
				}
				streamCallback(StreamChunk{Type: ChunkContent, Text: chunk.Content})
			}
		}
	}

	captureIterationThinking := func(resp *llm.ChatResponse) string {
		reasoning := ""
		if resp != nil {
			reasoning = resp.Message.Thinking
		}
		if strings.TrimSpace(reasoning) == "" {
			reasoning = iterationThinking.String()
		}
		iterationThinking.Reset()
		iterationThinking.WriteString(reasoning)
		return reasoning
	}

	// refreshPrompt re-reads operator-managed prompt sources before every
	// model call so soul, file-memory, and skill edits land mid-turn instead
	// of waiting for a new session. It patches messages[0] only when
	// something changed and best-effort writes the file-memory snapshot
	// through so later turns in the same session keep the update. Re-read
	// failures keep the prior prompt and never fail the turn.
	refreshPrompt := func(skillOffered bool, tools []llm.Tool) {
		changed := false
		if a.soul != nil {
			if soulNew, err := a.soul.Read(ctx, senderID); err != nil {
				reqLog.Warn("agent.soul.refresh_failed", "failed to re-read soul file", config.F("status", "degraded"), config.ErrorField(err))
			} else if soulNew != soulContent {
				soulContent = soulNew
				dynamicSystemPrompt = buildDynamicPrompt(soulContent)
				changed = true
			}
		}
		if a.fileMemory != nil && !request.SkipMemory {
			if userNew, memNew, err := a.fileMemory.Read(ctx, senderID); err != nil {
				reqLog.Warn("agent.memory.files.refresh_failed", "failed to re-read private memory files", config.F("status", "degraded"), config.ErrorField(err))
			} else if userNew != fileUserContent || memNew != fileMemoryContent {
				fileUserContent, fileMemoryContent = userNew, memNew
				fileMemoryBlock = renderFileMemory(userNew, memNew)
				changed = true
				if a.userMemory != nil && !request.Stateless && sessionGeneration > 0 {
					if _, _, err := a.userMemory.UpdateSessionFileMemory(ctx, senderID, sessionKey, sessionGeneration, userNew, memNew); err != nil {
						reqLog.Warn("agent.memory.files.snapshot_refresh_failed", "failed to persist refreshed file memory snapshot", config.F("status", "degraded"), config.ErrorField(err))
					}
				}
			}
		}
		if skillNew := buildSkillBlocks(skillOffered); skillNew != skillBlocks {
			skillBlocks = skillNew
			changed = true
		}
		if !changed {
			return
		}
		contextBlock = joinContext(skillBlocks, fileMemoryBlock, suffixBlocks)
		if len(messages) > 0 && messages[0].Role == "system" {
			if strings.TrimSpace(contextBlock) == "" {
				messages[0].Content = dynamicSystemPrompt
			} else {
				messages[0].Content = dynamicSystemPrompt + "\n\n" + contextBlock
			}
		}
		if reqLog.Level() <= config.LevelDebug {
			reqLog.Debug("agent.context.refreshed", "refreshed system prompt mid-turn",
				config.F("soul_chars", utf8.RuneCountInString(soulContent)),
				config.F("user_chars", utf8.RuneCountInString(fileUserContent)),
				config.F("memory_chars", utf8.RuneCountInString(fileMemoryContent)),
				config.F("skill_chars", utf8.RuneCountInString(skillBlocks)),
				config.F("estimated", tokenbudget.EstimateRequest(messages, tools)))
		}
	}

	var lastResp *llm.ChatResponse
	var outputAttachments []media.OutputAttachment
	var generatedImages []requestctx.InputImage
	generatedPreviewCount := 0
	imageHighwater := make(map[string]int)
	for _, image := range contextImages {
		if image.VersionHighwater > imageHighwater[image.ImageID] {
			imageHighwater[image.ImageID] = image.VersionHighwater
		}
	}
	toolGovernanceStopReason := ""
	temporaryParserFallback := false
	imageSizeFallbackUsed := false
	// emptyConsecutive counts back-to-back blanks for the per-occurrence
	// budget and resets on productive iterations; emptyTotal is the
	// absolute per-turn backstop.
	emptyConsecutive := 0
	emptyTotal := 0
	commentaryRetries := 0
	// lengthContinued bounds max_tokens truncation recovery to a single
	// continuation pass. lengthPrefix preserves the truncated partial text so
	// the resumed answer is concatenated, not replaced.
	lengthContinued := false
	var lengthPrefix strings.Builder
	var lengthPrefixThinking strings.Builder
	useFallback := func(content string) {
		accumulatedContent.Reset()
		accumulatedContent.WriteString(content)
		lastResp = &llm.ChatResponse{Model: target.Model, Message: llm.ChatMessage{Role: "assistant", Content: content}, DoneReason: llm.FinishStop}
		if streamCallback != nil {
			streamCallback(StreamChunk{Type: ChunkContent, Text: content})
		}
	}

	// Cancellation persists an interrupted stub so the next turn sees the
	// prompt plus the tool results that completed before the stop instead
	// of a silent gap (OpenCode-style). The gateway sends no message on
	// cancel, so the stub is marked delivered inline with a detached
	// context; send failures keep it pending (invisible, as today) rather
	// than failing the stop. Runs before the usage snapshot above (LIFO).
	defer func() {
		if processErr == nil || storedTurn.ID != 0 {
			return
		}
		if !errors.Is(processErr, context.Canceled) && !errors.Is(processErr, context.DeadlineExceeded) {
			return
		}
		if request.Stateless || a.userMemory == nil || sessionGeneration <= 0 || strings.TrimSpace(userMemoryContent) == "" {
			return
		}
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		finalThinking := iterationThinking.String()
		storedReplay := memory.SessionTurn{UserText: userMemoryContent, AssistantText: interruptedByUserFallback, ToolNames: uniqueToolNames(toolAnnotations), ToolHistory: toolHistory}
		completedPressure := tokenbudget.EstimateCompletedRequest(promptContext.EstimatedBefore, storedReplay.UserText, memory.SessionTurnMessages(storedReplay))
		for i := range generatedImages {
			generatedImages[i].VersionHighwater = imageHighwater[generatedImages[i].ImageID]
		}
		imagesForStorage := make([]requestctx.InputImage, 0, len(generatedImages))
		for i := len(contextImages) - 1; i >= 0; i-- {
			for _, selected := range generatedImages {
				if selected.ID == contextImages[i].ID {
					imagesForStorage = append(imagesForStorage, selected)
					break
				}
			}
		}
		sessionModel := strings.TrimSpace(target.Model)
		if lastResp != nil && strings.TrimSpace(lastResp.Model) != "" {
			sessionModel = strings.TrimSpace(lastResp.Model)
		}
		modelConfig, _ := json.Marshal(map[string]any{"gateway_runtime": map[string]any{"provider": strings.TrimSpace(target.Provider), "base_url": strings.TrimSpace(target.BillingBaseURL), "api_mode": transportOrFallback(target.Transport)}})
		systemPromptText := ""
		if len(promptContext.Messages) > 0 && promptContext.Messages[0].Role == "system" {
			systemPromptText = promptContext.Messages[0].Content
		}
		systemPromptHash := ""
		if systemPromptText != "" {
			sum := sha256.Sum256([]byte(systemPromptText))
			systemPromptHash = hex.EncodeToString(sum[:])
		}
		chatType := "group"
		if request.IsDirect {
			chatType = "dm"
		}
		persistenceStatus = "failed"
		turn, err := a.userMemory.AppendPendingSessionTurn(persistCtx, memory.SessionTurnWrite{SessionID: sessionKey, UserID: senderID, Generation: sessionGeneration, UserText: userMemoryContent, AssistantText: interruptedByUserFallback, GroupGateway: meta.GroupGateway, GroupChatID: meta.GroupChatID, PublicUserText: meta.PublicUserText, ToolNames: toolAnnotations, History: toolHistory, Images: imagesForStorage, TTL: sessionTurnTTL, AssistantFinishReason: "canceled", AssistantReasoning: finalThinking, UserPlatformMessageID: request.PlatformMessageID, Model: sessionModel, BillingProvider: strings.TrimSpace(target.Provider), BillingBaseURL: strings.TrimSpace(target.BillingBaseURL), ModelConfig: string(modelConfig), ChatID: strings.TrimSpace(request.ChatID), ChatType: chatType, ChatDisplayName: strings.TrimSpace(request.ChatDisplayName), Platform: strings.TrimSpace(gateway), TransportProfile: strings.TrimSpace(request.TransportProfile), PlatformUserID: strings.TrimSpace(request.Principal.ExternalID), PlatformDisplayName: strings.TrimSpace(displayName), SystemPromptHash: systemPromptHash, SystemPromptText: systemPromptText, ActivityDescription: "canceled", Pressure: memory.SessionPromptPressure{Tokens: completedPressure, Limit: promptContext.InputLimit, Version: promptPressureVersion(target.Model, promptContext.InputLimit)}})
		if err != nil {
			reqLog.Warn("agent.session_memory.interrupted_write_failed", "failed to persist interrupted turn", config.F("status", "degraded"), config.ErrorField(err))
			return
		}
		if turn.ID == 0 {
			return
		}
		if turn.SkippedImages > 0 {
			reqLog.Warn("agent.images.persist_skipped", "skipped image references during turn persistence", config.F("skipped_image_count", turn.SkippedImages), config.F("status", "degraded"))
		}
		storedTurn = turn
		persistenceStatus = "pending"
		if err := a.userMemory.MarkSessionTurnDelivered(persistCtx, senderID, turn.ID); err != nil {
			reqLog.Warn("agent.session_memory.interrupted_mark_failed", "failed to mark interrupted turn delivered", config.F("turn_id", turn.ID), config.F("status", "degraded"), config.ErrorField(err))
		}
	}()

	// Agentic loop: the model runs, may call tools, receives results, then runs again.
	// The loop exits when the model stops issuing tool calls, the request context
	// expires, or request-local tool governance exhausts a safety budget.
	for iteration := 1; ; iteration++ {
		// Reset per-iteration accumulators: content is retained only from the
		// final response turn, and reasoning belongs to the current iteration.
		accumulatedContent.Reset()
		iterationThinking.Reset()
		// Synthetic fallback responses are built locally, never submitted to a
		// provider, and must not count as model calls in the usage ledger.
		respSynthetic := false

		catalog := a.toolsForRequest(ctx, request.Principal, toolExposure, request.EnabledToolsets, request.MCPServers, request.HideTools)
		if request.Stateless {
			var choiceErr error
			catalog, choiceErr = a.toolsForStatelessRequest(catalog, request.ClientTools, request.ClientToolChoice)
			if choiceErr != nil {
				// The initial catalog already validated the choice; a later
				// failure means the offered catalog changed mid-request.
				// Degrade to no tools rather than failing streamed work.
				reqLog.Debug("agent.loop.client_tool_choice", "degraded stateless tool choice",
					config.F("iteration", iteration),
					config.F("mode", request.ClientToolChoice.Mode),
					config.ErrorField(choiceErr))
				catalog = offeredToolCatalog{Policies: make(map[string]governance.ToolPolicy)}
			}
		}
		req.Tools = catalog.Tools
		// Re-read soul, file memory, and skills before every model call so
		// edits from prior tool executions land immediately.
		refreshPrompt(catalogHas(catalog, toolskill.Name), catalog.Tools)
		// Caller generation parameters apply to every provider call in the
		// stateless loop; sampling/stop shape each model invocation equally.
		req.Temperature, req.TopP = nil, nil
		req.FrequencyPenalty, req.PresencePenalty = nil, nil
		req.Seed, req.Stop = nil, nil
		if request.Stateless && request.ClientGeneration != nil {
			req.Temperature = request.ClientGeneration.Temperature
			req.TopP = request.ClientGeneration.TopP
			req.FrequencyPenalty = request.ClientGeneration.FrequencyPenalty
			req.PresencePenalty = request.ClientGeneration.PresencePenalty
			req.Seed = request.ClientGeneration.Seed
			req.Stop = request.ClientGeneration.Stop
			req.MaxTokens = request.ClientGeneration.MaxTokens
			req.Format = request.ClientGeneration.ResponseFormat
		}
		// Spec forcing is first-call only: later iterations revert to auto so
		// executed Oswald tools cannot force an endless tool-call loop.
		// Single-tool catalogs also disable parallel calls per provider
		// contract unless the caller overrode the preference explicitly.
		req.ToolChoice = ""
		req.ParallelToolCalls = request.ClientParallelToolCalls
		if request.Stateless && iteration == 1 && len(catalog.Tools) > 0 {
			switch request.ClientToolChoice.Mode {
			case "required", "named":
				req.ToolChoice = llm.ToolChoiceRequired
			case "allowed":
				if request.ClientToolChoice.AllowedMode == "required" {
					req.ToolChoice = llm.ToolChoiceRequired
				}
			}
			if req.ParallelToolCalls == nil {
				single := request.ClientToolChoice.Mode == "named" ||
					(request.ClientToolChoice.Mode == "allowed" && len(request.ClientToolChoice.Allowed) == 1)
				if single {
					disabled := false
					req.ParallelToolCalls = &disabled
				}
			}
		}
		// Steers drained here ride the next model call with new user input.
		// Draining before assignment guarantees no dead call on unchanged
		// messages; each extra iteration below carries steered text.
		drainSteers()
		req.Messages = messages
		if request.Stateless && tokenbudget.EstimateRequest(req.Messages, req.Tools) > inputLimit {
			return &Response{Kind: "over_budget", Model: target.Model}, nil
		}
		if request.MaxModelResponses > 0 && modelIterations >= request.MaxModelResponses {
			toolGovernanceStopReason = iterationBudgetStopReason
			reqLog.Debug("agent.tool_budget.iteration_cap", "model iteration cap reached",
				config.F("reason_code", toolGovernanceStopReason),
				config.F("iteration_count", modelIterations),
				config.F("status", "degraded"))
			break
		}
		reqLog.Debug("agent.model.call", "calling model",
			config.F("iteration", iteration),
			config.F("is_streaming", req.Stream),
			config.F("tool_count", len(req.Tools)),
		)

		modelIterations++
		resp, err, imageRetriesExhausted := a.chatWithImageRetries(ctx, target.Client, req, chatCallback, reqLog)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if llm.IsContextLengthExceededError(err) && !request.Stateless && a.summarizer != nil && sessionGeneration > 0 && len(recentTurns) > 0 {
				if len(candidates) > 0 {
					if streamCallback != nil {
						streamCallback(StreamChunk{Type: ChunkStatus, Text: "Compacting context..."})
					}
					if markdown, usage, compactErr := summarizeForTarget(ctx, a.summarizer, candidates, target, cachedMarkdown); compactErr == nil {
						a.summarizer.Set(senderID, sessionKey, sessionGeneration, markdown)
						if markErr := a.userMemory.MarkSessionTurnsCompacted(ctx, senderID, sessionKey, sessionGeneration, turnIDs(candidates)); markErr != nil {
							reqLog.Warn("agent.context.compaction_mark_failed", "failed to mark compacted turns",
								config.F("status", "degraded"), config.ErrorField(markErr))
						}
						a.recordChatUsage(ctx, reqLog, senderID, sessionKey, sessionGeneration, usage, target.Model, target.Provider, target.BillingBaseURL)
						rebuilt := AssemblePromptContext(dynamicSystemPrompt, contextBlock, modelUserPrompt, userImages, markdown, len(kept), recentTurns, req.Tools, inputLimit)
						messages = rebuilt.Messages
						if emptyConsecutive > 0 && (len(messages) == 0 || messages[len(messages)-1].Content != emptyResponseRetryPrompt) {
							messages = append(messages, llm.ChatMessage{Role: "user", Content: emptyResponseRetryPrompt})
						}
						req.Messages = messages
						reqLog.Warn("agent.context.provider_overflow_recovery", "retrying model call after provider context overflow",
							config.F("iteration", iteration), config.F("status", "retry"), config.ErrorField(err))
						modelIterations++
						resp, err, imageRetriesExhausted = a.chatWithImageRetries(ctx, target.Client, req, chatCallback, reqLog)
					}
				}
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if errors.Is(err, context.Canceled) {
				return nil, err
			}
			// A failed continuation after length truncation still delivers the
			// preserved partial as a visibly truncated turn instead of a
			// generic provider error. lastResp still holds the length partial.
			if lengthPrefix.Len() > 0 && lastResp != nil && llm.NormalizeFinishReason(lastResp.DoneReason) == llm.FinishLength {
				reqLog.Warn("agent.response.length_continue_failed", "length continuation failed; delivering truncated partial",
					config.F("status", "degraded"),
					config.ErrorField(err),
				)
				goto finalize
			}
			if err != nil && llm.IsContextLengthExceededError(err) {
				useFallback(contextCompactionFallback)
				goto finalize
			}
			if err == nil {
				// Continue with the response recovered after compaction.
				reqLog.Debug("agent.model.context_retry_recovered", "model recovered after context compaction")
			} else if len(generatedImages) > 0 && !llm.IsRetryableStreamError(err) {
				useFallback(generatedImagePartialResponse)
				goto finalize
			} else if imageRetriesExhausted {
				imageSizeFallbackUsed = true
				respSynthetic = true
				resp = &llm.ChatResponse{Model: target.Model, Message: llm.ChatMessage{Role: "assistant", Content: imageSizeFallback}}
				if streamCallback != nil {
					streamCallback(StreamChunk{Type: ChunkContent, Text: imageSizeFallback})
				}
			} else if llm.IsRetryableStreamError(err) {
				// Temporary workaround for an upstream Ollama/Qwen tool-markup parser
				// defect. Retry the identical request once and remove this branch when fixed.
				reqLog.Warn("agent.model.temporary_parser_retry", "retrying model call after upstream tool parser failure",
					config.F("iteration", iteration),
					config.F("retry_attempt", 1),
					config.F("status", "retry"),
					config.ErrorField(err),
				)
				modelIterations++
				resp, err = target.Client.Chat(ctx, req, chatCallback)
				if errors.Is(err, context.Canceled) {
					return nil, err
				}
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				if err == nil {
					reqLog.Debug("agent.model.temporary_parser_retry_recovered", "model call recovered after upstream tool parser failure",
						config.F("iteration", iteration),
						config.F("retry_attempt", 1),
						config.F("is_recovered", true),
						config.F("status", "degraded"),
					)
				} else {
					reqLog.Debug("agent.model.temporary_parser_retry_failed", "model retry failed after upstream tool parser failure",
						config.F("iteration", iteration),
						config.F("retry_attempt", 1),
						config.F("is_recovered", false),
						config.F("status", "error"),
						config.ErrorField(err),
					)
					if len(generatedImages) > 0 {
						if llm.IsContextLengthExceededError(err) {
							useFallback(contextCompactionFallback)
						} else {
							useFallback(generatedImagePartialResponse)
						}
						goto finalize
					}
					if llm.IsRetryableStreamError(err) {
						temporaryParserFallback = true
						respSynthetic = true
						resp = &llm.ChatResponse{Model: target.Model, Message: llm.ChatMessage{Role: "assistant", Content: emptyResponseFallback}}
						if streamCallback != nil {
							streamCallback(StreamChunk{Type: ChunkContent, Text: emptyResponseFallback})
						}
					} else {
						errorText := config.SafeErrorText(fmt.Errorf("model failed: %w", err))
						if !request.Stateless && a.userMemory != nil && sessionGeneration > 0 {
							providerErrorText = errorText
							useFallback(providerErrorMarkerPrefix + errorText)
							goto finalize
						}
						return &Response{Model: target.Model, Response: errorText, Error: errorText}, nil
					}
				}
			} else if emptyConsecutive > 0 && len(generatedImages) == 0 {
				// An empty-response continue was already spent: the model had
				// its extra chance, so a generic failure here maps to the
				// empty fallback, not a provider error.
				reqLog.Warn("agent.response.empty_retry_failed", "empty-response retry failed",
					config.F("status", "degraded"),
					config.ErrorField(err),
				)
				useFallback(emptyResponseFallback)
				goto finalize
			} else {
				errorText := config.SafeErrorText(fmt.Errorf("model failed: %w", err))
				if !request.Stateless && a.userMemory != nil && sessionGeneration > 0 {
					providerErrorText = errorText
					useFallback(providerErrorMarkerPrefix + errorText)
					goto finalize
				}
				return &Response{Model: target.Model, Response: errorText, Error: errorText}, nil
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}

		normalizeToolCallIDs(&resp.Message, iteration)
		lastResp = resp
		iterationReasoning := captureIterationThinking(resp)
		if !respSynthetic {
			a.recordChatUsage(ctx, reqLog, senderID, sessionKey, sessionGeneration, resp, target.Model, target.Provider, target.BillingBaseURL)
		}
		if iteration == 1 && resp.PromptTokens > 0 {
			reqLog.Debug("agent.context.estimated_vs_actual", "compared estimated and actual prompt tokens",
				config.F("estimated_after", promptContext.EstimatedAfter),
				config.F("actual_prompt_tokens", resp.PromptTokens),
			)
		}

		reqLog.Debug("agent.loop.iteration", "completed agent loop iteration",
			config.F("iteration", iteration),
			config.F("tool_call_count", len(resp.Message.ToolCalls)),
			config.F("thinking_chars", len(resp.Message.Thinking)),
			config.F("content_chars", len(resp.Message.Content)),
			config.F("finish_reason", llm.NormalizeFinishReason(resp.DoneReason)),
		)

		// The provider terminal finish reason is the authoritative
		// turn-complete signal. Content shape alone never completes a turn.
		doneReason := llm.NormalizeFinishReason(resp.DoneReason)
		hasTools := len(resp.Message.ToolCalls) > 0
		if doneReason == "" {
			reqLog.Warn("agent.response.missing_finish_reason", "provider omitted finish reason; using text-shape fallback",
				config.F("tool_call_count", len(resp.Message.ToolCalls)),
				config.F("status", "degraded"),
			)
		}

		// max_tokens truncation never delivers partial text as finished.
		// Append the partial assistant message and run one bounded
		// continuation pass; a second length still truncates the turn.
		if doneReason == llm.FinishLength {
			if len(resp.Message.ToolCalls) > 0 {
				reqLog.Warn("agent.response.length_with_tools", "ignoring partial tool calls from length-truncated response",
					config.F("tool_call_count", len(resp.Message.ToolCalls)),
					config.F("status", "degraded"),
				)
			}
			if lengthContinued {
				reqLog.Debug("agent.loop.complete", "agent loop completed on repeated length truncation",
					config.F("iteration_count", iteration),
					config.F("finish_reason", doneReason),
				)
				break
			}
			lengthContinued = true
			partialContent := resp.Message.Content
			if partialContent == "" {
				partialContent = accumulatedContent.String()
			}
			if strings.TrimSpace(partialContent) != "" {
				lengthPrefix.WriteString(partialContent)
			}
			if strings.TrimSpace(iterationReasoning) != "" {
				lengthPrefixThinking.WriteString(iterationReasoning)
			}
			// Preserve the partial for model context: the continuation
			// resumes where the truncation cut off.
			messages = append(messages, resp.Message)
			reqLog.Warn("agent.response.length_continue", "length-truncated response; running one continuation pass",
				config.F("iteration", iteration),
				config.F("status", "retry"),
			)
			continue
		}
		// A length-truncated prefix was recovered: tool and text paths below
		// operate on the resumed turn, while finalize prepends the prefix.
		if hasTools && doneReason != llm.FinishContentFilter {
			if doneReason != "" && doneReason != llm.FinishToolCalls {
				reqLog.Warn("agent.response.finish_mismatch", "tool calls with non-tool finish reason; executing tools",
					config.F("finish_reason", doneReason),
					config.F("tool_call_count", len(resp.Message.ToolCalls)),
					config.F("status", "degraded"),
				)
			}
		} else if !hasTools {
			if doneReason == llm.FinishToolCalls {
				reqLog.Warn("agent.response.tool_calls_missing", "tool_calls finish reason without parsable calls; treating as empty",
					config.F("status", "degraded"),
				)
			} else if doneReason == llm.FinishContentFilter {
				reqLog.Debug("agent.loop.complete", "agent loop completed on content filter",
					config.F("iteration_count", iteration),
					config.F("finish_reason", doneReason),
					config.F("status", "degraded"),
				)
				break
			} else {
				// stop / empty legacy fallback / unknown: text completes the
				// turn unless it is blank (empty-retry) or steered.
				// A steered follow-up always forces one more model call so the
				// correction is never swallowed by loop exit and never fires a
				// dead call on unchanged messages.
				if strings.TrimSpace(resp.Message.Phase) == "commentary" && len(resp.Message.ToolCalls) == 0 {
					if commentaryRetries < 1 {
						commentaryRetries++
						messages = append(messages, resp.Message, llm.ChatMessage{Role: "user", Content: commentaryResponseRetryPrompt})
						reqLog.Warn("agent.response.commentary_retry", "model ended turn on commentary-phase text; continuing",
							config.F("retry_attempt", commentaryRetries),
							config.F("status", "retry"))
						continue
					}
					useFallback(emptyResponseFallback)
					break
				}
				if drainSteers() > 0 {
					continue
				}
				visibleContent := accumulatedContent.String()
				if visibleContent == "" {
					visibleContent = resp.Message.Content
				}
				if lengthPrefix.Len() > 0 {
					visibleContent = lengthPrefix.String() + visibleContent
				}
				if strings.TrimSpace(visibleContent) == "" && emptyConsecutive < maxConsecutiveEmptyRetries && emptyTotal < maxEmptyRetriesPerTurn {
					emptyConsecutive++
					emptyTotal++
					messages = append(messages, llm.ChatMessage{Role: "user", Content: emptyResponseRetryPrompt})
					reqLog.Warn("agent.response.empty_retry", "model returned no visible response; retrying",
						config.F("thinking_chars", len(resp.Message.Thinking)),
						config.F("retry_attempt", emptyTotal),
						config.F("status", "retry"),
					)
					continue
				}
				reqLog.Debug("agent.loop.complete", "agent loop completed",
					config.F("iteration_count", iteration),
					config.F("finish_reason", doneReason),
				)
				break
			}
			if doneReason == llm.FinishToolCalls {
				// Claimed tool_calls but nothing parsable: give the model one
				// empty-retry chance with tools intact before degrading.
				if drainSteers() > 0 {
					continue
				}
				visibleContent := accumulatedContent.String()
				if visibleContent == "" {
					visibleContent = resp.Message.Content
				}
				if strings.TrimSpace(visibleContent) == "" && emptyConsecutive < maxConsecutiveEmptyRetries && emptyTotal < maxEmptyRetriesPerTurn {
					emptyConsecutive++
					emptyTotal++
					messages = append(messages, llm.ChatMessage{Role: "user", Content: emptyResponseRetryPrompt})
					reqLog.Warn("agent.response.empty_retry", "tool_calls reason without tools; retrying",
						config.F("retry_attempt", emptyTotal),
						config.F("status", "retry"),
					)
					continue
				}
				reqLog.Debug("agent.loop.complete", "agent loop completed on tool_calls without tools",
					config.F("iteration_count", iteration),
					config.F("finish_reason", doneReason),
					config.F("status", "degraded"),
				)
				break
			}
		} else {
			// content_filter with partial tool calls: never execute partial
			// invocations; deliver the text as a degraded filtered turn.
			reqLog.Debug("agent.loop.complete", "agent loop completed on content filter with partial tools ignored",
				config.F("iteration_count", iteration),
				config.F("finish_reason", doneReason),
				config.F("status", "degraded"),
			)
			break
		}
		// The response did productive work, so the per-occurrence blank
		// budget resets: the next blank gets a fresh set of continues.
		emptyConsecutive = 0
		// Stateless API: caller-owned tools are never executed server-side.
		// Return them verbatim so the external app can run the standard loop.
		// Only currently offered tools qualify; disallowed or hallucinated
		// names fall through to governance below.
		if request.Stateless && len(request.ClientTools) > 0 {
			var clientCalls []llm.ToolCall
			for _, tc := range resp.Message.ToolCalls {
				if _, offered := catalog.Policies[tc.Function.Name]; !offered {
					continue
				}
				if a.isClientToolCall(request.ClientTools, tc.Function.Name) {
					clientCalls = append(clientCalls, tc)
				}
			}
			if len(clientCalls) > 0 {
				finalThinking := iterationReasoning
				finalContent := accumulatedContent.String()
				if finalContent == "" {
					finalContent = resp.Message.Content
				}
				reqLog.Debug("agent.loop.client_tools", "returning caller-owned tool calls",
					config.F("iteration", iteration),
					config.F("tool_call_count", len(clientCalls)),
					config.F("finish_reason", llm.NormalizeFinishReason(resp.DoneReason)))
				response := &Response{Kind: "tool_calls", Model: target.Model, Response: finalContent, Thinking: finalThinking, ToolCalls: clientCalls, OswaldTools: oswaldTimeline, ServiceTier: request.ServiceTier}
				response.setObservedUsage(usage.Snapshot())
				return response, nil
			}
		}
		iterationDecision := toolGovernor.BeginToolIteration()

		// Append the assistant turn (including its tool calls) to the conversation.
		messages = append(messages, resp.Message)

		// Execute each tool call and inject the results as tool response messages.
		// NOTE: Most models only emit one tool call at a time, but we handle
		// multiple to be safe.
		historyBatch := memory.ToolHistoryBatch{AssistantContent: resp.Message.Content, AssistantReasoning: iterationReasoning}
		for _, tc := range resp.Message.ToolCalls {
			toolName := tc.Function.Name
			toolCallID := tc.ID
			toolStartedAt := time.Now()
			isClientTool := request.Stateless && a.isClientToolCall(request.ClientTools, toolName)

			// Emit a structured tool-call chunk so UIs can render the invocation.
			callPayload := toolStreamPayload(toolName, tc.Function.Arguments, "", 0, false)
			oswaldTimeline = append(oswaldTimeline, OswaldToolEvent{
				Name:      callPayload.Name,
				Phase:     "call",
				Arguments: callPayload.Arguments,
			})
			if streamCallback != nil {
				streamCallback(StreamChunk{Type: ChunkToolCall, Tool: callPayload})
			}

			var toolContent string
			var execErr error
			result := governance.Result{}
			policy, advertised := catalog.Policies[toolName]
			decision := governance.Decision{ReasonCode: iterationDecision.ReasonCode}
			var guardAdvice governance.GuardrailAdvice
			var observeOut governance.ObserveResult
			if !isClientTool {
				execErr = validateToolCallArguments(tc)
			}
			if isClientTool {
				// Caller-owned tools never execute server-side; leave the
				// verbatim round-trip path to handle them. Mark allowed so
				// no governance state is touched.
				decision = governance.Decision{Allowed: true}
			} else if iterationDecision.Allowed {
				decision = toolGovernor.BeforeExecution(toolName, tc.Function.Arguments, policy, advertised)
			}
			if decision.Allowed && !isClientTool {
				toolExecutionCount++
				usage.SetExecution(requestctx.ExecutionSnapshot{ToolExecutionCount: toolExecutionCount, BlockedCount: toolBlockedCount, PersistenceStatus: "unknown", Model: target.Model})
				toolMeta := requestctx.MetadataFromContext(ctx)
				toolMeta.ParentOperationID = toolMeta.OperationID
				toolMeta.OperationID = config.NewRequestID()
				reqLog.Debug("agent.tool.start", "starting authorized tool execution", config.F("tool_name", toolName))
				isGenerated := toolName == imagegenerate.Name
				var plannedImage requestctx.InputImage
				selectedSlot := -1
				if execErr == nil && isGenerated {
					plannedImage, selectedSlot, execErr = planGeneratedImage(tc.Function.Arguments, contextImages, generatedImages)
					if execErr == nil {
						if plannedImage.ImageID == "" {
							plannedImage.ImageID = config.NewRequestID()
						}
						plannedImage.Version = imageHighwater[plannedImage.ImageID] + 1
						if a.userMemory != nil && sessionGeneration > 0 {
							plannedImage.Version, execErr = a.userMemory.ReserveImageVersion(ctx, senderID, sessionKey, sessionGeneration, plannedImage.ImageID, imageHighwater[plannedImage.ImageID])
						}
						if execErr == nil {
							imageHighwater[plannedImage.ImageID] = plannedImage.Version
						}
					}
				}
				if execErr == nil {
					result, execErr = a.executeTool(requestctx.WithMetadata(ctx, toolMeta), request.Principal, toolName, tc.Function.Arguments, toolExposure, mcpView)
				}
				if execErr == nil && len(result.Images) > 0 {
					if !isImageInputTool(toolName) || len(result.Images) != 1 || len(result.Attachments) != 0 || result.Outcome != governance.OutcomeProductive {
						execErr = errBadModelImages
					}
				}
				if execErr == nil && len(result.Attachments) > 0 {
					if gateway == "openai" {
						execErr = errGatewayAttachments
					} else if isGenerated {
						// Generated images are never delivered automatically. The model
						// delivers one by emitting its ATTACHMENT:/absolute/path token, which
						// finalization resolves against the managed cache. Cache the
						// original bytes for that path plus the model preview, and keep
						// logical-version bookkeeping so edits keep working.
						if result.Outcome != governance.OutcomeProductive {
							execErr = errAttachmentsUnproductive
						} else if len(result.Attachments) != 1 {
							execErr = errGenerationCount
						} else if attachmentErr := media.ValidateOutputAttachments(result.Attachments); attachmentErr != nil {
							execErr = fmt.Errorf("tool returned invalid attachments: %w", attachmentErr)
						} else {
							for _, attachment := range result.Attachments {
								normalized, err := media.NormalizeVisionImage(ctx, attachment.Data, attachment.MIMEType, nil)
								if err != nil {
									execErr = fmt.Errorf("normalize generated image: %w", err)
									break
								}
								image := plannedImage
								image.ID, image.MIMEType, image.Data, image.Source = config.NewRequestID(), normalized.Image.MimeType, normalized.Image.Data, "generated"
								image.VersionHighwater = image.Version
								var metadata map[string]json.RawMessage
								if err := json.Unmarshal([]byte(result.Content), &metadata); err != nil || metadata == nil {
									execErr = errGenerationMeta
									break
								}
								if a.imageCache == nil {
									execErr = errImageCacheDown
									break
								}
								image.Path, err = a.imageCache.SaveAsset(ctx, senderID, image.ID, attachment.Data, attachment.MIMEType)
								if err != nil {
									execErr = fmt.Errorf("cache generated image: %w", err)
									break
								}
								preview := normalized.Image
								preview.Source = "generated"
								preview.Geometry = &llm.ImageGeometry{SourceWidth: normalized.OriginalWidth, SourceHeight: normalized.OriginalHeight, Width: normalized.Width, Height: normalized.Height}
								result.Images = []llm.InputImage{preview}
								result.Content = imagegenerate.ResultText(image.Path, preview.Geometry, normalized.DecodedFormat == "gif")
								generatedPreviewCount = min(generatedPreviewCount+1, maxToolResultImages)
								for i := range contextImages {
									if contextImages[i].ID == image.ParentSourceImageID && contextImages[i].ImageID == "" {
										contextImages[i].ImageID = image.ImageID
									}
								}
								if selectedSlot >= 0 {
									generatedImages[selectedSlot] = image
								} else {
									generatedImages = append(generatedImages, image)
								}
								contextImages = append([]requestctx.InputImage{image}, contextImages...)
								if len(contextImages) > 24 {
									// Keep selected generated outputs editable even after many retries.
									for i := len(contextImages) - 1; i >= 0; i-- {
										pinned := false
										for _, selected := range generatedImages {
											if selected.ID == contextImages[i].ID {
												pinned = true
												break
											}
										}
										if !pinned {
											contextImages = append(contextImages[:i], contextImages[i+1:]...)
											break
										}
									}
								}
								ctx = requestctx.WithInputImages(ctx, contextImages)
								reqLog.Debug("agent.images.generated", "normalized generated image for active context", config.F("image_bytes", normalized.NormalizedBytes), config.F("image_count", generatedPreviewCount), config.F("selected_image_count", len(generatedImages)), config.F("catalog_image_count", len(contextImages)))
							}
						}
					} else {
						candidate := append(append([]media.OutputAttachment(nil), outputAttachments...), result.Attachments...)
						if result.Outcome != governance.OutcomeProductive {
							execErr = errAttachmentsUnproductive
						} else if attachmentErr := media.ValidateOutputAttachments(candidate); attachmentErr != nil {
							execErr = fmt.Errorf("tool returned invalid attachments: %w", attachmentErr)
						} else {
							if execErr == nil {
								outputAttachments = candidate
							}
						}
					}
				}
				guardAdvice = toolGovernor.AfterCall(toolName, tc.Function.Arguments, decision.Fingerprint(), result, execErr)
				status, outcome := "ok", string(result.Outcome)
				if result.IsDegraded {
					status = "degraded"
				}
				if execErr != nil {
					status, outcome = "error", "error"
				}
				if errors.Is(execErr, context.Canceled) {
					status, outcome = "ok", "canceled"
				}
				scope := "mcp"
				if a.registry.HasHandler(toolName) {
					scope = "builtin"
				}
				reqLog.Info("tool.completed", "completed tool execution", config.F("tool_name", toolName), config.F("scope", scope),
					config.F("reason_code", result.ReasonCode), config.ErrorField(execErr),
					config.F("duration_ms", time.Since(toolStartedAt).Milliseconds()), config.F("outcome", outcome), config.F("status", status))
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
			} else if !isClientTool {
				toolBlockedCount++
				usage.SetExecution(requestctx.ExecutionSnapshot{ToolExecutionCount: toolExecutionCount, BlockedCount: toolBlockedCount, PersistenceStatus: "unknown", Model: target.Model})
				toolContent = governanceResultText(decision.ReasonCode)
				safeName := toolName
				if !advertised {
					safeName = "unadvertised"
				}
				reqLog.Info("tool.blocked", "blocked tool execution",
					config.F("tool_name", safeName),
					config.F("reason_code", decision.ReasonCode), config.F("status", "rejected"))
			}
			if isClientTool {
				toolContent = "Tool call deferred to caller; not executed server-side."
			} else if decision.Allowed && execErr != nil {
				// Fail gracefully: inject the error so the model can recover.
				if !errors.Is(execErr, context.Canceled) {
					reqLog.Warn("tool.failed", "tool execution failed; model may recover", config.F("tool_name", toolName), config.F("status", "degraded"), config.ErrorField(execErr))
				}
				toolContent = "Error: " + truncate(config.SafeErrorText(execErr), 1000)
			} else if decision.Allowed {
				toolContent = result.Content
				status := "ok"
				if result.IsDegraded {
					status = "degraded"
				}
				reqLog.Debug("agent.tool.success", "tool execution succeeded",
					config.F("iteration", iteration),
					config.F("tool_name", toolName),
					config.F("tool_outcome", result.Outcome),
					config.F("reason_code", result.ReasonCode),
					config.F("is_degraded", result.IsDegraded),
					config.F("duration_ms", time.Since(toolStartedAt).Milliseconds()),
					config.F("status", status),
				)
				// Keep the successful-name projection for MCP continuity and legacy turns.
				toolAnnotations = append(toolAnnotations, toolName)
			}
			// modelContent is transient model-visible text (warns/notices/stubs).
			// toolContent stays the durable full text for history payloads.
			modelContent := toolContent
			if !isClientTool && decision.Allowed {
				failed := execErr != nil
				observeOut = toolGovernor.ObserveCall(toolName, tc.Function.Arguments, toolContent, toolCallID, failed, decision.Fingerprint())
				var warnSuffix string
				if guardAdvice.Warn() {
					warnSuffix = "\n\n" + governance.FormatGuardrailWarning(guardAdvice.Code, guardAdvice.Tool, guardAdvice.Count, guardAdvice.Message)
				}
				if observeOut.Stub != "" {
					modelContent = observeOut.Stub + warnSuffix
				} else {
					modelContent += warnSuffix
				}
				if observeOut.Notice != "" {
					modelContent += "\n\n" + observeOut.Notice
				}
			}
			resultName := toolName
			if decision.Allowed && execErr == nil && result.ResultName != "" {
				resultName = result.ResultName
			}
			resultPayload := toolStreamPayload(resultName, tc.Function.Arguments, toolContent, time.Since(toolStartedAt), execErr != nil || !decision.Allowed)
			if toolName == websearch.Name && resultPayload.WebSearch != nil {
				resultPayload.WebSearch.IsDegraded = result.IsDegraded
			}
			oswaldTimeline = append(oswaldTimeline, OswaldToolEvent{
				Name:       resultPayload.Name,
				Phase:      "result",
				ResultText: resultPayload.ResultText,
				IsError:    resultPayload.IsError,
				DurationMS: resultPayload.DurationMS,
				WebSearch:  resultPayload.WebSearch,
			})
			if streamCallback != nil {
				streamCallback(StreamChunk{
					Type: ChunkToolResult,
					Tool: resultPayload,
				})
			}

			var toolImages []llm.InputImage
			if decision.Allowed && execErr == nil {
				toolImages = result.Images
			}
			messages = append(messages, llm.ChatMessage{
				Role:       "tool",
				ToolName:   resultName,
				ToolCallID: toolCallID,
				Content:    modelContent,
				Images:     toolImages,
			})
			historyPolicy := policy.History.Effective()
			if historyPolicy.Mode != governance.HistoryNone {
				historyBatch.Calls = append(historyBatch.Calls, persistedToolCall(tc, historyPolicy, decision, result, execErr, toolContent, time.Now().UTC()))
			}
			stats := toolGovernor.Stats(toolName)
			loggedToolName := toolName
			if !advertised {
				loggedToolName = "unadvertised"
			}
			reqLog.Debug("agent.tool.governance", "updated request-local tool governance",
				config.F("tool_name", loggedToolName),
				config.F("tool_attempt_count", stats.Attempts),
				config.F("tool_execution_count", stats.Executions),
				config.F("tool_productive_count", stats.Productive),
				config.F("tool_unproductive_count", stats.Unproductive),
				config.F("tool_failure_count", stats.Failures),
				config.F("tool_duplicate_count", stats.Duplicates),
				config.F("tool_blocked_count", stats.Blocked),
				config.F("guardrail_code", guardAdvice.Code),
				config.F("guardrail_count", guardAdvice.Count),
				config.F("guardrail_notice", observeOut.Kind))
			if toolGovernor.HaltDecision() != nil {
				break
			}
		}
		if len(historyBatch.Calls) > 0 {
			toolHistory.Batches = append(toolHistory.Batches, historyBatch)
		}
		messages = boundImageToolResults(messages)
		// Steers appended here ride the tools-disabled final answer when the
		// budget is spent; otherwise the next iteration drains them.
		drainSteers()
		if reason := toolGovernor.GlobalStopReason(); reason != "" {
			toolGovernanceStopReason = reason
			reqLog.Debug("agent.tool_budget.exhausted", "tool governance budget exhausted",
				config.F("reason_code", reason),
				config.F("tool_execution_count", toolGovernor.TotalExecutions()),
				config.F("tool_iteration_count", toolGovernor.ToolIterations()),
				config.F("status", "degraded"))
			break
		}
	}

	if toolGovernanceStopReason != "" {
		accumulatedContent.Reset()
		iterationThinking.Reset()
		// The model cannot see the removed tool catalog, so say plainly
		// why no further calls are available and a final answer is due:
		// the safety valve for count exhaustion, the stuck notice for
		// progress-signal halts.
		stopNotice := toolBudgetExhaustedNotice
		if isProgressHaltReason(toolGovernanceStopReason) {
			stopNotice = toolStuckNotice
		} else if toolGovernanceStopReason == iterationBudgetStopReason {
			stopNotice = iterationBudgetExhaustedNotice
		}
		messages = append(messages, llm.ChatMessage{Role: "user", Content: stopNotice})
		finalReq := req
		finalReq.Tools = nil
		finalReq.Messages = messages
		if request.Stateless && tokenbudget.EstimateRequest(finalReq.Messages, nil) > inputLimit {
			return &Response{Kind: "over_budget", Model: target.Model}, nil
		}

		modelIterations++
		resp, err, imageRetriesExhausted := a.chatWithImageRetries(ctx, target.Client, finalReq, chatCallback, reqLog)
		if err == nil && len(generatedImages) == 0 && emptyTotal < maxEmptyRetriesPerTurn && ctx.Err() == nil {
			visibleFinal := accumulatedContent.String()
			if visibleFinal == "" && resp != nil {
				visibleFinal = resp.Message.Content
			}
			if strings.TrimSpace(visibleFinal) == "" {
				// The tools-disabled completion blanked the same way the
				// in-loop retry covers: nudge once with tools still off and
				// ask the model to answer from the gathered results.
				emptyConsecutive++
				emptyTotal++
				messages = append(messages, llm.ChatMessage{Role: "user", Content: emptyResponseRetryPrompt})
				finalReq.Messages = messages
				accumulatedContent.Reset()
				iterationThinking.Reset()
				reqLog.Warn("agent.response.empty_retry", "tools-disabled completion was empty; retrying",
					config.F("thinking_chars", len(resp.Message.Thinking)),
					config.F("retry_attempt", emptyTotal),
					config.F("status", "retry"),
				)
				modelIterations++
				resp, err, imageRetriesExhausted = a.chatWithImageRetries(ctx, target.Client, finalReq, chatCallback, reqLog)
			}
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return nil, err
				}
				if llm.IsContextLengthExceededError(err) {
					useFallback(contextCompactionFallback)
					goto finalize
				} else if len(generatedImages) > 0 {
					useFallback(generatedImagePartialResponse)
					goto finalize
				} else if imageRetriesExhausted {
					imageSizeFallbackUsed = true
					resp = &llm.ChatResponse{Model: target.Model, Message: llm.ChatMessage{Role: "assistant", Content: imageSizeFallback}}
					if streamCallback != nil {
						streamCallback(StreamChunk{Type: ChunkContent, Text: imageSizeFallback})
					}
				} else {
					errorText := config.SafeErrorText(fmt.Errorf("model failed: %w", err))
					if !request.Stateless && a.userMemory != nil && sessionGeneration > 0 {
						providerErrorText = errorText
						useFallback(providerErrorMarkerPrefix + errorText)
						goto finalize
					}
					return &Response{Model: target.Model, Response: errorText, Error: errorText}, nil
				}
			}
		}

		lastResp = resp
		captureIterationThinking(resp)
		reqLog.Debug("agent.loop.complete", "completed agent loop after disabling tools",
			config.F("iteration_count", modelIterations),
			config.F("reason_code", toolGovernanceStopReason),
			config.F("status", "degraded"),
		)
	}

finalize:
	// Extract the final response content. The LLM client already handles
	// thinking-to-content promotion for non-streaming calls.
	// When progress is displayed, content is tracked separately via the callback.
	// A length-truncated prefix is prepended so the resumed answer is whole.
	finalContent := accumulatedContent.String()
	if lastResp != nil && strings.TrimSpace(lastResp.Message.Phase) != "" {
		finalContent = lastResp.Message.Content
	} else if finalContent == "" && lastResp != nil {
		finalContent = lastResp.Message.Content
	}
	if lengthPrefix.Len() > 0 {
		prefix := lengthPrefix.String()
		// A failed continuation leaves lastResp holding the same partial
		// already saved in the prefix; do not duplicate it.
		if finalContent == "" {
			finalContent = prefix
		} else if finalContent != prefix {
			finalContent = prefix + finalContent
		}
	}

	finalThinking := iterationThinking.String()
	if lengthPrefixThinking.Len() > 0 && !strings.Contains(finalThinking, lengthPrefixThinking.String()) {
		finalThinking = lengthPrefixThinking.String() + finalThinking
	}
	finalDoneReason := ""
	if lastResp != nil {
		finalDoneReason = llm.NormalizeFinishReason(lastResp.DoneReason)
	}
	if strings.TrimSpace(finalContent) == "" {
		// The in-loop empty retries already gave the model two more turns
		// with tools intact. If it is still empty here, fall back without
		// another model call.
		if len(generatedImages) > 0 {
			useFallback(generatedImagePartialResponse)
			finalContent = generatedImagePartialResponse
		} else {
			finalContent = emptyResponseFallback
			if streamCallback != nil {
				streamCallback(StreamChunk{Type: ChunkContent, Text: finalContent})
			}
			reqLog.Warn("agent.response.empty_fallback", "using generic fallback after empty model response",
				config.F("status", "degraded"),
			)
		}
	}
	// ATTACHMENT:/absolute/path tokens in final model text
	// are delivery directives: resolve them against the sender's managed
	// caches and workspace files, attach what resolves, and strip them from the
	// visible response. Resolved directives stay in the persisted assistant
	// transcript so later turns see successful attachment examples; unresolved
	// tokens are stripped from history too. History replay never re-resolves
	// tokens, and generated images have no automatic delivery; they attach only
	// through ATTACHMENT tokens in a new final response.
	persistedContent := finalContent
	if hasAttachmentToken(finalContent) {
		rawFinalContent := finalContent
		stripped, newAttachments := a.resolveResponseAttachments(ctx, reqLog, gateway, senderID, finalContent, outputAttachments)
		finalContent = stripped
		outputAttachments = append(outputAttachments, newAttachments...)
		if len(newAttachments) > 0 {
			persistedContent = rawFinalContent
		} else {
			persistedContent = finalContent
		}
		if strings.TrimSpace(finalContent) == "" && len(newAttachments) == 0 {
			finalContent = emptyResponseFallback
			persistedContent = finalContent
			if streamCallback != nil {
				streamCallback(StreamChunk{Type: ChunkContent, Text: finalContent})
			}
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if lastResp != nil {
		messages = append(messages, lastResp.Message)
	}
	for i := range generatedImages {
		generatedImages[i].VersionHighwater = imageHighwater[generatedImages[i].ImageID]
	}
	// Stored generated images stay in first-logical-production order. Storage ordinals instead
	// encode successful generation recency so the next default is the newest asset.
	imagesForStorage := make([]requestctx.InputImage, 0, len(generatedImages))
	for i := len(contextImages) - 1; i >= 0; i-- {
		for _, selected := range generatedImages {
			if selected.ID == contextImages[i].ID {
				imagesForStorage = append(imagesForStorage, selected)
				break
			}
		}
	}
	if len(generatedImages) > 0 && (a.userMemory == nil || sessionGeneration <= 0) {
		persistenceStatus = "failed"
		return nil, errPersistImages
	}
	// Session-row attributes are resolved before persistence. The system
	// prompt ledger stores the exact rendered system message alongside its
	// hex SHA-256, matching operator data.
	sessionModel := strings.TrimSpace(target.Model)
	if lastResp != nil && strings.TrimSpace(lastResp.Model) != "" {
		sessionModel = strings.TrimSpace(lastResp.Model)
	}
	modelConfig, _ := json.Marshal(map[string]any{"gateway_runtime": map[string]any{"provider": strings.TrimSpace(target.Provider), "base_url": strings.TrimSpace(target.BillingBaseURL), "api_mode": transportOrFallback(target.Transport)}})
	systemPromptText := ""
	if len(promptContext.Messages) > 0 && promptContext.Messages[0].Role == "system" {
		systemPromptText = promptContext.Messages[0].Content
	}
	systemPromptHash := ""
	if systemPromptText != "" {
		sum := sha256.Sum256([]byte(systemPromptText))
		systemPromptHash = hex.EncodeToString(sum[:])
	}
	chatType := "group"
	if request.IsDirect {
		chatType = "dm"
	}
	// The response kind doubles as the session activity description. It is
	// computed before persistence because it only reads settled loop outputs.
	responseKind := "answer"
	if toolGovernanceStopReason != "" {
		responseKind = "tool_limit"
	}
	if temporaryParserFallback {
		responseKind = "parser_fallback"
	}
	if imageSizeFallbackUsed {
		responseKind = "image_fallback"
	}
	if finalContent == contextCompactionFallback {
		responseKind = "context_fallback"
	}
	if finalContent == emptyResponseFallback && !temporaryParserFallback {
		responseKind = "empty_fallback"
	}
	if finalContent == generatedImagePartialResponse {
		responseKind = "image_partial"
	}
	if providerErrorText != "" {
		responseKind = "provider_error"
	}
	// Attachments-only turns (ATTACHMENT tokens stripped all visible text) still
	// persist so delivery gating and history stay consistent.
	if (finalContent != "" || len(outputAttachments) > 0) && a.userMemory != nil && sessionGeneration > 0 && !request.Stateless {
		persistenceStatus = "failed"
		storedReplay := memory.SessionTurn{UserText: userMemoryContent, AssistantText: persistedContent, ToolNames: uniqueToolNames(toolAnnotations), ToolHistory: toolHistory}
		completedPressure := tokenbudget.EstimateCompletedRequest(promptContext.EstimatedBefore, storedReplay.UserText, memory.SessionTurnMessages(storedReplay))
		finishReason := llm.FinishStop
		completionTokens := 0
		agentStopReason := ""
		if providerErrorText != "" {
			finishReason = "error"
		}
		if lastResp != nil {
			if normalized := llm.NormalizeFinishReason(lastResp.DoneReason); normalized != "" {
				finishReason = normalized
			}
			completionTokens = lastResp.CompletionTokens
		}
		if strings.TrimSpace(toolGovernanceStopReason) != "" {
			agentStopReason = strings.TrimSpace(toolGovernanceStopReason)
		}
		var err error
		storedTurn, err = a.userMemory.AppendPendingSessionTurn(ctx, memory.SessionTurnWrite{SessionID: sessionKey, UserID: senderID, Generation: sessionGeneration, UserText: userMemoryContent, AssistantText: persistedContent, GroupGateway: meta.GroupGateway, GroupChatID: meta.GroupChatID, PublicUserText: meta.PublicUserText, ToolNames: toolAnnotations, History: toolHistory, Images: imagesForStorage, TTL: sessionTurnTTL, AssistantFinishReason: finishReason, AssistantAgentStopReason: agentStopReason, AssistantReasoning: finalThinking, AssistantTokenCount: completionTokens, UserPlatformMessageID: request.PlatformMessageID, Model: sessionModel, BillingProvider: strings.TrimSpace(target.Provider), BillingBaseURL: strings.TrimSpace(target.BillingBaseURL), ModelConfig: string(modelConfig), ChatID: strings.TrimSpace(request.ChatID), ChatType: chatType, ChatDisplayName: strings.TrimSpace(request.ChatDisplayName), Platform: strings.TrimSpace(gateway), TransportProfile: strings.TrimSpace(request.TransportProfile), PlatformUserID: strings.TrimSpace(request.Principal.ExternalID), PlatformDisplayName: strings.TrimSpace(displayName), SystemPromptHash: systemPromptHash, SystemPromptText: systemPromptText, ActivityDescription: responseKind, Pressure: memory.SessionPromptPressure{Tokens: completedPressure, Limit: promptContext.InputLimit, Version: promptPressureVersion(target.Model, promptContext.InputLimit)}})
		if err != nil {
			reqLog.Warn("agent.session_memory.write_failed", "failed to append session memory after turn", config.F("status", "degraded"), config.ErrorField(err))
			if len(generatedImages) > 0 {
				return nil, fmt.Errorf("persist generated images: %w", err)
			}
		}
		if storedTurn.SkippedImages > 0 {
			reqLog.Warn("agent.images.persist_skipped", "skipped image references during turn persistence", config.F("skipped_image_count", storedTurn.SkippedImages), config.F("status", "degraded"))
		}
		if len(generatedImages) > 0 && storedTurn.ID == 0 {
			return nil, errPersistStored
		}
		if storedTurn.ID > 0 {
			persistenceStatus = "pending"
			if len(generatedImages) > 0 && storedTurn.SkippedImages < len(imagesForStorage) {
				storedImageCount := len(imagesForStorage) - storedTurn.SkippedImages
				reqLog.Debug("agent.images.stored", "stored pending session images", config.F("image_count", storedImageCount))
			}
		}
	}

	responseStatus := "ok"
	if temporaryParserFallback || imageSizeFallbackUsed || toolGovernanceStopReason != "" || finalContent == contextCompactionFallback || finalContent == generatedImagePartialResponse || providerErrorText != "" || finalDoneReason == llm.FinishLength || finalDoneReason == llm.FinishContentFilter {
		responseStatus = "degraded"
	}
	reqLog.Debug("agent.response.detail", "completed agent response",
		config.F("iteration_count", modelIterations),
		config.F("response_chars", len(finalContent)),
		config.F("thinking_chars", len(finalThinking)),
		config.F("tool_call_count", toolExecutionCount),
		config.F("finish_reason", finalDoneReason),
		config.F("duration_ms", time.Since(startedAt).Milliseconds()),
		config.F("status", responseStatus),
	)
	final := &Response{
		Kind:              responseKind,
		Model:             target.Model,
		Response:          finalContent,
		Error:             providerErrorText,
		Thinking:          finalThinking,
		OswaldTools:       oswaldTimeline,
		Metrics:           mapMetrics(lastResp),
		Attachments:       outputAttachments,
		SourceTurnID:      storedTurn.ID,
		SessionGeneration: storedTurn.Generation,
		ServiceTier:       request.ServiceTier,
		Truncated:         toolGovernanceStopReason == iterationBudgetStopReason || finalDoneReason == llm.FinishLength,
	}
	if lastResp != nil {
		switch llm.NormalizeFinishReason(lastResp.DoneReason) {
		case llm.FinishLength, llm.FinishContentFilter:
			final.FinishReason = llm.NormalizeFinishReason(lastResp.DoneReason)
		}
	}
	final.setObservedUsage(usage.Snapshot())
	return final, nil
}

func transportOrFallback(transport string) string {
	if strings.TrimSpace(transport) == "" {
		return string(config.TransportChatCompletions)
	}
	return transport
}

func validateToolCallArguments(tc llm.ToolCall) error {
	raw := strings.TrimSpace(tc.Function.RawArguments)
	if raw == "" {
		return nil
	}
	if !json.Valid([]byte(raw)) {
		return fmt.Errorf("invalid tool arguments: the input is not valid JSON. Received: %s", truncate(raw, 500))
	}
	return nil
}
