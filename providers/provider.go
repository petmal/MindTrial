// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

// Package providers implements various AI model service provider connectors supported by MindTrial.
package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"path/filepath"
	"strings"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/providers/tools"
	"golang.org/x/exp/constraints"
)

var (
	// ErrUnknownProviderName is returned when provider name is not recognized.
	ErrUnknownProviderName = errors.New("unknown provider name")
	// ErrCreateClient is returned when provider client initialization fails.
	ErrCreateClient = errors.New("failed to create client")
	// ErrInvalidModelParams is returned when model parameters are invalid.
	ErrInvalidModelParams = errors.New("invalid model parameters for run")
	// ErrIncompatibleResponseFormat is returned when disable-structured-output is used with a non-text response format.
	ErrIncompatibleResponseFormat = errors.New("disable-structured-output requires response format to be plain text")
	// ErrCompileResponseSchema is returned when response schema compilation fails.
	ErrCompileResponseSchema = errors.New("failed to compile response schema")
	// ErrMalformedSchema is returned when raw schema data cannot be converted to a valid schema object.
	ErrMalformedSchema = errors.New("malformed schema")
	// ErrGenerateResponse is returned when response generation fails.
	ErrGenerateResponse = errors.New("failed to generate response")
	// ErrNoResponseCandidates is returned when the model response contains no candidates.
	ErrNoResponseCandidates = fmt.Errorf("%w: model response contained no response candidates", ErrGenerateResponse)
	// ErrCreatePromptRequest is returned when request generation fails.
	ErrCreatePromptRequest = errors.New("failed to create prompt request")
	// ErrFeatureNotSupported is returned when a requested feature is not supported by the provider.
	ErrFeatureNotSupported = errors.New("feature not supported by provider")
	// ErrFileNotSupported is returned when a task context file is not supported by the provider.
	ErrFileNotSupported = fmt.Errorf("%w: file type", ErrFeatureNotSupported)
	// ErrFileUploadNotSupported is returned when file upload is not supported by the provider.
	ErrFileUploadNotSupported = fmt.Errorf("%w: file upload", ErrFeatureNotSupported)
	// ErrToolUse is returned when tool use fails.
	ErrToolUse = errors.New("tool use failed")
	// ErrToolSetup is returned when tool setup/configuration fails.
	ErrToolSetup = errors.New("tool setup failed")
	// ErrToolNotFound is returned when a requested tool is not found in available tools.
	ErrToolNotFound = errors.New("tool not found in available tools")
	// ErrRetryable is returned when an operation can be retried.
	ErrRetryable = errors.New("retryable error")
	// ErrStreamResponse is returned when a streaming response cannot be properly assembled.
	ErrStreamResponse = errors.New("failed to assemble streaming response")
	// ErrUnusableStructuredOutput is returned when a structured output response must be
	// discarded because the model did not finish it normally.
	ErrUnusableStructuredOutput = errors.New("structured output is not usable with this stop reason")
	// ErrAPIRequest is returned when a provider API rejects or fails a request.
	ErrAPIRequest = errors.New("provider API request failed")
	// ErrMaxTurnsExceeded is returned when the conversation loop exceeds the configured
	// maximum number of turns.
	ErrMaxTurnsExceeded = fmt.Errorf("%w: maximum conversation turns exceeded", ErrGenerateResponse)
)

