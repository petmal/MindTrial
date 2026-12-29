// Copyright (C) 2026 Petr Malik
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
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/pkg/utils"
	"github.com/petmal/mindtrial/providers/tools"
)

// CompletionAccumulator handles the accumulation of streaming chat completion chunks
// into a final ChatCompletion response. It is used by handleStreamingRequest to
// delegate chunk processing.
type CompletionAccumulator interface {
	// AddChunk feeds a streaming chunk to the accumulator. Returns false if
	// the chunk could not be accumulated (indicating a stream error).
	AddChunk(ctx context.Context, logger logging.Logger, chunk openai.ChatCompletionChunk) bool

	// Result returns the fully accumulated ChatCompletion after streaming ends.
	Result() *openai.ChatCompletion
}

// CompletionHandler extends CompletionAccumulator with response message conversion.
// It manages the full lifecycle of a chat completion API call: accumulating streaming
// chunks and converting response messages into request parameters for subsequent turns.
//
// Delegating providers can supply a custom implementation to preserve non-standard
// fields (e.g. reasoning_content) that the SDK's ChatCompletionAccumulator drops.
// A fresh instance is created per API call via the NewCompletionHandler factory.
type CompletionHandler interface {
	CompletionAccumulator

	// IsTerminalStopReason reports whether the response should terminate the
	// conversation loop and trigger response parsing. The full candidate is
	// passed (rather than just the finish reason) because some providers report
	// a finish reason that is only meaningful in light of other candidate state,
	// such as the presence of tool calls.
	IsTerminalStopReason(candidate openai.ChatCompletionChoice) bool

	// ToParam converts a response message into a request parameter for the next
	// conversation turn. Implementations may inject non-standard fields captured
	// during streaming or extracted from non-streaming message metadata.
	ToParam(ctx context.Context, logger logging.Logger, message openai.ChatCompletionMessage) openai.ChatCompletionMessageParamUnion

	// InputCacheTokens extracts the cache write/read token counts from a Chat
	// Completions usage response. Implementations may override this to read
	// provider-specific usage shapes that differ from the OpenAI-standard one.
	InputCacheTokens(usage openai.CompletionUsage) (writeTokens *int64, readTokens *int64)

	// ReasoningTokens extracts the reasoning token count from a Chat Completions usage
	// response. Implementations may override this to read provider-specific usage shapes
	// that differ from the OpenAI-standard one.
	ReasoningTokens(usage openai.CompletionUsage) *int64
}

// CompletionSummaryExtractor is optionally implemented by handlers that
// expose provider-approved user-facing reasoning summaries.
type CompletionSummaryExtractor interface {
	// ReasoningSummaries extracts provider-approved user-facing summaries from
	// a fully accumulated Chat Completions response.
	ReasoningSummaries(ctx context.Context, logger logging.Logger, response openai.ChatCompletion) []string
}

// defaultCompletionHandler is the standard CompletionHandler that delegates to
// the SDK's ChatCompletionAccumulator and uses the default ToParam() conversion.
type defaultCompletionHandler struct {
	acc openai.ChatCompletionAccumulator
}

func (h *defaultCompletionHandler) AddChunk(_ context.Context, _ logging.Logger, chunk openai.ChatCompletionChunk) bool {
	return h.acc.AddChunk(chunk)
}

func (h *defaultCompletionHandler) Result() *openai.ChatCompletion {
	return &h.acc.ChatCompletion
}

func (h *defaultCompletionHandler) IsTerminalStopReason(candidate openai.ChatCompletionChoice) bool {
	return !slices.Contains([]string{"", "tool_calls"}, candidate.FinishReason)
}

func (h *defaultCompletionHandler) ToParam(_ context.Context, _ logging.Logger, message openai.ChatCompletionMessage) openai.ChatCompletionMessageParamUnion {
	return message.ToParam()
}

// InputCacheTokens reads the cache counters from a Chat Completions usage response.
// The SDK models them as plain int64, so presence comes from the JSON metadata to
// tell an unreported counter from a reported zero.
func (h *defaultCompletionHandler) InputCacheTokens(usage openai.CompletionUsage) (writeTokens *int64, readTokens *int64) {
	if usage.PromptTokensDetails.JSON.CacheWriteTokens.Valid() {
		writeTokens = &usage.PromptTokensDetails.CacheWriteTokens
	}
	if usage.PromptTokensDetails.JSON.CachedTokens.Valid() {
		readTokens = &usage.PromptTokensDetails.CachedTokens
	}
	return writeTokens, readTokens
}

