// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/providers/tools"
)

const defaultMaxTokens = 32768
const submitResponseToolName = "submit_response"

// Non-image MIME type Anthropic accepts as a native document block, besides plain text.
// See: https://docs.claude.com/en/docs/build-with-claude/citations
const anthropicPDFDocumentMimeType = "application/pdf"

// NewAnthropic creates a new Anthropic provider instance with the given configuration.
func NewAnthropic(cfg config.AnthropicClientConfig, availableTools []config.ToolConfig) *Anthropic {
	opts := []anthropicoption.RequestOption{
		anthropicoption.WithAPIKey(cfg.APIKey),
		anthropicoption.WithMaxRetries(0), // MindTrial owns the retry policy.
	}
	if cfg.RequestTimeout != nil {
		opts = append(opts, anthropicoption.WithRequestTimeout(*cfg.RequestTimeout))
	}
	return &Anthropic{
		client:         anthropic.NewClient(opts...),
		availableTools: availableTools,
	}
}

// Anthropic implements the Provider interface for Anthropic generative models.
type Anthropic struct {
	client         anthropic.Client
	availableTools []config.ToolConfig
}

func (o Anthropic) Name() string {
	return config.ANTHROPIC
}

func (o *Anthropic) Run(ctx context.Context, logger logging.Logger, cfg config.RunConfig, task config.Task, environment ExecutionEnvironment) (result Result, err error) {
	request := anthropic.MessageNewParams{
		MaxTokens: defaultMaxTokens,
		Model:     anthropic.Model(cfg.Model),
	}

	// Setup tools if any.
	var executor *tools.DockerToolExecutor
	var lastCacheableLocalToolIndex = -1
	toolSelector := task.GetResolvedToolSelector()
	if enabledTools, hasTools := toolSelector.GetEnabledToolsByName(); hasTools {
		var err error
		executor, err = tools.NewToolExecutor(ctx, environment)
		if err != nil {
			return result, fmt.Errorf("%w: %w", ErrToolSetup, err)
		}
		defer executor.Close()
		for toolName, toolSelection := range enabledTools {
			// Find the tool config from available tools.
			toolCfg, found := findToolByName(o.availableTools, toolName)
			if !found {
				return result, fmt.Errorf("%w: %s", ErrToolNotFound, toolName)
			}
			tool := tools.NewDockerTool(toolCfg, toolSelection.MaxCalls, toolSelection.Timeout, toolSelection.MaxMemoryMB, toolSelection.CpuPercent)
			executor.RegisterTool(tool)
			toolInputSchema, err := MapToJSONSchema(toolCfg.Parameters)
			if err != nil {
				return result, fmt.Errorf("%w: %v", ErrToolSetup, err)
			}
			request.Tools = append(request.Tools, anthropic.ToolUnionParam{
				OfTool: &anthropic.ToolParam{
					Name:        toolCfg.Name,
					Description: anthropic.String(toolCfg.Description),
					InputSchema: anthropic.ToolInputSchemaParam{
						Properties: toolInputSchema.Properties,
						Required:   toolInputSchema.Required,
					},
				},
			})
			lastCacheableLocalToolIndex = len(request.Tools) - 1
		}
		// If user tools are present, allow auto tool choice.
		request.ToolChoice = anthropic.ToolChoiceUnionParam{
			OfAuto: &anthropic.ToolChoiceAutoParam{},
		}
	}

	if cfg.DisableStructuredOutput {
		request.System = append(request.System, anthropic.TextBlockParam{
			Text: result.recordPrompt(DefaultUnstructuredResponseInstruction()),
		})
	}

	if answerFormatInstruction := DefaultAnswerFormatInstruction(task); answerFormatInstruction != "" {
		request.System = append(request.System, anthropic.TextBlockParam{
			Text: result.recordPrompt(answerFormatInstruction),
		})
	}
	var useStreaming bool
	var useLegacyStructuredOutput bool
	var useNativeStructuredOutput bool
	var promptCacheTTL *string
	if cfg.ModelParams != nil {
		if modelParams, ok := cfg.ModelParams.(config.AnthropicModelParams); ok {
			if modelParams.MaxTokens != nil {
				request.MaxTokens = *modelParams.MaxTokens
			}
			if modelParams.ThinkingDisplay != nil {
				if modelParams.Effort == nil && modelParams.ThinkingBudgetTokens == nil {
					return result, fmt.Errorf("%w: %s: thinking-display requires effort or thinking-budget-tokens", ErrInvalidModelParams, cfg.Name)
				}
				if modelParams.Thinking != nil {
					return result, fmt.Errorf("%w: %s: thinking-display cannot be set when thinking is %s", ErrInvalidModelParams, cfg.Name, *modelParams.Thinking)
				}
			}
			if modelParams.Effort != nil || modelParams.ThinkingBudgetTokens != nil {
				if modelParams.Effort != nil {
					// Adaptive thinking: Claude dynamically allocates reasoning depth.
					request.Thinking = anthropic.ThinkingConfigParamUnion{
						OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{},
					}
					request.OutputConfig.Effort = anthropic.OutputConfigEffort(*modelParams.Effort)
				} else {
					// Fixed budget: allocates a set number of tokens for reasoning.
					request.Thinking = anthropic.ThinkingConfigParamOfEnabled(*modelParams.ThinkingBudgetTokens)
				}
			}
			if modelParams.Thinking != nil { // explicit thinking mode overrides Effort and ThinkingBudgetTokens defaults
				switch *modelParams.Thinking { //nolint:gocritic
				case "disabled":
					if modelParams.ThinkingBudgetTokens != nil {
						return result, fmt.Errorf("%w: %s: thinking-budget-tokens must not be set when thinking is disabled", ErrInvalidModelParams, cfg.Name)
					}
					disabled := anthropic.NewThinkingConfigDisabledParam()
					request.Thinking = anthropic.ThinkingConfigParamUnion{
						OfDisabled: &disabled,
					}
					// Disabled thinking is compatible with some OutputConfig.Effort levels, hence we keep the field if set.
				case "between_tools":
					if modelParams.ThinkingBudgetTokens != nil {
						return result, fmt.Errorf("%w: %s: thinking-budget-tokens must not be set when thinking is between_tools", ErrInvalidModelParams, cfg.Name)
					}
					betweenTools := anthropic.NewThinkingConfigBetweenToolsParam()
					request.Thinking = anthropic.ThinkingConfigParamUnion{
						OfBetweenTools: &betweenTools,
					}
				}
			}
			if modelParams.ThinkingDisplay != nil {
				switch {
				case request.Thinking.OfAdaptive != nil:
					request.Thinking.OfAdaptive.Display = anthropic.ThinkingConfigAdaptiveDisplay(*modelParams.ThinkingDisplay)
				case request.Thinking.OfEnabled != nil:
					request.Thinking.OfEnabled.Display = anthropic.ThinkingConfigEnabledDisplay(*modelParams.ThinkingDisplay)
				default:
					return result, fmt.Errorf("%w: %s: thinking-display is incompatible with the selected thinking mode", ErrInvalidModelParams, cfg.Name)
				}
			}
			if modelParams.Temperature != nil {
				request.Temperature = anthropic.Float(*modelParams.Temperature)
			}
			if modelParams.TopP != nil {
				request.TopP = anthropic.Float(*modelParams.TopP)
			}
			if modelParams.TopK != nil {
				request.TopK = anthropic.Int(*modelParams.TopK)
			}
			useStreaming = modelParams.Stream
			useLegacyStructuredOutput = modelParams.LegacyStructuredOutput && !cfg.DisableStructuredOutput
			promptCacheTTL = modelParams.PromptCacheTTL
		} else {
			return result, fmt.Errorf("%w: %s", ErrInvalidModelParams, cfg.Name)
		}
	}

	// Configure structured output mode.
	if !cfg.DisableStructuredOutput {
		if useLegacyStructuredOutput {
			// Validate that no user tool conflicts with the internal response tool name.
			if slices.ContainsFunc(request.Tools, func(t anthropic.ToolUnionParam) bool {
				return t.OfTool != nil && t.OfTool.Name == submitResponseToolName
			}) {
				return result, fmt.Errorf("%w: tool name %q is reserved for legacy structured output", ErrToolSetup, submitResponseToolName)
			}
			// Tool-based structured output: register a submit_response tool with the
			// result schema as its input schema. This works around models that have difficulty
			// producing valid responses with native JSON schema output when extended thinking
			// is enabled.
			responseSchema, err := ResultJSONSchema(task.ResponseResultFormat)
			if err != nil {
				return result, err
			}
			request.Tools = append(request.Tools, anthropic.ToolUnionParam{
				OfTool: &anthropic.ToolParam{
					Name:        submitResponseToolName,
					Description: anthropic.String("Submit your final response to the task. Call this tool exactly once when you have determined your answer. Do not call it for any other purpose."),
					InputSchema: anthropic.ToolInputSchemaParam{
						Properties: responseSchema.Properties,
						Required:   responseSchema.Required,
					},
				},
			})
			request.System = append(request.System, anthropic.TextBlockParam{
				Text: result.recordPrompt("Always use the " + submitResponseToolName + " tool to submit your final response. Do not write the response as plain text."),
			})
			// Ensure auto tool choice is set for the response tool.
			request.ToolChoice = anthropic.ToolChoiceUnionParam{
				OfAuto: &anthropic.ToolChoiceAutoParam{},
			}
		} else {
			// Native structured output via output_config.format constrained decoding.
			responseSchema, err := ResultJSONSchemaRaw(task.ResponseResultFormat)
			if err != nil {
				return result, err
			}
			request.OutputConfig.Format = anthropic.JSONOutputFormatParam{
				Schema: responseSchema,
			}
			useNativeStructuredOutput = true
		}
	}

	promptParts, err := o.createPromptMessageParts(ctx, task.Prompt, task.Files, &result)
	if errors.Is(err, ErrFeatureNotSupported) {
		return result, err
	} else if err != nil {
		return result, fmt.Errorf("%w: %w", ErrCreatePromptRequest, err)
	}
	request.Messages = []anthropic.MessageParam{
		anthropic.NewUserMessage(promptParts...),
	}

	o.configurePromptCaching(&request, lastCacheableLocalToolIndex, promptCacheTTL)

	// Conversation loop to handle tool calls.
	var turn int
	for {
		turn++
		if err := AssertTurnsAvailable(ctx, logger, task, turn); err != nil {
			return result, err
		}

		resp, err := timed(func() (*anthropic.Message, error) {
			response, err := o.handleRequest(ctx, request, useStreaming)
			if err != nil {
				if retryable, delay := o.isTransientResponse(err); retryable {
					return response, WrapErrRetryableAfter(err, delay)
				}
			}
			return response, err
		}, &result.duration)
		result.recordToolUsage(executor.GetUsageStats())
		result.recordToolCalls(executor.GetCallSummaries())
		if err != nil {
			if useStreaming && resp != nil {
				if usage := o.interruptedStreamUsage(resp); usage != nil {
					o.recordUsage(usage, true, &result.usage)
					logger.Message(ctx, logging.LevelDebug, "stream usage turn=%d interrupted=true stop_reason=%q", turn, resp.StopReason)
				}
				// A disconnect after a refusal or output limit must not restart the task.
				if resp.StopReason == anthropic.StopReasonRefusal || resp.StopReason == anthropic.StopReasonMaxTokens {
					return result, o.noActionableContent(resp)
				}
			}
			return result, WrapErrGenerateResponse(err)
		} else if resp == nil {
			return result, nil // return current result state
		}

		o.recordUsage(&resp.Usage, false, &result.usage)
		isTerminal := o.isTerminalStopReason(resp.StopReason)
		logFinishReason(ctx, logger, string(resp.StopReason), isTerminal)

		if resp.StopReason == anthropic.StopReasonRefusal {
			return result, o.noActionableContent(resp)
		}
		logReasoningSummaries(ctx, logger, turn, o.thinkingSummaries(resp))
		if resp.StopReason == "schema_enforcement_failed" {
			// Discard the response and retry a limited number of times.
			// https://platform.claude.com/docs/en/models/opus-5-6/migration-guide#structured-outputs-have-a-new-stop-reason-for-rare-schema-mismatches
			return result, WrapErrRetryable(o.structuredOutputFailure(resp))
		}
		if !cfg.DisableStructuredOutput && isTerminal && resp.StopReason != anthropic.StopReasonEndTurn {
			return result, o.structuredOutputFailure(resp)
		}
		if !isTerminal {
			request.Messages = append(request.Messages, sanitizeAssistantMessage(resp.ToParam()))
		}

		// Collect tool results from this turn. When user tools are invoked, all tool results
		// are gathered and sent together in a single user message to maintain valid
		// conversation structure (assistant message followed by user message with tool results).
		var toolResults []anthropic.ContentBlockParamUnion
		var terminalTextBuilder strings.Builder

		for _, block := range resp.Content {
			switch block := block.AsAny().(type) {
			case anthropic.TextBlock:
				if isTerminal {
					if useNativeStructuredOutput {
						// Earlier text blocks can contain unfinished JSON.
						// https://platform.claude.com/docs/en/claude_api_primer#json-output
						terminalTextBuilder.Reset()
					}
					terminalTextBuilder.WriteString(block.Text)
				} else {
					// For non-terminal turns, text blocks are preambles before additional
					// assistant output/tool requests in subsequent turns.
					logSkippedPreambleText(ctx, logger, string(resp.StopReason), block.Text)
				}

			case anthropic.ToolUseBlock:
				if resp.StopReason != anthropic.StopReasonToolUse {
					continue
				}
				// Intercept the response tool in legacy structured output mode.
				if useLegacyStructuredOutput && block.Name == submitResponseToolName {
					if err := json.Unmarshal([]byte(block.Input), &result); err != nil {
						return result, NewErrUnmarshalResponse(err, []byte(block.Input), []byte(resp.StopReason))
					}
					return result, nil
				}
				data, err := taskFilesToDataMap(ctx, task.Files)
				if err != nil {
					return result, fmt.Errorf("%w: %w", ErrToolSetup, err)
				}
				toolResult, err := executor.ExecuteTool(ctx, logger, block.Name, json.RawMessage(block.Input), data, &tools.ToolCallContext{CallID: block.ID, ConversationTurn: turn})
				if runtimeErr := taskRuntimeToolError(err); runtimeErr != nil {
					return result, runtimeErr
				}
				isError := err != nil
				content := string(toolResult)
				if isError {
					content = formatToolExecutionError(err)
				}
				toolResults = append(toolResults, anthropic.NewToolResultBlock(block.ID, content, isError))

			default:
				logger.Message(ctx, logging.LevelTrace, "unhandled content block type: %T", block)
			}
		}

		if isTerminal {
			if textContent := terminalTextBuilder.String(); textContent != "" {
				if cfg.DisableStructuredOutput {
					err = UnmarshalUnstructuredResponse(ctx, logger, []byte(textContent), &result)
				} else {
					// Both native output and the legacy end_turn text fallback expect JSON.
					err = json.Unmarshal([]byte(textContent), &result)
				}
				if err != nil {
					return result, NewErrUnmarshalResponse(err, []byte(textContent), []byte(resp.StopReason))
				}
				return result, nil
			}

			return result, o.noActionableContent(resp)
		}

		// If tool results were collected, send them in a single user message.
		if len(toolResults) > 0 {
			request.Messages = append(request.Messages, anthropic.NewUserMessage(toolResults...))
		}
	} // move to the next conversation turn
}