var supportedImageMimeTypes = map[string]bool{
	"image/jpeg": true,
	"image/jpg":  true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// plainTextMimeType is the MIME type of plain text files, which some providers accept
// verbatim as text input rather than as an encoded document.
const plainTextMimeType = "text/plain"

// ExecutionEnvironment provides attempt-scoped infrastructure to providers.
type ExecutionEnvironment = tools.ExecutionEnvironment

// Provider interacts with AI model services.
// Implementations must support concurrent calls on the same provider instance.
// Close must be idempotent.
type Provider interface {
	// Name returns the provider's unique identifier.
	Name() string
	// Run executes a task using specified configuration and returns the result.
	// Tools run in the attempt-scoped environment; a nil environment means standalone
	// execution without task-scoped services.
	Run(ctx context.Context, logger logging.Logger, cfg config.RunConfig, task config.Task, environment ExecutionEnvironment) (result Result, err error)
	// Close releases resources when the provider is no longer needed.
	Close(ctx context.Context) error
}

// ErrUnmarshalResponse is returned when response unmarshaling fails.
type ErrUnmarshalResponse struct {
	// Cause is the underlying error that caused the unmarshaling to fail.
	Cause error
	// RawMessage is the raw message that failed to be unmarshaled.
	RawMessage []byte
	// StopReason contains the reason why the AI model stopped generating the response.
	StopReason []byte
}

func (e *ErrUnmarshalResponse) Error() string {
	return fmt.Sprintf("failed to unmarshal the response: %v", e.Cause)
}

func (e *ErrUnmarshalResponse) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// LogFields implements the logging.StructuredError interface.
func (e *ErrUnmarshalResponse) LogFields() map[string]any {
	fields := make(map[string]any)
	if len(e.RawMessage) > 0 {
		fields["raw_message"] = string(e.RawMessage)
	}
	if len(e.StopReason) > 0 {
		fields["stop_reason"] = string(e.StopReason)
	}
	return fields
}

// NewErrUnmarshalResponse creates a new ErrUnmarshalResponse instance.
func NewErrUnmarshalResponse(cause error, rawMessage []byte, stopReason []byte) *ErrUnmarshalResponse {
	return &ErrUnmarshalResponse{
		Cause:      cause,
		RawMessage: rawMessage,
		StopReason: stopReason,
	}
}

// ErrAPIResponse holds additional information about an API error returned
// by a provider, including the raw HTTP response body when available.
type ErrAPIResponse struct {
	// Cause is the underlying error that caused the API call to fail.
	Cause error
	// Body contains the raw HTTP response body returned by the provider API when available.
	Body []byte
}

func (e *ErrAPIResponse) Error() string {
	return e.Cause.Error()
}

func (e *ErrAPIResponse) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// LogFields implements the logging.StructuredError interface.
func (e *ErrAPIResponse) LogFields() map[string]any {
	fields := make(map[string]any)
	if len(e.Body) > 0 {
		fields["response_body"] = string(e.Body)
	}
	return fields
}

// NewErrAPIResponse creates a new ErrAPIResponse instance.
func NewErrAPIResponse(cause error, body []byte) *ErrAPIResponse {
	return &ErrAPIResponse{Cause: cause, Body: body}
}

// WrapErrRetryable wraps an error as retryable, preserving the original error chain.
func WrapErrRetryable(err error) error {
	return WrapErrRetryableAfter(err, 0)
}

// WrapErrRetryableAfter marks err as retryable with a minimum delay before the next retry.
func WrapErrRetryableAfter(err error, delay time.Duration) error {
	retryable := ErrRetryable
	if delay > 0 {
		retryable = retryAfterError(delay)
	}
	return fmt.Errorf("%w: %w", retryable, err)
}

// retryAfterError adds a delay to ErrRetryable, leaving the provider error intact.
type retryAfterError time.Duration

func (retryAfterError) Error() string { return ErrRetryable.Error() }
func (retryAfterError) Unwrap() error { return ErrRetryable }

// RetryAfter returns the provider's minimum retry delay, or zero if none was given.
func RetryAfter(err error) time.Duration {
	delay, _ := errors.AsType[retryAfterError](err)
	return time.Duration(delay)
}

// WrapErrGenerateResponse wraps an error as a generate response error, preserving the original error chain.
func WrapErrGenerateResponse(err error) error {
	return fmt.Errorf("%w: %w", ErrGenerateResponse, err)
}

// ErrNoActionableContent is returned when the model response is terminal but contains
// neither actionable tool calls nor parseable text.
type ErrNoActionableContent struct {
	// StopReason contains the provider-specific terminal reason (finish_reason/stop_reason/etc.).
	StopReason []byte
	// StopDetails contains optional structured details about why the model stopped,
	// when the provider exposes them (currently Anthropic refusal metadata).
	StopDetails any
}

func (e *ErrNoActionableContent) Error() string {
	return fmt.Sprintf("%s: model response contained no actionable content", ErrGenerateResponse)
}

func (e *ErrNoActionableContent) Unwrap() error {
	return ErrGenerateResponse
}

// LogFields implements the logging.StructuredError interface.
func (e *ErrNoActionableContent) LogFields() map[string]any {
	fields := make(map[string]any)
	if len(e.StopReason) > 0 {
		fields["stop_reason"] = string(e.StopReason)
	}
	if e.StopDetails != nil {
		fields["stop_details"] = e.StopDetails
	}
	return fields
}

// NewErrNoActionableContent creates a standardized generation error when the model
// provided neither actionable tool calls nor parseable text at a terminal stop reason.
func NewErrNoActionableContent(stopReason []byte, stopDetails any) error {
	return &ErrNoActionableContent{
		StopReason:  stopReason,
		StopDetails: stopDetails,
	}
}

func logFinishReason(ctx context.Context, logger logging.Logger, stopReason string, isTerminal bool) {
	logger.Message(ctx, logging.LevelDebug, "stop reason: %q (terminal: %t)", stopReason, isTerminal)
}

// logReasoningSummaries logs the non-empty reasoning summaries returned in a single
// conversation turn. Each summary is prefixed with its index in the returned sequence,
// so indices remain stable even when empty summaries are skipped.
func logReasoningSummaries(ctx context.Context, logger logging.Logger, turn int, summaries []string) {
	thoughtLogger := logger.WithContext("thought summary: ")
	for index, summary := range summaries {
		if strings.TrimSpace(summary) == "" {
			continue
		}
		thoughtLogger.Message(ctx, logging.LevelInfo, "turn %d summary %d: %s", turn, index, summary)
	}
}

// AssertTurnsAvailable logs the current conversation turn and enforces the configured
// maximum turn limit. Returns nil if no limit is configured or the limit has not been exceeded,
// or ErrMaxTurnsExceeded if the turn count exceeds the limit.
func AssertTurnsAvailable(ctx context.Context, logger logging.Logger, task config.Task, currentTurn int) error {
	logger.Message(ctx, logging.LevelTrace, "conversation turn %d", currentTurn)
	if maxTurns := task.GetResolvedMaxTurns(); maxTurns > 0 && currentTurn > maxTurns {
		return fmt.Errorf("%w: exceeded limit of %d", ErrMaxTurnsExceeded, maxTurns)
	}
	return nil
}

func logSkippedPreambleText(ctx context.Context, logger logging.Logger, stopReason string, preambleText string) {
	if preambleText != "" {
		logger.Message(ctx, logging.LevelDebug, "ignoring assistant preamble text (stop reason: %s, length: %d)", stopReason, len(preambleText))
		logger.Message(ctx, logging.LevelTrace, "skipped preamble text content: %s", preambleText)
	}
}

// ResultJSONSchema generates a JSON schema for the Result type with the given response format
// injected into the final_answer field. If responseFormat is a schema, it will be used
// for the final_answer.content field. If responseFormat is a string, the entire final_answer
// field will be replaced with a string type constraint.
func ResultJSONSchema(responseFormat config.ResponseFormat) (*jsonschema.Schema, error) {
	// Get the raw schema map with injected response format.
	schemaMap, err := ResultJSONSchemaRaw(responseFormat)
	if err != nil {
		return nil, err
	}

	schema, err := MapToJSONSchema(schemaMap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCompileResponseSchema, err)
	}
	return schema, nil
}