// ReasoningTokens reads the reasoning counter from a Chat Completions usage response.
// The SDK models it as a plain int64, so presence comes from the JSON metadata to tell
// an unreported counter from a reported zero. Providers that never report it yield nil.
func (h *defaultCompletionHandler) ReasoningTokens(usage openai.CompletionUsage) *int64 {
	if usage.CompletionTokensDetails.JSON.ReasoningTokens.Valid() {
		return &usage.CompletionTokensDetails.ReasoningTokens
	}
	return nil
}

// openAIFileValidator validates whether a file's MIME type is supported for native input.
// A nil *openAIFileValidator falls back to native OpenAI behaviour (default image
// and document types), so providers that need no override simply leave FileValidator unset.
// To disable a class (e.g. documents), pass an explicit empty map for it.
// Additional classes (e.g. audio) can be added as new maps with a matching
// IsSupportedXxx method; all non-image classes share the same File message
// shape in both the Chat Completions and Responses APIs.
type openAIFileValidator struct {
	images    map[string]bool
	documents map[string]bool
}

// newOpenAIFileValidator creates a file validator for OpenAI-compatible providers.
// A nil allowedImageTypes or allowedDocumentTypes falls back to the OpenAI defaults;
// a non-nil (even empty) map overrides the defaults.
func newOpenAIFileValidator(allowedImageTypes, allowedDocumentTypes map[string]bool) *openAIFileValidator {
	return &openAIFileValidator{
		images:    allowedImageTypes,
		documents: allowedDocumentTypes,
	}
}

// noSupportedDocumentMimeTypes disables native non-image file input for a provider.
var noSupportedDocumentMimeTypes = map[string]bool{}

// IsSupportedImage reports whether the given MIME type is a supported native image type.
// A nil validator falls back to the OpenAI defaults.
func (v *openAIFileValidator) IsSupportedImage(mimeType string) bool {
	images := supportedImageMimeTypes
	if v != nil && v.images != nil {
		images = v.images
	}
	return images[config.NormalizeMIMEType(mimeType)]
}

// IsSupportedDocument reports whether the given MIME type is a supported native
// document (non-image file) type. A nil validator falls back to the OpenAI defaults.
func (v *openAIFileValidator) IsSupportedDocument(mimeType string) bool {
	documents := openAISupportedDocumentMimeTypes
	if v != nil && v.documents != nil {
		documents = v.documents
	}
	return documents[config.NormalizeMIMEType(mimeType)]
}

// openAICompletionsProvider is an OpenAI-compatible Chat Completions API
// provider implementation using OpenAI's official Go SDK v3.
type openAICompletionsProvider struct {
	client         openai.Client
	availableTools []config.ToolConfig

	// FileValidator checks whether a file type is supported for native input at all.
	// Nil falls back to native OpenAI behaviour (default image and document types).
	FileValidator *openAIFileValidator

	// NewCompletionHandler is a fixed factory, set once at provider construction,
	// that creates a fresh CompletionHandler for each API call (both streaming and
	// non-streaming). args is opaque to this OpenAI-generic provider and is passed
	// through unchanged; delegating providers define their own concrete args type
	// and type-assert it inside their factory. When nil, the defaultCompletionHandler
	// is used.
	NewCompletionHandler func(args any) CompletionHandler

	// IsRetryableError optionally overrides the default OpenAI transient-error classifier.
	IsRetryableError func(error) bool

	// InputTokenAccounting describes whether cache read and write tokens are included in input tokens.
	InputTokenAccounting InputTokenAccounting

	// OutputTokenAccounting describes whether reasoning tokens are included in output tokens.
	OutputTokenAccounting OutputTokenAccounting
}