// noActionableContent returns the error for a terminal response without usable content.
func (o *Anthropic) noActionableContent(resp *anthropic.Message) error {
	var stopDetails any
	// A stream delivers stop details in message_delta, which leaves JSON.StopDetails unset.
	if resp.StopDetails.RawJSON() != "" {
		stopDetails = resp.StopDetails
	}
	return NewErrNoActionableContent([]byte(resp.StopReason), stopDetails)
}

// structuredOutputFailure returns the error for a structured output response that must
// be discarded. Its text is reported as a response parsing failure so it is preserved.
func (o *Anthropic) structuredOutputFailure(resp *anthropic.Message) error {
	var texts []string
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.TextBlock); ok && text.Text != "" {
			texts = append(texts, text.Text)
		}
	}
	if len(texts) > 0 {
		return NewErrUnmarshalResponse(ErrUnusableStructuredOutput, []byte(strings.Join(texts, "\n")), []byte(resp.StopReason))
	}
	return o.noActionableContent(resp)
}

// interruptedStreamUsage returns the usage counters reported before a stream was interrupted.
// Accumulate merges deltas into Message.RawJSON(), but Usage.JSON can still
// reflect message_start. Decode the merged counters to preserve explicit zeros.
func (o *Anthropic) interruptedStreamUsage(resp *anthropic.Message) *anthropic.Usage {
	var partial struct {
		Usage *anthropic.Usage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(resp.RawJSON()), &partial); err != nil {
		return nil
	}
	return partial.Usage
}