// ResultJSONSchemaRaw generates a JSON schema for the Result type as a map with the given
// response format injected into the final_answer field.
func ResultJSONSchemaRaw(responseFormat config.ResponseFormat) (map[string]interface{}, error) {
	// Get the base schema without any response format injection.
	reflector := jsonschema.Reflector{
		AllowAdditionalProperties: false,
		DoNotReference:            true,
	}
	baseSchema := reflector.Reflect(Result{})

	// Convert to map for easier manipulation.
	schemaBytes, err := json.Marshal(baseSchema)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCompileResponseSchema, err)
	}

	var schemaMap map[string]interface{}
	if err := json.Unmarshal(schemaBytes, &schemaMap); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCompileResponseSchema, err)
	}

	// Inject the response format into the final_answer field.
	if properties, ok := schemaMap["properties"].(map[string]interface{}); ok {
		if finalAnswerProp, ok := properties["final_answer"].(map[string]interface{}); ok {
			if schemaObj, isSchema := responseFormat.AsSchema(); isSchema {
				if finalAnswerProps, ok := finalAnswerProp["properties"].(map[string]interface{}); ok {
					// Inject the response format schema directly into final_answer.content.
					finalAnswerProps["content"] = schemaObj
				}
				// Set description on final_answer field.
				finalAnswerProp["description"] = "The container holding the definitive answer to the task or question. The answer content must directly address what was asked, strictly follow any formatting instructions provided, and conform to the specified schema."
			} else if _, isString := responseFormat.AsString(); isString {
				// For string case, overwrite the entire final_answer schema with a new string schema.
				properties["final_answer"] = map[string]interface{}{
					"type":        "string",
					"title":       finalAnswerProp["title"], // copy the original title from final_answer
					"description": "The definitive answer to the task or question, provided as plain text. This should directly address what was asked and strictly follow any formatting instructions provided.",
				}
			}
		}
	}

	return schemaMap, nil
}