// openAIV3ModelParams is an internal model configuration used by OpenAI implementations.
// It is not user-facing; provider wrappers translate their user-facing model params
// into this struct.
type openAIV3ModelParams struct {
	ReasoningEffort *string
	Verbosity       *string

	// ReasoningContext controls which prior reasoning items are reused across
	// conversation turns. Only supported by the Responses API.
	ReasoningContext *string

	// ReasoningMode selects an alternate reasoning execution mode (e.g. "pro").
	// Only supported by the Responses API.
	ReasoningMode *string

	// ReasoningSummary requests a user-facing reasoning summary. Only
	// supported by the Responses API.
	ReasoningSummary *string

	// PromptCacheKey is a stable identifier used to improve prompt cache
	// hit-rate consistency by influencing request routing. Supported by both
	// the Responses API and the Chat Completions API.
	PromptCacheKey *string

	// ResponseFormat controls the API-level response_format setting and prompt instruction behavior.
	// When nil, the provider uses strict JSON schema mode by default without adding response format instructions.
	ResponseFormat *ResponseFormat

	Temperature         *float64
	TopP                *float64
	PresencePenalty     *float64
	FrequencyPenalty    *float64
	MaxCompletionTokens *int64
	MaxTokens           *int64
	Seed                *int64

	// ExtraFields are applied to the JSON request body.
	ExtraFields map[string]any

	// ServerTools are provider-managed tools appended to request.Tools alongside
	// SDK function tools.
	ServerTools []openAIServerTool

	// Stream enables streaming mode for the API response.
	// When true, uses NewStreaming() instead of New() and buffers the response.
	Stream *bool
}

// openAIServerTool is the internal representation of a provider-managed server-side tool
// for OpenAI-compatible API requests.
type openAIServerTool struct {
	// Type identifies the server tool (e.g. "openrouter:fusion").
	Type string
	// Parameters holds optional tool-specific configuration passed verbatim to the API.
	Parameters map[string]any
}

// toMap converts the server tool to the raw map representation required by param.Override.
func (t openAIServerTool) toMap() map[string]any {
	m := map[string]any{"type": t.Type}
	if len(t.Parameters) > 0 {
		m["parameters"] = t.Parameters
	}
	return m
}

// ResponseFormat specifies the response format mode for the internal OpenAI-compatible provider.
// This is an internal type; provider wrappers map user-facing formats to these internal values.
type ResponseFormat string

const (
	// ResponseFormatJSONSchema uses strict json_schema mode without adding response format instructions to the prompt.
	// This is the default behavior when ResponseFormat is nil.
	ResponseFormatJSONSchema ResponseFormat = "json-schema"

	// ResponseFormatLegacySchema uses strict json_schema mode but adds response format instructions to the prompt.
	// Use this for legacy providers that require explicit JSON formatting guidance (e.g., Alibaba Qwen).
	ResponseFormatLegacySchema ResponseFormat = "legacy-json-schema"

	// ResponseFormatJSONObject uses json_object mode and adds response format instructions to the prompt.
	// Use this for providers that only support basic JSON object responses (e.g., Moonshot Kimi).
	ResponseFormatJSONObject ResponseFormat = "json-object"

	// ResponseFormatText uses text mode and adds response format instructions to the prompt.
	// The provider attempts to repair the text response into valid JSON.
	ResponseFormatText ResponseFormat = "text"
)

// Ptr returns a pointer to the ResponseFormat value.
func (r ResponseFormat) Ptr() *ResponseFormat {
	return utils.Ptr(r)
}

func newOpenAICompletionsProvider(availableTools []config.ToolConfig, opts ...option.RequestOption) *openAICompletionsProvider {
	clientOpts := append([]option.RequestOption{
		option.WithMaxRetries(0), // disable SDK retries since MindTrial has its own retry policy
	}, opts...)

	return &openAICompletionsProvider{
		client:                openai.NewClient(clientOpts...),
		availableTools:        availableTools,
		InputTokenAccounting:  InputTokenAccountingCacheTokensIncluded,
		OutputTokenAccounting: OutputTokenAccountingReasoningTokensIncluded,
	}
}

func (o *openAICompletionsProvider) Run(ctx context.Context, logger logging.Logger, cfg config.RunConfig, task config.Task, environment ExecutionEnvironment) (result Result, err error) {
	return o.run(ctx, logger, cfg, task, environment, nil)
}