// recordUsage records the token usage of a single turn. On an interrupted stream,
// counters that were not reported are recorded as unknown rather than zero.
func (o *Anthropic) recordUsage(usage *anthropic.Usage, interrupted bool, out *Usage) {
	count := func(value int64, present bool) *int64 {
		if interrupted && !present {
			return nil
		}
		return &value
	}
	var thinking *int64
	if usage.OutputTokensDetails.JSON.ThinkingTokens.Valid() {
		thinking = &usage.OutputTokensDetails.ThinkingTokens
	}
	recordUsage(InputTokenAccountingCacheTokensSeparate, OutputTokenAccountingReasoningTokensIncluded,
		count(usage.InputTokens, usage.JSON.InputTokens.Valid()), count(usage.OutputTokens, usage.JSON.OutputTokens.Valid()), thinking,
		count(usage.CacheCreationInputTokens, usage.JSON.CacheCreationInputTokens.Valid()),
		count(usage.CacheReadInputTokens, usage.JSON.CacheReadInputTokens.Valid()), out)
}

// thinkingSummaries returns the text of the thinking blocks in the response.
func (o *Anthropic) thinkingSummaries(resp *anthropic.Message) []string {
	var summaries []string
	for _, block := range resp.Content {
		if thinking, ok := block.AsAny().(anthropic.ThinkingBlock); ok {
			summaries = append(summaries, thinking.Thinking)
		}
	}
	return summaries
}