// MapToJSONSchema converts a JSON schema represented as a map to a jsonschema.Schema object.
func MapToJSONSchema(schemaMap map[string]interface{}) (*jsonschema.Schema, error) {
	schemaBytes, err := json.Marshal(schemaMap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedSchema, err)
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedSchema, err)
	}

	return &schema, nil
}

// DefaultResponseFormatInstruction generates default response formatting instruction
// for the given response format to be passed to AI models that require it.
func DefaultResponseFormatInstruction(responseFormat config.ResponseFormat) (string, error) {
	schema, err := ResultJSONSchema(responseFormat)
	if err != nil {
		return "", err
	}
	schemaBytes, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCompileResponseSchema, err)
	}
	return fmt.Sprintf("Structure the response according to this JSON schema: %s", schemaBytes), nil
}

// DefaultAnswerFormatInstruction generates default answer formatting instruction for a given task to be passed to the AI model.
func DefaultAnswerFormatInstruction(task config.Task) string {
	if resolvedTemplate, ok := task.GetResolvedSystemPrompt(); ok {
		return resolvedTemplate
	}
	return ""
}

// DefaultTaskFileNameInstruction generates default task file name instruction to be passed to AI models that require it.
func DefaultTaskFileNameInstruction(file config.TaskFile) string {
	return fmt.Sprintf("[file: %s]", file.Name)
}

// DefaultUnstructuredResponseInstruction generates the default instruction for unstructured response mode.
func DefaultUnstructuredResponseInstruction() string {
	return "Return only: The definitive answer to the task or question, provided as plain text. This should directly address what was asked and strictly follow any formatting instructions provided."
}

// UnmarshalUnstructuredResponse parses a raw response in unstructured output mode.
// It unmarshals content directly into result.FinalAnswer as a string, bypassing the standard Result structure.
// This is used when DisableStructuredOutput is enabled and the model returns only the final answer.
// The Title and Explanation fields are populated with placeholder values since the model
// does not provide structured metadata in this mode.
func UnmarshalUnstructuredResponse(ctx context.Context, logger logging.Logger, content []byte, result *Result) error {
	logger.Message(ctx, logging.LevelWarn, "parsing response in unstructured output mode")

	result.Title = "Unstructured Response"
	result.Explanation = "Response obtained with structured output disabled."
	result.FinalAnswer.Content = string(content)
	return nil
}