func (o *openAICompletionsProvider) run(ctx context.Context, logger logging.Logger, cfg config.RunConfig, task config.Task, environment ExecutionEnvironment, args any) (result Result, err error) {
	request := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel(cfg.Model),
		Messages: []openai.ChatCompletionMessageParamUnion{},
		N:        param.NewOpt(int64(1)), // generate only one candidate response
	}

	// Set response format based on structured output mode.
	if cfg.DisableStructuredOutput {
		request.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfText: &shared.ResponseFormatTextParam{}}
	} else {
		schema, err := ResultJSONSchema(task.ResponseResultFormat)
		if err != nil {
			return result, err
		}
		request.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
			JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
				Name:   "response",
				Schema: schema,
				Strict: param.NewOpt(true),
			},
		}}
	}

	if cfg.ModelParams != nil {
		if modelParams, ok := cfg.ModelParams.(openAIV3ModelParams); ok {
			if len(modelParams.ExtraFields) > 0 {
				request.SetExtraFields(modelParams.ExtraFields)
			}

			if modelParams.ReasoningEffort != nil {
				request.ReasoningEffort = shared.ReasoningEffort(*modelParams.ReasoningEffort)
			}
			if modelParams.ReasoningContext != nil {
				logger.Message(ctx, logging.LevelWarn, "reasoning-context parameter is not supported by the Chat Completions API and will be ignored")
			}
			if modelParams.ReasoningMode != nil {
				logger.Message(ctx, logging.LevelWarn, "reasoning-mode parameter is not supported by the Chat Completions API and will be ignored")
			}
			if modelParams.ReasoningSummary != nil {
				logger.Message(ctx, logging.LevelWarn, "reasoning-summary parameter is not supported by the Chat Completions API and will be ignored")
			}
			if modelParams.PromptCacheKey != nil {
				request.PromptCacheKey = param.NewOpt(*modelParams.PromptCacheKey)
			}
			if modelParams.Verbosity != nil {
				request.Verbosity = openai.ChatCompletionNewParamsVerbosity(*modelParams.Verbosity)
			}
			if modelParams.ResponseFormat != nil {
				// Validate that DisableStructuredOutput is not used with non-text response format.
				if cfg.DisableStructuredOutput && *modelParams.ResponseFormat != ResponseFormatText {
					return result, ErrIncompatibleResponseFormat
				}
				// Skip response format handling when structured output is disabled (already forced to text above).
				if !cfg.DisableStructuredOutput {
					// Add response format instruction to prompt for all formats except strict schema-only mode.
					if *modelParams.ResponseFormat != ResponseFormatJSONSchema {
						responseFormatInstruction, err := DefaultResponseFormatInstruction(task.ResponseResultFormat)
						if err != nil {
							return result, err
						}
						request.Messages = append(request.Messages, openai.UserMessage(result.recordPrompt(responseFormatInstruction)))
					}

					// Override response format type for non-schema modes.
					switch *modelParams.ResponseFormat {
					case ResponseFormatText:
						request.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfText: &shared.ResponseFormatTextParam{}}
					case ResponseFormatJSONObject:
						request.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONObject: &shared.ResponseFormatJSONObjectParam{}}
					}
					// ResponseFormatLegacySchema and ResponseFormatJSONSchema keep the default json_schema format.
				}
			}
			if modelParams.Temperature != nil {
				request.Temperature = param.NewOpt(*modelParams.Temperature)
			}
			if modelParams.TopP != nil {
				request.TopP = param.NewOpt(*modelParams.TopP)
			}
			if modelParams.MaxCompletionTokens != nil {
				request.MaxCompletionTokens = param.NewOpt(*modelParams.MaxCompletionTokens)
			}
			if modelParams.MaxTokens != nil {
				request.MaxTokens = param.NewOpt(*modelParams.MaxTokens)
			}
			if modelParams.PresencePenalty != nil {
				request.PresencePenalty = param.NewOpt(*modelParams.PresencePenalty)
			}
			if modelParams.FrequencyPenalty != nil {
				request.FrequencyPenalty = param.NewOpt(*modelParams.FrequencyPenalty)
			}
			if modelParams.Seed != nil {
				request.Seed = param.NewOpt(*modelParams.Seed)
			}
			if modelParams.Stream != nil && *modelParams.Stream {
				// Enable usage reporting in streaming mode.
				request.StreamOptions = openai.ChatCompletionStreamOptionsParam{
					IncludeUsage: param.NewOpt(true),
				}
			}
			for _, st := range modelParams.ServerTools {
				request.Tools = append(request.Tools, param.Override[openai.ChatCompletionToolUnionParam](st.toMap()))
			}
		} else {
			return result, fmt.Errorf("%w: %s", ErrInvalidModelParams, cfg.Name)
		}
	}

	if cfg.DisableStructuredOutput {
		request.Messages = append(request.Messages, openai.UserMessage(result.recordPrompt(DefaultUnstructuredResponseInstruction())))
	}

	if answerFormatInstruction := DefaultAnswerFormatInstruction(task); answerFormatInstruction != "" {
		request.Messages = append(request.Messages, openai.UserMessage(result.recordPrompt(answerFormatInstruction)))
	}

	promptMessage, err := o.createPromptMessage(ctx, logger, task.Prompt, task.Files, &result)
	if errors.Is(err, ErrFeatureNotSupported) {
		return result, err
	} else if err != nil {
		return result, fmt.Errorf("%w: %w", ErrCreatePromptRequest, err)
	}
	request.Messages = append(request.Messages, promptMessage)

	// Setup tools if any.
	var executor *tools.DockerToolExecutor
	toolSelector := task.GetResolvedToolSelector()
	if enabledTools, hasTools := toolSelector.GetEnabledToolsByName(); hasTools {
		var err error
		executor, err = tools.NewToolExecutor(ctx, environment)
		if err != nil {
			return result, fmt.Errorf("%w: %w", ErrToolSetup, err)
		}
		defer executor.Close()
		for toolName, toolSelection := range enabledTools {
			toolCfg, found := findToolByName(o.availableTools, toolName)
			if !found {
				return result, fmt.Errorf("%w: %s", ErrToolNotFound, toolName)
			}
			tool := tools.NewDockerTool(toolCfg, toolSelection.MaxCalls, toolSelection.Timeout, toolSelection.MaxMemoryMB, toolSelection.CpuPercent)
			executor.RegisterTool(tool)
			request.Tools = append(request.Tools, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
				Name:        toolCfg.Name,
				Description: param.NewOpt(toolCfg.Description),
				Strict:      param.NewOpt(false),
				Parameters:  toolCfg.Parameters,
			}))
		}
		request.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt(string(openai.ChatCompletionToolChoiceOptionAutoAuto))}
	}

	// Conversation loop to handle tool calls.
	var turn int
	for {
		turn++
		if err := AssertTurnsAvailable(ctx, logger, task, turn); err != nil {
			return result, err
		}

		// Create a fresh completion handler for each API call.
		handler := o.newCompletionHandler(args)

		resp, err := timed(func() (*openai.ChatCompletion, error) {
			response, err := o.handleRequest(ctx, logger, request, handler)
			if err != nil && o.isTransientResponse(err) {
				return response, WrapErrRetryable(err)
			}
			return response, err
		}, &result.duration)
		result.recordToolUsage(executor.GetUsageStats())
		result.recordToolCalls(executor.GetCallSummaries())
		streaming := request.StreamOptions.IncludeUsage.Value
		if resp != nil && (streaming || err == nil) {
			missing := o.recordUsage(handler, resp.Usage, streaming, &result.usage)
			// Attempt totals alone cannot show which turns had incomplete usage.
			interrupted := err != nil || len(resp.Choices) == 0
			if streaming && (interrupted || len(missing) > 0) {
				logger.Message(ctx, logging.LevelDebug, "stream usage turn=%d interrupted=%t missing=%q", turn, interrupted, strings.Join(missing, ","))
			}
		}
		if err != nil {
			return result, WrapErrGenerateResponse(err)
		} else if resp == nil {
			return result, nil // return current result state
		}

		if extractor, ok := handler.(CompletionSummaryExtractor); ok {
			logReasoningSummaries(ctx, logger, turn, extractor.ReasoningSummaries(ctx, logger, *resp))
		}

		if len(resp.Choices) == 0 {
			if streaming {
				// A stream that ends without any choice is treated as interrupted.
				return result, WrapErrRetryable(ErrNoResponseCandidates)
			}
			return result, ErrNoResponseCandidates
		}
		for _, candidate := range resp.Choices {
			isTerminal := handler.IsTerminalStopReason(candidate)
			logFinishReason(ctx, logger, candidate.FinishReason, isTerminal)

			if !isTerminal {
				// Append assistant message for every non-terminal turn.
				request.Messages = append(request.Messages, handler.ToParam(ctx, logger, candidate.Message))

				logSkippedPreambleText(ctx, logger, candidate.FinishReason, candidate.Message.Content)

				for _, toolCall := range candidate.Message.ToolCalls {
					data, err := taskFilesToDataMap(ctx, task.Files)
					if err != nil {
						return result, fmt.Errorf("%w: %w", ErrToolSetup, err)
					}
					toolResult, err := executor.ExecuteTool(ctx, logger, toolCall.Function.Name, json.RawMessage(toolCall.Function.Arguments), data, &tools.ToolCallContext{CallID: toolCall.ID, ConversationTurn: turn})
					if runtimeErr := taskRuntimeToolError(err); runtimeErr != nil {
						return result, runtimeErr
					}
					toolContent := string(toolResult)
					if err != nil {
						toolContent = formatToolExecutionError(err)
					}
					request.Messages = append(request.Messages, openai.ToolMessage(toolContent, toolCall.ID))
				}
			} else {
				if candidate.Message.Content != "" {
					if cfg.DisableStructuredOutput {
						err = UnmarshalUnstructuredResponse(ctx, logger, []byte(candidate.Message.Content), &result)
					} else {
						content := candidate.Message.Content
						if request.ResponseFormat.OfText != nil {
							content, err = utils.RepairTextJSON(content)
							if err != nil {
								return result, NewErrUnmarshalResponse(err, []byte(candidate.Message.Content), []byte(candidate.FinishReason))
							}
						}
						err = json.Unmarshal([]byte(content), &result)
					}
					if err != nil {
						return result, NewErrUnmarshalResponse(err, []byte(candidate.Message.Content), []byte(candidate.FinishReason))
					}
					return result, nil
				}

				return result, NewErrNoActionableContent([]byte(candidate.FinishReason), nil)
			}
		}
	} // move to the next conversation turn
}