// sanitizeAssistantMessage removes empty text blocks from a MessageParam.
// This works around a known SDK bug where resp.ToParam() preserves empty text
// blocks that the API rejects with 400 "text content blocks must be non-empty"
// on subsequent requests.
// See: https://github.com/anthropics/anthropic-sdk-go/issues/242
func sanitizeAssistantMessage(msg anthropic.MessageParam) anthropic.MessageParam {
	filtered := msg.Content[:0]
	for _, block := range msg.Content {
		if block.OfText != nil && block.OfText.Text == "" {
			continue
		}
		filtered = append(filtered, block)
	}
	msg.Content = filtered
	return msg
}

func (o *Anthropic) isTerminalStopReason(stopReason anthropic.StopReason) bool {
	var undefined anthropic.StopReason
	return !slices.Contains([]anthropic.StopReason{
		undefined,
		anthropic.StopReasonToolUse,
		anthropic.StopReasonPauseTurn,
	}, stopReason)
}

// handleRequest dispatches the request to the appropriate handler based on streaming mode.
func (o *Anthropic) handleRequest(ctx context.Context, request anthropic.MessageNewParams, stream bool) (*anthropic.Message, error) {
	if stream {
		return o.handleStreamingRequest(ctx, request)
	}
	return o.client.Messages.New(ctx, request)
}

