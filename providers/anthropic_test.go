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
	"net/http/httptest"
	"testing"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropic_FileTypeNotSupported(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := &Anthropic{} // nil client is sufficient since error occurs before any API call

	runCfg := config.RunConfig{Name: "test-run", Model: "claude"}
	task := config.Task{
		Name:  "bad_file_type",
		Files: []config.TaskFile{mockTaskFile(t, "file.bin", "file:///docs/file.bin", "application/octet-stream")},
	}
	_, err := p.Run(context.Background(), logger, runCfg, task, nil)
	require.ErrorIs(t, err, ErrFileNotSupported)
}

func TestSanitizeAssistantMessage(t *testing.T) {
	tests := []struct {
		name        string
		content     []anthropic.ContentBlockParamUnion
		wantLen     int
		wantTexts   []string // expected Text values of remaining OfText blocks, in order
		wantNonText int      // expected count of non-text blocks preserved
	}{
		{
			name: "no text blocks preserved unchanged",
			content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("sig", "deep thought"),
			},
			wantLen:     1,
			wantNonText: 1,
		},
		{
			name: "non-empty text blocks preserved",
			content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock("hello"),
				anthropic.NewTextBlock("world"),
			},
			wantLen:   2,
			wantTexts: []string{"hello", "world"},
		},
		{
			name: "empty text blocks removed",
			content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("sig", "thinking"),
				anthropic.NewTextBlock(""),
				anthropic.NewTextBlock("answer"),
				anthropic.NewTextBlock(""),
			},
			wantLen:     2,
			wantTexts:   []string{"answer"},
			wantNonText: 1,
		},
		{
			name: "all empty text blocks removed",
			content: []anthropic.ContentBlockParamUnion{
				anthropic.NewTextBlock(""),
				anthropic.NewTextBlock(""),
			},
			wantLen: 0,
		},
		{
			name: "mixed block types with empty text",
			content: []anthropic.ContentBlockParamUnion{
				anthropic.NewThinkingBlock("sig1", "thought1"),
				anthropic.NewTextBlock(""),
				anthropic.NewToolUseBlock("id1", map[string]string{"key": "val"}, "tool1"),
				anthropic.NewTextBlock("result"),
			},
			wantLen:     3,
			wantTexts:   []string{"result"},
			wantNonText: 2,
		},
		{
			name:    "empty content unchanged",
			content: nil,
			wantLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := anthropic.MessageParam{
				Role:    anthropic.MessageParamRoleAssistant,
				Content: tt.content,
			}
			got := sanitizeAssistantMessage(msg)

			require.Len(t, got.Content, tt.wantLen)

			var texts []string
			var nonTextCount int
			for _, block := range got.Content {
				if block.OfText != nil {
					texts = append(texts, block.OfText.Text)
				} else {
					nonTextCount++
				}
			}
			assert.Equal(t, tt.wantTexts, texts)
			assert.Equal(t, tt.wantNonText, nonTextCount)
		})
	}
}

func TestAnthropic_Run_IncompatibleThinking(t *testing.T) {
	tests := []struct {
		name     string
		thinking string
		budget   *int64
	}{
		{name: "disabled with fixed budget", thinking: "disabled", budget: testutils.Ptr(int64(1024))},
		{name: "between tools with fixed budget", thinking: "between_tools", budget: testutils.Ptr(int64(1024))},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := testutils.NewTestLogger(t)
			p := &Anthropic{}
			runCfg := config.RunConfig{
				Name:  "test-run",
				Model: "claude",
				ModelParams: config.AnthropicModelParams{
					Thinking:             testutils.Ptr(tt.thinking),
					ThinkingBudgetTokens: tt.budget, //nolint:staticcheck // Keep coverage for the legacy parameter.
				},
			}
			_, err := p.Run(context.Background(), logger, runCfg, config.Task{Name: "t"}, nil)
			require.ErrorIs(t, err, ErrInvalidModelParams)
		})
	}
}