func (o *openAICompletionsProvider) createPromptMessage(ctx context.Context, logger logging.Logger, promptText string, files []config.TaskFile, result *Result) (message openai.ChatCompletionMessageParamUnion, err error) {
	if len(files) > 0 {
		parts := make([]openai.ChatCompletionContentPartUnionParam, 0, (len(files)*2)+1)
		for _, file := range files {
			parts = append(parts, openai.TextContentPart(result.recordPrompt(DefaultTaskFileNameInstruction(file))))
			if !file.HasAccess(config.FileAccessNative) {
				continue
			}
			fileType, err := file.TypeValue(ctx)
			if err != nil {
				return message, err
			}
			switch {
			case o.FileValidator.IsSupportedImage(fileType):
				dataURL, err := file.GetDataURL(ctx)
				if err != nil {
					return message, err
				}
				detail := o.mapImageDetailToOpenAI(ctx, logger, file.GetResolvedFileOptions().ImageDetail)
				parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
					URL:    dataURL,
					Detail: detail,
				}))
			case o.FileValidator.IsSupportedDocument(fileType):
				dataURL, err := file.GetDataURL(ctx)
				if err != nil {
					return message, err
				}
				apiFilename, err := apiFilenameForFile(ctx, file)
				if err != nil {
					return message, err
				}
				parts = append(parts, openai.FileContentPart(openai.ChatCompletionContentPartFileFileParam{
					Filename: openai.String(apiFilename),
					FileData: openai.String(dataURL),
				}))
			default:
				return message, fmt.Errorf("%w: %s", ErrFileNotSupported, fileType)
			}
		}
		// Append the prompt text after the file data for improved context integrity.
		parts = append(parts, openai.TextContentPart(result.recordPrompt(promptText)))
		return openai.UserMessage(parts), nil
	} else {
		return openai.UserMessage(result.recordPrompt(promptText)), nil
	}
}