// handleStreamingRequest executes a streaming message request, buffering all events
// into a single [anthropic.Message] via the SDK's Accumulate method.
// Streaming is recommended for requests with large MaxTokens values, especially
// when extended thinking is enabled, to prevent HTTP timeouts on long-running requests.
func (o *Anthropic) handleStreamingRequest(ctx context.Context, request anthropic.MessageNewParams) (*anthropic.Message, error) {
	stream := o.client.Messages.NewStreaming(ctx, request)
	defer stream.Close()

	var message anthropic.Message
	for stream.Next() {
		event := stream.Current()
		if err := message.Accumulate(event); err != nil {
			return &message, fmt.Errorf("%w: %w", ErrStreamResponse, err)
		}
		if event.Type == "message_stop" {
			if message.StopReason == "" {
				return &message, fmt.Errorf("%w: missing stop_reason", ErrStreamResponse)
			}
			return &message, nil
		}
	}
	if err := stream.Err(); err != nil {
		return &message, err
	}
	return &message, fmt.Errorf("%w: missing message_stop", ErrStreamResponse)
}

// isTransientResponse reports whether to retry and the server's minimum delay.
// SDK retries are disabled, so we apply the SDK's status rule here.
// See: https://platform.claude.com/docs/en/api/errors#retries
func (o *Anthropic) isTransientResponse(err error) (bool, time.Duration) {
	apiErr, ok := errors.AsType[*anthropic.Error](err)
	if !ok {
		return errors.Is(err, ErrStreamResponse), 0
	}
	// Once a stream starts, Anthropic reports overload as an error event under HTTP 200.
	streamOverload := apiErr.StatusCode == http.StatusOK && apiErr.Type() == anthropic.ErrorTypeOverloadedError
	retryable := streamOverload || apiErr.StatusCode >= http.StatusInternalServerError || slices.Contains([]int{
		http.StatusRequestTimeout,
		http.StatusConflict,
		http.StatusTooManyRequests,
	}, apiErr.StatusCode)
	if !retryable || apiErr.Response == nil {
		return retryable, 0
	}
	headers := apiErr.Response.Header
	if headers.Get("x-should-retry") == "false" {
		return false, 0
	}
	return true, parseRetryAfter(headers)
}