// Usage represents aggregated usage statistics for a response, including both token
// consumption and tool execution metrics when available.
type Usage struct {
	// InputTokens is the input token count reported by the provider if available.
	InputTokens *int64 `json:"-"`

	// OutputTokens used by the output if available.
	OutputTokens *int64 `json:"-"`

	// ReasoningTokens is the number of reasoning (thinking) tokens if reported.
	// Interpret it according to OutputTokenAccounting.
	ReasoningTokens *int64 `json:"-"`

	// InputCacheWriteTokens is the number of input tokens written
	// into a provider prompt cache if reported.
	InputCacheWriteTokens *int64 `json:"-"`

	// InputCacheReadTokens is the number of input tokens read from a
	// provider prompt cache if reported.
	InputCacheReadTokens *int64 `json:"-"`

	// InputTokenAccounting describes how the cache token counts relate to InputTokens.
	InputTokenAccounting InputTokenAccounting `json:"-"`

	// OutputTokenAccounting describes how ReasoningTokens relates to OutputTokens.
	OutputTokenAccounting OutputTokenAccounting `json:"-"`

	// ToolUsage contains per-tool aggregate execution statistics collected during
	// the run if available.
	ToolUsage map[string]tools.ToolUsage `json:"-"`
}

// InputTokenAccounting describes how cached input token counts relate to InputTokens.
type InputTokenAccounting string

const (
	// InputTokenAccountingCacheTokensSeparate indicates that cache read and write
	// tokens are separate from InputTokens and must be added to obtain total input usage.
	InputTokenAccountingCacheTokensSeparate InputTokenAccounting = "cache_tokens_separate"

	// InputTokenAccountingCacheTokensIncluded indicates that cache read and write
	// tokens are informational subsets already included in InputTokens.
	InputTokenAccountingCacheTokensIncluded InputTokenAccounting = "cache_tokens_included"
)

// OutputTokenAccounting describes how reasoning token counts relate to OutputTokens.
type OutputTokenAccounting string

const (
	// OutputTokenAccountingReasoningTokensIncluded indicates that any reasoning used for this
	// generation is already represented by OutputTokens, so ReasoningTokens, when
	// available, is an informational subset of it.
	OutputTokenAccountingReasoningTokensIncluded OutputTokenAccounting = "reasoning_tokens_included"

	// OutputTokenAccountingReasoningTokensSeparate indicates that reasoning is not included in
	// OutputTokens and must be added to obtain total generated usage.
	OutputTokenAccountingReasoningTokensSeparate OutputTokenAccounting = "reasoning_tokens_separate"
)

// Answer wraps the final answer content to separate it from response metadata.
type Answer struct {
	// Content contains the actual answer content that follows the user-defined response format.
	// For plain text response format, this will be a string.
	// For structured schema-based response format, this will be an object that conforms to the schema.
	Content interface{} `json:"content" validate:"required"`
}

// UnmarshalJSON implements json.Unmarshaler for Answer.
// It supports unmarshaling from:
//   - a string (for plain text answers)
//   - a JSON primitive (number, boolean) stored directly as the answer content
//   - a structured object with a "content" field (for structured answers)
//
// JSON objects must conform to the Answer schema (i.e., contain a "content" field).
// Arrays and objects without a "content" field are rejected.
func (a *Answer) UnmarshalJSON(data []byte) error {
	// Handle null case.
	if string(data) == "null" {
		a.Content = nil
		return nil
	}

	// Try to unmarshal as string first.
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		a.Content = str
		return nil
	}

	// Try to unmarshal as a JSON number, preserving the distinction between
	// integers and floats so that task validation can match the expected type.
	var num json.Number
	if err := json.Unmarshal(data, &num); err == nil {
		if i, err := num.Int64(); err == nil {
			a.Content = i
			return nil
		}
		if f, err := num.Float64(); err == nil {
			a.Content = f
			return nil
		}
	}

	// Try to unmarshal as a boolean.
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		a.Content = b
		return nil
	}

	// Try to unmarshal as structured object with "content" field.
	// Define an alias to the Answer structure to avoid recursive unmarshaling.
	type answerAlias Answer
	aliasValue := answerAlias{}

	// Create a decoder that disallows unknown fields to ensure strict schema compliance.
	// JSON objects must conform to the Answer schema; objects without a "content" field
	// or arrays are rejected.
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&aliasValue); err != nil {
		return err
	}
	a.Content = aliasValue.Content
	return nil
}