// mapImageDetailToOpenAI maps a provider-agnostic ImageDetail value to the OpenAI API detail string.
// OpenAI supports "auto", "low", "high", and "original". The generic "medium" value is mapped
// to "high" (nearest higher) to avoid artificially reducing image fidelity during evaluations.
// A nil or unrecognised value maps to "auto" (OpenAI's default behavior); a warning is logged
// for unrecognised values so the operator is aware of the fallback.
func (o *openAICompletionsProvider) mapImageDetailToOpenAI(ctx context.Context, logger logging.Logger, detail *config.ImageDetail) string {
	if detail != nil {
		switch *detail {
		case config.ImageDetailAuto:
			return "auto"
		case config.ImageDetailLow:
			return "low"
		case config.ImageDetailMedium, config.ImageDetailHigh:
			return "high"
		case config.ImageDetailOriginal:
			return "original"
		default:
			logger.Message(ctx, logging.LevelWarn, "unsupported image detail level %q, reverting to default behavior", *detail)
		}
	}
	return "auto"
}

func (o *openAICompletionsProvider) isTransientResponse(err error) bool {
	if o.IsRetryableError != nil {
		return o.IsRetryableError(err)
	}
	return isOpenAITransientResponse(err)
}

// isOpenAITransientResponse checks whether an error from the OpenAI Go SDK
// represents a transient condition that can be retried. Shared by both the
// Chat Completions and Responses API providers.
func isOpenAITransientResponse(err error) bool {
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		return slices.Contains([]int{
			http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusServiceUnavailable,
		}, apiErr.StatusCode)
	} else if errors.Is(err, ErrStreamResponse) {
		return true
	}
	return false
}