// parseRetryAfter accepts the SDK's millisecond hint and both HTTP Retry-After formats.
func parseRetryAfter(headers http.Header) time.Duration {
	if ms, err := strconv.ParseFloat(headers.Get("Retry-After-Ms"), 64); err == nil && ms > 0 {
		return time.Duration(ms * float64(time.Millisecond))
	}
	value := headers.Get("Retry-After")
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		return time.Duration(seconds * float64(time.Second))
	}
	if when, err := http.ParseTime(value); err == nil {
		return time.Until(when)
	}
	return 0
}

func (o *Anthropic) createPromptMessageParts(ctx context.Context, promptText string, files []config.TaskFile, result *Result) (parts []anthropic.ContentBlockParamUnion, err error) {
	for _, file := range files {
		parts = append(parts, anthropic.NewTextBlock(result.recordPrompt(DefaultTaskFileNameInstruction(file))))
		if !file.HasAccess(config.FileAccessNative) {
			continue
		}
		fileType, err := file.TypeValue(ctx)
		if err != nil {
			return nil, err
		}
		switch {
		case isSupportedImageType(fileType):
			base64Data, err := file.Base64(ctx)
			if err != nil {
				return nil, err
			}
			parts = append(parts, anthropic.NewImageBlockBase64(config.NormalizeMIMEType(fileType), base64Data))
		case config.NormalizeMIMEType(fileType) == anthropicPDFDocumentMimeType:
			base64Data, err := file.Base64(ctx)
			if err != nil {
				return nil, err
			}
			parts = append(parts, anthropic.NewDocumentBlock(anthropic.Base64PDFSourceParam{
				Data: base64Data,
			}))
		case isPlainTextType(fileType):
			content, err := file.Content(ctx)
			if err != nil {
				return nil, err
			}
			// A text source carries the document verbatim, not base64-encoded.
			parts = append(parts, anthropic.NewDocumentBlock(anthropic.PlainTextSourceParam{
				Data: string(content),
			}))
		default:
			return nil, fmt.Errorf("%w: %s", ErrFileNotSupported, fileType)
		}
	}

	parts = append(parts, anthropic.NewTextBlock(result.recordPrompt(promptText))) // append the prompt text after the file data for improved context integrity

	return parts, nil
}

func (o *Anthropic) Close(ctx context.Context) error {
	return nil
}

// configurePromptCaching enables top-level automatic caching and places
// exactly one explicit cache breakpoint on the most reusable request prefix if available.
// Priority: last local tool > final system block > final cacheable
// initial user content block.
func (o *Anthropic) configurePromptCaching(
	request *anthropic.MessageNewParams,
	lastLocalToolIndex int,
	promptCacheTTL *string,
) {
	if promptCacheTTL != nil {
		cacheControl := o.newCacheControlForTTL(*promptCacheTTL)
		request.CacheControl = cacheControl

		if lastLocalToolIndex >= 0 && lastLocalToolIndex < len(request.Tools) {
			tool := &request.Tools[lastLocalToolIndex]
			if tool.OfTool != nil {
				tool.OfTool.CacheControl = cacheControl
				return
			}
		}

		if len(request.System) > 0 {
			request.System[len(request.System)-1].CacheControl = cacheControl
			return
		}

		if len(request.Messages) > 0 {
			content := request.Messages[0].Content
			for i := len(content) - 1; i >= 0; i-- {
				block := &content[i]
				if block.OfText != nil {
					block.OfText.CacheControl = cacheControl
					return
				}
				if block.OfImage != nil {
					block.OfImage.CacheControl = cacheControl
					return
				}
			}
		}
	}
}

// newCacheControlForTTL returns the SDK cache control param for a given TTL string.
func (o *Anthropic) newCacheControlForTTL(ttl string) anthropic.CacheControlEphemeralParam {
	cacheControl := anthropic.NewCacheControlEphemeralParam()
	switch ttl {
	case "5m":
		cacheControl.TTL = anthropic.CacheControlEphemeralTTLTTL5m
	case "1h":
		cacheControl.TTL = anthropic.CacheControlEphemeralTTLTTL1h
	}
	return cacheControl // fall back to default TTL
}