func TestAnthropic_Run_BetweenToolsThinking(t *testing.T) {
	requestBodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var requestBody map[string]any
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requestBodies <- requestBody
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	p := &Anthropic{client: anthropic.NewClient(
		anthropicoption.WithAPIKey("test"),
		anthropicoption.WithBaseURL(server.URL),
	)}
	runCfg := config.RunConfig{
		Name:                    "test-run",
		Model:                   "claude-sonnet-5-5",
		DisableStructuredOutput: true,
		ModelParams: config.AnthropicModelParams{
			MaxTokens: testutils.Ptr(int64(128)),
			Thinking:  testutils.Ptr("between_tools"),
			Effort:    testutils.Ptr("high"),
		},
	}
	result, err := p.Run(context.Background(), testutils.NewTestLogger(t), runCfg, config.Task{Name: "t", Prompt: "Answer."}, nil)
	require.NoError(t, err)
	assert.Equal(t, "done", result.GetFinalAnswerContent())

	requestBody := <-requestBodies
	thinking, ok := requestBody["thinking"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "between_tools", thinking["type"])
	outputConfig, ok := requestBody["output_config"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "high", outputConfig["effort"])
}

func TestAnthropic_Run_ThinkingDisplay(t *testing.T) {
	tests := []struct {
		name        string
		modelParams config.AnthropicModelParams
		thinking    string
		display     *string
		wantErr     bool
	}{
		{
			name:        "display requires explicit thinking configuration",
			modelParams: config.AnthropicModelParams{ThinkingDisplay: testutils.Ptr("summarized")},
			wantErr:     true,
		},
		{
			name: "effort uses adaptive thinking",
			modelParams: config.AnthropicModelParams{
				Effort:          testutils.Ptr("high"),
				ThinkingDisplay: testutils.Ptr("omitted"),
			},
			thinking: "adaptive",
			display:  testutils.Ptr(string(anthropic.ThinkingConfigAdaptiveDisplayOmitted)),
		},
		{
			name: "budget uses enabled thinking",
			modelParams: config.AnthropicModelParams{
				ThinkingBudgetTokens: testutils.Ptr(int64(1024)), //nolint:staticcheck // Coverage for the supported legacy mode.
				ThinkingDisplay:      testutils.Ptr("summarized"),
			},
			thinking: "enabled",
			display:  testutils.Ptr(string(anthropic.ThinkingConfigEnabledDisplaySummarized)),
		},
		{
			name: "omitted display is not sent",
			modelParams: config.AnthropicModelParams{
				Effort: testutils.Ptr("high"),
			},
			thinking: "adaptive",
		},
		{
			name: "disabled thinking rejects display",
			modelParams: config.AnthropicModelParams{
				Effort:          testutils.Ptr("high"),
				Thinking:        testutils.Ptr("disabled"),
				ThinkingDisplay: testutils.Ptr("summarized"),
			},
			wantErr: true,
		},
		{
			name: "between tools thinking rejects display",
			modelParams: config.AnthropicModelParams{
				Effort:          testutils.Ptr("high"),
				Thinking:        testutils.Ptr("between_tools"),
				ThinkingDisplay: testutils.Ptr("summarized"),
			},
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requestBodies := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var requestBody map[string]any
				if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				requestBodies <- requestBody
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[{"type":"thinking","thinking":"official summary","signature":"cipher"},{"type":"text","text":"done"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			t.Cleanup(server.Close)

			provider := &Anthropic{client: anthropic.NewClient(
				anthropicoption.WithAPIKey("test"),
				anthropicoption.WithBaseURL(server.URL),
			)}
			logger := newSummaryRecordingLogger()
			modelParams := test.modelParams
			modelParams.MaxTokens = testutils.Ptr(int64(128))
			_, err := provider.Run(t.Context(), logger, config.RunConfig{
				Name:                    "test-run",
				Model:                   "claude-test",
				DisableStructuredOutput: true,
				ModelParams:             modelParams,
			}, config.Task{
				Name:                 "t",
				Prompt:               "Answer.",
				ResponseResultFormat: config.NewResponseFormat("text"),
			}, nil)
			if test.wantErr {
				require.ErrorIs(t, err, ErrInvalidModelParams)
				return
			}
			require.NoError(t, err)

			request := <-requestBodies
			thinking, ok := request["thinking"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, test.thinking, thinking["type"])
			if test.display == nil {
				assert.NotContains(t, thinking, "display")
			} else {
				assert.Equal(t, *test.display, thinking["display"])
			}

			messages := logger.infoMessages()
			require.Len(t, messages, 1)
			assert.Contains(t, messages[0], "thought summary: turn 1 summary 0: official summary")
			assert.NotContains(t, messages[0], "cipher")
		})
	}
}

func TestAnthropic_ConfigurePromptCaching(t *testing.T) {
	t.Run("places breakpoint on last local tool", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}
		req.Tools = append(req.Tools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{Name: "t1", InputSchema: anthropic.ToolInputSchemaParam{}},
		})
		req.Tools = append(req.Tools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{Name: "t2", InputSchema: anthropic.ToolInputSchemaParam{}},
		})

		p.configurePromptCaching(&req, len(req.Tools)-1, testutils.Ptr("5m"))

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL5m, req.CacheControl.TTL)
		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL5m, req.Tools[1].OfTool.CacheControl.TTL)
		assert.Zero(t, req.Tools[0].OfTool.CacheControl)
	})

	t.Run("falls back to last system block", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}
		req.System = append(req.System, anthropic.TextBlockParam{Text: "first"})
		req.System = append(req.System, anthropic.TextBlockParam{Text: "last"})

		p.configurePromptCaching(&req, -1, testutils.Ptr("1h"))

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL1h, req.CacheControl.TTL)
		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL1h, req.System[len(req.System)-1].CacheControl.TTL)
		assert.Zero(t, req.System[0].CacheControl)
	})

	t.Run("falls back to last user text block", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}
		req.Messages = append(req.Messages, anthropic.NewUserMessage(
			anthropic.NewTextBlock("first"),
			anthropic.NewTextBlock("last"),
		))

		p.configurePromptCaching(&req, -1, testutils.Ptr("5m"))

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL5m, req.CacheControl.TTL)

		content := req.Messages[0].Content
		require.Len(t, content, 2)

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL5m, content[1].OfText.CacheControl.TTL)
		assert.Zero(t, content[0].OfText.CacheControl)
	})

	t.Run("falls back to last user image block", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}
		req.Messages = append(req.Messages, anthropic.NewUserMessage(
			anthropic.NewTextBlock("describe"),
			anthropic.NewImageBlockBase64("image/png", "abc"),
		))

		p.configurePromptCaching(&req, -1, testutils.Ptr("1h"))

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL1h, req.CacheControl.TTL)

		content := req.Messages[0].Content
		require.Len(t, content, 2)

		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL1h, content[1].OfImage.CacheControl.TTL)
		assert.Zero(t, content[0].OfText.CacheControl)
	})

	t.Run("always sets the top-level cache control", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}

		p.configurePromptCaching(&req, -1, testutils.Ptr("5m"))
		assert.Equal(t, anthropic.CacheControlEphemeralTTLTTL5m, req.CacheControl.TTL)
	})

	t.Run("nil does not enable cache control", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}
		req.Tools = append(req.Tools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{Name: "t1", InputSchema: anthropic.ToolInputSchemaParam{}},
		})

		p.configurePromptCaching(&req, len(req.Tools)-1, nil)

		assert.Zero(t, req.CacheControl)
		assert.Zero(t, req.Tools[0].OfTool.CacheControl)
	})

	t.Run("unknown values fall back to SDK default", func(t *testing.T) {
		p := &Anthropic{}
		req := anthropic.MessageNewParams{Model: "claude-opus-5", MaxTokens: 2048}

		p.configurePromptCaching(&req, -1, testutils.Ptr("unknown"))

		assert.NotZero(t, req.CacheControl)
		assert.Zero(t, req.CacheControl.TTL)
	})
}