// MarshalJSON implements json.Marshaler for Answer.
func (a Answer) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.Content)
}

// Result represents the structured response received from an AI model.
type Result struct {
	// Title is a brief summary of the response.
	Title string `json:"title" jsonschema:"title=Response Title" jsonschema_description:"A concise, descriptive title that summarizes what this response is about. Should be brief (typically 3-8 words) and capture the essence of the task or question being answered." validate:"required"`
	// Explanation is a detailed explanation of the answer.
	Explanation string `json:"explanation" jsonschema:"title=Response Explanation" jsonschema_description:"A comprehensive explanation of the reasoning process, methodology, and context behind the final answer. This should provide clear rationale for how the answer was derived, including any relevant analysis, steps taken, or considerations made." validate:"required"`
	// FinalAnswer contains the final answer to the task's query.
	FinalAnswer Answer                  `json:"final_answer" jsonschema:"title=Final Answer" validate:"required"`
	duration    time.Duration           `json:"-"` // Time to generate the response.
	prompts     []string                `json:"-"` // Prompts used to generate the response.
	usage       Usage                   `json:"-"` // Usage statistics.
	toolCalls   []tools.ToolCallSummary `json:"-"` // Per-invocation tool call log.
}

// GetDuration returns the time duration it took to generate this result.
func (r Result) GetDuration() time.Duration {
	return r.duration
}

// GetPrompts returns the prompts used to generate this result.
func (r Result) GetPrompts() []string {
	return r.prompts
}

// GetUsage returns the aggregated usage statistics for this result.
func (r Result) GetUsage() Usage {
	return r.usage
}

// GetToolCalls returns the per-invocation tool call log for this result.
func (r Result) GetToolCalls() []tools.ToolCallSummary {
	return r.toolCalls
}

// GetFinalAnswerContent returns the actual final answer content wrapped in the `FinalAnswer` field.
// This is a convenience method to access `Result.FinalAnswer.Content` directly.
func (r Result) GetFinalAnswerContent() interface{} {
	return r.FinalAnswer.Content
}

// timed measures the duration of a function execution
// and adds it to the provided time.Duration pointer.
// Multiple calls with the same out pointer will accumulate the durations.
func timed[T any](f func() (T, error), out *time.Duration) (response T, err error) {
	start := time.Now()
	response, err = f()
	*out += time.Since(start)
	return
}

func (r *Result) recordPrompt(prompt string) string {
	r.prompts = append(r.prompts, prompt)
	return prompt
}

func (r *Result) recordToolUsage(usage map[string]tools.ToolUsage) {
	r.usage.ToolUsage = usage
}

func (r *Result) recordToolCalls(calls []tools.ToolCallSummary) {
	r.toolCalls = calls
}

func recordUsage[T constraints.Signed](inputTokenAccounting InputTokenAccounting, outputTokenAccounting OutputTokenAccounting, inputTokens *T, outputTokens *T, reasoningTokens *T, inputCacheWriteTokens *T, inputCacheReadTokens *T, out *Usage) {
	out.InputTokenAccounting = inputTokenAccounting
	out.OutputTokenAccounting = outputTokenAccounting
	addIfNotNil(&out.InputTokens, inputTokens)
	addIfNotNil(&out.OutputTokens, outputTokens)
	addIfNotNil(&out.ReasoningTokens, reasoningTokens)
	addIfNotNil(&out.InputCacheWriteTokens, inputCacheWriteTokens)
	addIfNotNil(&out.InputCacheReadTokens, inputCacheReadTokens)
}