// newCompletionHandler returns a fresh CompletionHandler for the current API call,
// built from the provider's fixed NewCompletionHandler factory (if set) using the
// given args; otherwise the defaultCompletionHandler is returned.
func (o *openAICompletionsProvider) newCompletionHandler(args any) CompletionHandler {
	if o != nil && o.NewCompletionHandler != nil {
		return o.NewCompletionHandler(args)
	}
	return &defaultCompletionHandler{}
}

// recordUsage records one turn and identifies missing streamed totals and cache reads.
func (o *openAICompletionsProvider) recordUsage(handler CompletionHandler, usage openai.CompletionUsage, streaming bool, out *Usage) (missing []string) {
	input, output := &usage.PromptTokens, &usage.CompletionTokens
	cacheWrite, cacheRead := handler.InputCacheTokens(usage)
	reasoning := handler.ReasoningTokens(usage)
	if streaming {
		if !usage.JSON.PromptTokens.Valid() {
			input = nil
			missing = append(missing, "input")
		}
		if !usage.JSON.CompletionTokens.Valid() {
			output = nil
			missing = append(missing, "output")
		}
		if cacheRead == nil {
			missing = append(missing, "cache_read")
		}
	}
	recordUsage(o.InputTokenAccounting, o.OutputTokenAccounting, input, output, reasoning, cacheWrite, cacheRead, out)
	return missing
}

// handleRequest dispatches the request to the appropriate handler based on streaming mode.
func (o *openAICompletionsProvider) handleRequest(ctx context.Context, logger logging.Logger, request openai.ChatCompletionNewParams, acc CompletionAccumulator) (*openai.ChatCompletion, error) {
	if request.StreamOptions.IncludeUsage.Value {
		return o.handleStreamingRequest(ctx, logger, request, acc)
	}
	return o.client.Chat.Completions.New(ctx, request)
}

// handleStreamingRequest executes a streaming chat completion request,
// delegating chunk accumulation to the provided CompletionAccumulator.
func (o *openAICompletionsProvider) handleStreamingRequest(ctx context.Context, logger logging.Logger, request openai.ChatCompletionNewParams, acc CompletionAccumulator) (resp *openai.ChatCompletion, err error) {
	stream := o.client.Chat.Completions.NewStreaming(ctx, request)
	defer stream.Close()
	if err = stream.Err(); err != nil {
		return nil, err // the request failed before the stream started
	}

	// The SDK sums snapshots and drops field presence and provider extensions.
	// Retain the last reported usage, including a chunk with no choices.
	var usage openai.CompletionUsage
	// The SDK clears a finish reason when a later chunk repeats the choice without one.
	finishReasons := map[int64]string{}
	for stream.Next() {
		chunk := stream.Current()
		accepted := acc.AddChunk(ctx, logger, chunk)
		// A rejected delta can still report usage for the current completion.
		if chunk.JSON.Usage.Valid() && (accepted || (chunk.ID != "" && chunk.ID == acc.Result().ID)) {
			usage = chunk.Usage
		}
		if !accepted {
			return &openai.ChatCompletion{Usage: usage}, ErrStreamResponse
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReasons[choice.Index] = choice.FinishReason
			}
		}
	}

	resp = acc.Result()
	resp.Usage = usage
	if err = stream.Err(); err != nil {
		return resp, err
	}
	for i := range resp.Choices {
		choice := &resp.Choices[i]
		if choice.FinishReason == "" {
			choice.FinishReason = finishReasons[int64(i)]
		}
		if choice.FinishReason == "" {
			return resp, fmt.Errorf("%w: missing finish_reason for choice %d", ErrStreamResponse, i)
		}
	}
	return resp, nil
}

func (o *openAICompletionsProvider) Close(ctx context.Context) error {
	return nil
}