func TestAnthropicRunOutput(t *testing.T) {
	const (
		answer     = `{"type":"text","text":"{\"final_answer\":\"done\"}"}`
		unfinished = `{"type":"text","text":"{"}`
		submit     = `{"type":"tool_use","id":"c","name":"submit_response","input":{"final_answer":"done"}}`
	)
	for _, tt := range []struct {
		name      string
		stop      string
		blocks    string
		plain     bool
		legacy    bool
		wantErr   bool
		discarded bool // the response text is reported as a parsing failure
		retryable bool
	}{
		{name: "last text", stop: "end_turn", blocks: unfinished + "," + answer + `,{"type":"thinking","thinking":"summary"}`},
		{name: "invalid last text", stop: "end_turn", blocks: answer + "," + unfinished, wantErr: true},
		{name: "empty last text", stop: "end_turn", blocks: answer + `,{"type":"text","text":""}`, wantErr: true},
		{name: "schema mismatch", stop: "schema_enforcement_failed", blocks: answer, wantErr: true, discarded: true, retryable: true},
		{name: "refusal", stop: "refusal", blocks: answer, wantErr: true},
		{name: "plain refusal", stop: "refusal", plain: true, blocks: answer, wantErr: true},
		{name: "legacy refusal", stop: "refusal", legacy: true, blocks: answer, wantErr: true},
		{name: "limit", stop: "max_tokens", blocks: answer, wantErr: true, discarded: true},
		{name: "plain text", stop: "end_turn", plain: true, blocks: `{"type":"text","text":"do"},{"type":"text","text":"ne"}`},
		{name: "legacy submit", stop: "tool_use", legacy: true, blocks: submit},
		{name: "legacy JSON text fallback", stop: "end_turn", legacy: true, blocks: answer},
		{name: "unfinished submission", stop: "max_tokens", legacy: true, blocks: submit, wantErr: true},
		{name: "text before unfinished submission", stop: "max_tokens", legacy: true, blocks: answer + "," + submit, wantErr: true, discarded: true},
		{name: "invalid submission", stop: "schema_enforcement_failed", legacy: true, blocks: submit, wantErr: true, retryable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"type":"message","role":"assistant","stop_reason":%q,"content":[%s],"usage":{"input_tokens":10,"output_tokens":4}}`, tt.stop, tt.blocks)
			params := config.AnthropicModelParams{LegacyStructuredOutput: tt.legacy}
			result, err := runClaudeFixture(t, http.StatusOK, body, tt.plain, params)
			assert.Equal(t, testutils.Ptr(int64(4)), result.GetUsage().OutputTokens)
			if tt.wantErr {
				require.Error(t, err)
				assert.Equal(t, tt.retryable, errors.Is(err, ErrRetryable))
				assert.Nil(t, result.GetFinalAnswerContent())
				var parsing *ErrUnmarshalResponse
				var failure *ErrNoActionableContent
				switch {
				case tt.discarded:
					require.ErrorAs(t, err, &parsing)
					require.ErrorIs(t, parsing.Cause, ErrUnusableStructuredOutput)
					assert.Equal(t, tt.stop, string(parsing.StopReason))
					assert.JSONEq(t, `{"final_answer":"done"}`, string(parsing.RawMessage))
				case tt.stop != "end_turn":
					require.ErrorAs(t, err, &failure)
					assert.Equal(t, tt.stop, string(failure.StopReason))
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "done", result.GetFinalAnswerContent())
		})
	}
}

func runClaudeFixture(t *testing.T, status int, body string, plain bool, params config.AnthropicModelParams) (Result, error) {
	t.Helper()
	contentType := "application/json"
	if params.Stream && status == http.StatusOK {
		contentType = "text/event-stream"
	}
	t.Setenv("ANTHROPIC_BASE_URL", singleProviderResponse(t, status, contentType, body))
	provider := NewAnthropic(config.AnthropicClientConfig{APIKey: "test"}, nil)
	params.MaxTokens = testutils.Ptr(int64(128))
	cfg := config.RunConfig{
		Model:                   "claude",
		DisableStructuredOutput: plain,
		ModelParams:             params,
	}
	return provider.Run(t.Context(), testutils.NewTestLogger(t), cfg, config.Task{Prompt: "test"}, nil)
}

func TestAnthropicRunDoesNotRetry(t *testing.T) {
	const busy = `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`
	t.Run("server forbids retry", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("x-should-retry", "false")
			w.Header().Set("Retry-After", "40")
			w.WriteHeader(529)
			fmt.Fprint(w, busy)
		}))
		defer server.Close()
		t.Setenv("ANTHROPIC_BASE_URL", server.URL)
		provider := NewAnthropic(config.AnthropicClientConfig{APIKey: "test"}, nil)
		_, err := provider.Run(t.Context(), testutils.NewTestLogger(t), config.RunConfig{Model: "claude"}, config.Task{Prompt: "test"}, nil)
		require.ErrorIs(t, err, ErrGenerateResponse)
		require.NotErrorIs(t, err, ErrRetryable)
		assert.Zero(t, RetryAfter(err))
	})
	// 529 is Anthropic's overloaded_error; 408 is retried by the SDK's status rule.
	for _, status := range []int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusServiceUnavailable, 529} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/stream=%t", status, stream), func(t *testing.T) {
				result, err := runClaudeFixture(t, status, busy, false, config.AnthropicModelParams{Stream: stream})
				require.ErrorIs(t, err, ErrRetryable)
				assert.Nil(t, result.GetUsage().InputTokens)
			})
		}
	}
}

func TestAnthropicStreamAPIError(t *testing.T) {
	const stream = `event: message_start
data: {"type":"message_start","message":{"role":"assistant","usage":{"input_tokens":10,"output_tokens":1}}}

event: error
data: {"type":"error","error":{"type":%q,"message":"test"}}

`
	for _, tt := range []struct {
		kind      string
		retryable bool
	}{
		{"overloaded_error", true},
		{"invalid_request_error", false},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			result, err := runClaudeFixture(t, http.StatusOK, fmt.Sprintf(stream, tt.kind), false, config.AnthropicModelParams{Stream: true})
			var apiErr *anthropic.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusOK, apiErr.StatusCode)
			assert.Equal(t, tt.retryable, errors.Is(err, ErrRetryable))
			assert.Equal(t, testutils.Ptr(int64(10)), result.GetUsage().InputTokens)
		})
	}
}

func TestAnthropicRunRetryAfter(t *testing.T) {
	retryAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	for _, tt := range []struct {
		name   string
		header string
		value  string
		want   time.Duration
	}{
		{"seconds", "Retry-After", "40", 40 * time.Second},
		{"milliseconds", "Retry-After-Ms", "1500", 1500 * time.Millisecond},
		{"date", "Retry-After", retryAt.Format(http.TimeFormat), 0},
		{"invalid", "Retry-After", "later", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(tt.header, tt.value)
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"type":"error","error":{"type":"rate_limit_error","message":"busy"}}`)
			}))
			defer server.Close()
			t.Setenv("ANTHROPIC_BASE_URL", server.URL)
			provider := NewAnthropic(config.AnthropicClientConfig{APIKey: "test"}, nil)
			cfg := config.RunConfig{Model: "claude", ModelParams: config.AnthropicModelParams{Stream: true}}
			start := time.Now()
			_, err := provider.Run(t.Context(), testutils.NewTestLogger(t), cfg, config.Task{Prompt: "test"}, nil)
			require.ErrorIs(t, err, ErrRetryable)
			var apiErr *anthropic.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
			if tt.name == "date" {
				assert.WithinRange(t, retryAt.Add(-RetryAfter(err)), start, time.Now())
			} else {
				assert.Equal(t, tt.want, RetryAfter(err))
			}
		})
	}
}