// addIfNotNil adds the values from src to dst if src is not nil.
func addIfNotNil[D ~int64, S constraints.Signed](dst **D, src *S) {
	if src != nil {
		if *dst == nil {
			*dst = new(D)
		}
		**dst += D(*src)
	}
}

func isSupportedImageType(mimeType string) bool {
	return supportedImageMimeTypes[config.NormalizeMIMEType(mimeType)]
}

// isPlainTextType checks if the provided MIME type denotes plain text, ignoring parameters such as charset.
func isPlainTextType(mimeType string) bool {
	return config.NormalizeMIMEType(mimeType) == plainTextMimeType
}

// canonicalImageMimeType normalizes an image MIME type and maps the non-standard "image/jpg"
// alias to the registered "image/jpeg" type, for APIs that only accept registered types.
func canonicalImageMimeType(mimeType string) string {
	normalized := config.NormalizeMIMEType(mimeType)
	if normalized == "image/jpg" {
		return "image/jpeg"
	}
	return normalized
}

// apiFilenameForFile derives a filename suitable for provider-native file APIs.
// Precedence: TaskFile.Name with extension > URI path extension > MIME-derived
// extension > Name as-is. The URI takes precedence over the MIME type because
// mime.ExtensionsByType returns every extension registered for a type, sorted, so its
// first entry depends on the host MIME table (e.g. "text/html" may yield ".htm").
func apiFilenameForFile(ctx context.Context, file config.TaskFile) (string, error) {
	if ext := filepath.Ext(file.Name); ext != "" {
		return file.Name, nil
	}
	if ext := file.URI.Ext(); ext != "" {
		return file.Name + ext, nil
	}
	mimeType, err := file.TypeValue(ctx)
	if err != nil {
		return "", err
	}
	// ExtensionsByType parses the media type itself, so parameters need no stripping here.
	if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
		return file.Name + exts[0], nil
	}
	return file.Name, nil
}

// findToolByName searches for a tool configuration by name in the provided available tools slice.
// Returns the tool configuration and true if found, nil and false otherwise.
func findToolByName(availableTools []config.ToolConfig, name string) (*config.ToolConfig, bool) {
	for i, tool := range availableTools {
		if tool.Name == name {
			return &availableTools[i], true
		}
	}
	return nil, false
}

// formatToolExecutionError formats a tool execution error message for consistent
// error reporting across all providers.
func formatToolExecutionError(err error) string {
	return fmt.Sprintf("Tool execution failed: %v", err)
}

// taskRuntimeToolError returns an error that ends the conversation when a tool call failed because
// of its task runtime, which the model cannot resolve; it returns nil for any other outcome.
func taskRuntimeToolError(err error) error {
	if !tools.IsTaskRuntimeError(err) {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrToolUse, err)
}

// promptCacheKeyFor derives a stable, opaque prompt cache key from the run
// configuration's name and model. Combining both (rather than the name alone)
// avoids collisions between two distinct run configurations that happen to
// share the same name but target different models (run names are only
// required to be unique within a single provider block, not globally).
// Reusing the same key across all requests for a given run configuration
// helps providers route them to the same backend cache partition, improving
// prompt cache hit-rate consistency without requiring any user
// configuration. It has no effect on requests that are not cache-eligible.
func promptCacheKeyFor(cfg config.RunConfig) string {
	sum := sha256.Sum256([]byte(cfg.Name + "|" + cfg.Model))
	return "mindtrial-" + hex.EncodeToString(sum[:])[:32]
}

// taskFilesToDataMap converts a slice of TaskFile to a map of filename to binary content data.
// Only files with local access are included; native-only files are skipped before reading.
func taskFilesToDataMap(ctx context.Context, files []config.TaskFile) (map[string][]byte, error) {
	dataMap := make(map[string][]byte, len(files))
	for _, file := range files {
		if !file.HasAccess(config.FileAccessLocal) {
			continue
		}
		content, err := file.Content(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to read content for file %q: %w", file.Name, err)
		}
		dataMap[file.Name] = content
	}

	return dataMap, nil
}
