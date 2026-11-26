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
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponses_Run_IncompatibleResponseFormat(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := &openAIResponsesProvider{}
	runCfg := config.RunConfig{
		Name:                    "test-run",
		Model:                   "gpt-test",
		DisableStructuredOutput: true,
		ModelParams: openAIV3ModelParams{
			ResponseFormat: ResponseFormatJSONObject.Ptr(),
		},
	}
	_, err := p.Run(context.Background(), logger, runCfg, config.Task{Name: "t"}, nil)
	require.ErrorIs(t, err, ErrIncompatibleResponseFormat)
}

func TestOpenAIResponsesProvider_ExtensionPoints(t *testing.T) {
	provider := newOpenAIResponsesProvider(nil)
	require.Equal(t, InputTokenAccountingCacheTokensIncluded, provider.InputTokenAccounting)
	require.Equal(t, OutputTokenAccountingReasoningTokensIncluded, provider.OutputTokenAccounting)
	assert.True(t, provider.isTransientResponse(ErrStreamResponse))
	assert.False(t, provider.isTransientResponse(errors.ErrUnsupported))

	provider.OutputTokenAccounting = OutputTokenAccountingReasoningTokensSeparate
	assert.Equal(t, OutputTokenAccountingReasoningTokensSeparate, provider.OutputTokenAccounting)
	provider.InputTokenAccounting = InputTokenAccountingCacheTokensSeparate
	assert.Equal(t, InputTokenAccountingCacheTokensSeparate, provider.InputTokenAccounting)

	called := false
	provider.IsRetryableError = func(err error) bool {
		called = true
		return err != nil
	}
	assert.True(t, provider.isTransientResponse(errors.ErrUnsupported))
	assert.True(t, called)
}

func TestOpenAIResponses_Run_ReasoningSummaryParameterAndLogging(t *testing.T) {
	tests := []struct {
		name       string
		summary    *string
		wantLog    bool
		wantReason bool
	}{
		{name: "omitted retains API default"},
		{name: "configured", summary: testutils.Ptr("auto"), wantLog: true, wantReason: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var request map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, "failed to read request", http.StatusBadRequest)
					return
				}
				if err := json.Unmarshal(body, &request); err != nil {
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				reasoningItem := ""
				if test.wantLog {
					reasoningItem = `{"id":"rs-1","type":"reasoning","status":"completed","summary":[
						{"type":"summary_text","text":"official summary"}
					],"encrypted_content":"cipher"},`
				}
				_, _ = fmt.Fprintf(w, `{
					"id":"resp-1",
					"object":"response",
					"status":"completed",
					"model":"gpt-test",
					"output":[%s
						{"id":"msg-1","type":"message","status":"completed","role":"assistant",
							"content":[{"type":"output_text","text":"done","annotations":[]}]}
					],
					"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}
				}`, reasoningItem)
			}))
			t.Cleanup(server.Close)

			provider := newOpenAIResponsesProvider(nil,
				option.WithAPIKey("test"),
				option.WithBaseURL(server.URL),
			)
			logger := newSummaryRecordingLogger()
			_, err := provider.Run(t.Context(), logger, config.RunConfig{
				Name:                    "test",
				Model:                   "gpt-test",
				DisableStructuredOutput: true,
				ModelParams: openAIV3ModelParams{
					ReasoningSummary: test.summary,
				},
			}, config.Task{
				Name:                 "test",
				Prompt:               "answer",
				ResponseResultFormat: config.NewResponseFormat("text"),
			}, nil)
			require.NoError(t, err)

			reasoning, hasReasoning := request["reasoning"].(map[string]any)
			assert.Equal(t, test.wantReason, hasReasoning)
			if hasReasoning {
				assert.Equal(t, *test.summary, reasoning["summary"])
			}
			messages := logger.infoMessages()
			if test.wantLog {
				require.Len(t, messages, 1)
				assert.Contains(t, messages[0], "thought summary: turn 1 summary 0: official summary")
				assert.NotContains(t, messages[0], "cipher")
			} else {
				assert.Empty(t, messages)
			}
		})
	}
}

func TestOpenAIResponses_Run_ServerTools_CapturedBeforeValidation(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := &openAIResponsesProvider{}
	runCfg := config.RunConfig{
		Name:                    "test-run",
		Model:                   "gpt-test",
		DisableStructuredOutput: true,
		ModelParams: openAIV3ModelParams{
			ResponseFormat: ResponseFormatJSONObject.Ptr(),
			ServerTools: []openAIServerTool{
				{Type: "openrouter:fusion"},
			},
		},
	}
	_, err := p.Run(context.Background(), logger, runCfg, config.Task{Name: "t"}, nil)
	require.ErrorIs(t, err, ErrIncompatibleResponseFormat)
}

func TestOpenAIResponses_FileTypeNotSupported(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := &openAIResponsesProvider{}

	runCfg := config.RunConfig{Name: "test-run", Model: "gpt-test"}
	task := config.Task{
		Name:  "bad_file_type",
		Files: []config.TaskFile{mockTaskFile(t, "file.txt", "file://file.txt", "application/octet-stream")},
	}
	_, err := p.Run(context.Background(), logger, runCfg, task, nil)
	require.ErrorIs(t, err, ErrFileNotSupported)
}

func TestDefaultResponseHandler_ReasoningTokens(t *testing.T) {
	tests := []struct {
		name      string
		usageJSON string
		want      *int64
	}{
		{name: "omitted", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12}`},
		{name: "details without reasoning counter", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"output_tokens_details":{}}`},
		{name: "reported", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"output_tokens_details":{"reasoning_tokens":5}}`, want: testutils.Ptr(int64(5))},
		{name: "reported zero is not absent", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"output_tokens_details":{"reasoning_tokens":0}}`, want: testutils.Ptr(int64(0))},
		{name: "explicit null is absent", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"output_tokens_details":{"reasoning_tokens":null}}`},
	}

	handler := &defaultResponseHandler{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var usage responses.ResponseUsage
			require.NoError(t, json.Unmarshal([]byte(test.usageJSON), &usage))
			require.Equal(t, test.want, handler.ReasoningTokens(usage))
		})
	}
}

func TestDefaultResponseHandler_InputCacheTokens(t *testing.T) {
	tests := []struct {
		name      string
		usageJSON string
		write     *int64
		read      *int64
	}{
		{name: "omitted", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12}`},
		{name: "details without cache counters", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{}}`},
		{name: "reported", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":3}}`, write: testutils.Ptr(int64(3)), read: testutils.Ptr(int64(4))},
		{name: "reported zero is not absent", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}`, write: testutils.Ptr(int64(0)), read: testutils.Ptr(int64(0))},
		{name: "explicit null is absent", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":null,"cache_write_tokens":null}}`},
		{name: "read only", usageJSON: `{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":7}}`, read: testutils.Ptr(int64(7))},
	}

	handler := &defaultResponseHandler{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var usage responses.ResponseUsage
			require.NoError(t, json.Unmarshal([]byte(test.usageJSON), &usage))
			write, read := handler.InputCacheTokens(usage)
			require.Equal(t, test.write, write)
			require.Equal(t, test.read, read)
		})
	}
}

func TestDefaultResponseHandler_AddEvent(t *testing.T) {
	ctx := context.Background()
	logger := testutils.NewTestLogger(t)

	t.Run("captures response on completed event", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		event := responses.ResponseStreamEventUnion{
			Type: "response.completed",
			Response: responses.Response{
				Status: responses.ResponseStatusCompleted,
			},
		}
		err := handler.AddEvent(ctx, logger, event)
		require.NoError(t, err)
		require.NotNil(t, handler.GetResponse())
		assert.Equal(t, responses.ResponseStatusCompleted, handler.GetResponse().Status)
	})

	t.Run("captures response on failed event", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		event := responses.ResponseStreamEventUnion{
			Type: "response.failed",
			Response: responses.Response{
				Status: responses.ResponseStatusFailed,
			},
		}
		err := handler.AddEvent(ctx, logger, event)
		require.NoError(t, err)
		require.NotNil(t, handler.GetResponse())
		assert.Equal(t, responses.ResponseStatusFailed, handler.GetResponse().Status)
	})

	t.Run("captures response on incomplete event", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		event := responses.ResponseStreamEventUnion{
			Type: "response.incomplete",
			Response: responses.Response{
				Status: responses.ResponseStatusIncomplete,
			},
		}
		err := handler.AddEvent(ctx, logger, event)
		require.NoError(t, err)
		require.NotNil(t, handler.GetResponse())
		assert.Equal(t, responses.ResponseStatusIncomplete, handler.GetResponse().Status)
	})

	t.Run("returns retryable error on transient error event", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		var event responses.ResponseStreamEventUnion
		require.NoError(t, json.Unmarshal([]byte(`{"type":"error","code":"server_error","message":"internal server error","param":"test_param"}`), &event))
		err := handler.AddEvent(ctx, logger, event)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrGenerateResponse)
		assert.ErrorIs(t, err, ErrRetryable)
	})

	t.Run("returns non-retryable error on permanent error event", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		var event responses.ResponseStreamEventUnion
		require.NoError(t, json.Unmarshal([]byte(`{"type":"error","code":"invalid_prompt","message":"invalid prompt"}`), &event))
		err := handler.AddEvent(ctx, logger, event)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrGenerateResponse)
		assert.NotErrorIs(t, err, ErrRetryable)
	})

	t.Run("ignores non-terminal events", func(t *testing.T) {
		handler := &defaultResponseHandler{}
		for _, eventType := range []string{
			"response.created",
			"response.in_progress",
			"response.output_text.delta",
			"response.output_item.added",
		} {
			err := handler.AddEvent(ctx, logger, responses.ResponseStreamEventUnion{Type: eventType})
			require.NoError(t, err)
		}
		assert.Nil(t, handler.GetResponse())
	})
}

func TestIsRetryableResponseErrorCode(t *testing.T) {
	tests := []struct {
		name     string
		code     responses.ResponseErrorCode
		expected bool
	}{
		{name: "server_error is retryable", code: responses.ResponseErrorCodeServerError, expected: true},
		{name: "rate_limit_exceeded is retryable", code: responses.ResponseErrorCodeRateLimitExceeded, expected: true},
		{name: "vector_store_timeout is retryable", code: responses.ResponseErrorCodeVectorStoreTimeout, expected: true},
		{name: "invalid_prompt is not retryable", code: responses.ResponseErrorCodeInvalidPrompt, expected: false},
		{name: "invalid_image is not retryable", code: responses.ResponseErrorCodeInvalidImage, expected: false},
		{name: "unknown code is not retryable", code: responses.ResponseErrorCode("unknown_error"), expected: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, isRetryableResponseErrorCode(tt.code))
		})
	}
}

func TestIsTerminalResponseStatus(t *testing.T) {
	provider := &openAIResponsesProvider{}

	tests := []struct {
		name       string
		resp       *responses.Response
		isTerminal bool
	}{
		{
			name:       "completed without function calls is terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusCompleted},
			isTerminal: true,
		},
		{
			name: "completed with message output is terminal",
			resp: &responses.Response{
				Status: responses.ResponseStatusCompleted,
				Output: []responses.ResponseOutputItemUnion{
					{Type: "message"},
				},
			},
			isTerminal: true,
		},
		{
			name: "completed with function call is non-terminal",
			resp: &responses.Response{
				Status: responses.ResponseStatusCompleted,
				Output: []responses.ResponseOutputItemUnion{
					{Type: "function_call"},
				},
			},
			isTerminal: false,
		},
		{
			name: "completed with mixed output including function call is non-terminal",
			resp: &responses.Response{
				Status: responses.ResponseStatusCompleted,
				Output: []responses.ResponseOutputItemUnion{
					{Type: "message"},
					{Type: "function_call"},
				},
			},
			isTerminal: false,
		},
		{
			name:       "failed is terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusFailed},
			isTerminal: true,
		},
		{
			name:       "cancelled is terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusCancelled},
			isTerminal: true,
		},
		{
			name:       "incomplete is terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusIncomplete},
			isTerminal: true,
		},
		{
			name:       "empty status is non-terminal",
			resp:       &responses.Response{Status: ""},
			isTerminal: false,
		},
		{
			name:       "queued is non-terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusQueued},
			isTerminal: false,
		},
		{
			name:       "in_progress is non-terminal",
			resp:       &responses.Response{Status: responses.ResponseStatusInProgress},
			isTerminal: false,
		},
		{
			name:       "unknown status is terminal",
			resp:       &responses.Response{Status: "some_new_status"},
			isTerminal: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.isTerminal, provider.isTerminalResponseStatus(tt.resp))
		})
	}
}

func TestResponseOutputText(t *testing.T) {
	makeMessage := func(phase responses.ResponseOutputMessagePhase, text string) responses.ResponseOutputItemUnion {
		return responses.ResponseOutputItemUnion{
			Type:  "message",
			Phase: phase,
			Content: []responses.ResponseOutputMessageContentUnion{
				{Type: "output_text", Text: text},
			},
		}
	}

	tests := []struct {
		name      string
		output    []responses.ResponseOutputItemUnion
		wantOther string
		wantFinal string
	}{
		{
			name:      "empty output",
			output:    nil,
			wantOther: "",
			wantFinal: "",
		},
		{
			name: "no phase set (pre-5.3 models)",
			output: []responses.ResponseOutputItemUnion{
				makeMessage("", "hello world"),
			},
			wantOther: "hello world",
			wantFinal: "",
		},
		{
			name: "final_answer only",
			output: []responses.ResponseOutputItemUnion{
				makeMessage(responses.ResponseOutputMessagePhaseFinalAnswer, "the answer"),
			},
			wantOther: "",
			wantFinal: "the answer",
		},
		{
			name: "commentary only",
			output: []responses.ResponseOutputItemUnion{
				makeMessage(responses.ResponseOutputMessagePhaseCommentary, "thinking..."),
			},
			wantOther: "thinking...",
			wantFinal: "",
		},
		{
			name: "commentary then final_answer",
			output: []responses.ResponseOutputItemUnion{
				makeMessage(responses.ResponseOutputMessagePhaseCommentary, "let me check"),
				makeMessage(responses.ResponseOutputMessagePhaseFinalAnswer, `{"answer":42}`),
			},
			wantOther: "let me check",
			wantFinal: `{"answer":42}`,
		},
		{
			name: "non-message items are ignored",
			output: []responses.ResponseOutputItemUnion{
				{Type: "reasoning"},
				makeMessage(responses.ResponseOutputMessagePhaseFinalAnswer, "result"),
				{Type: "function_call"},
			},
			wantOther: "",
			wantFinal: "result",
		},
		{
			name: "multiple messages concatenated per phase",
			output: []responses.ResponseOutputItemUnion{
				makeMessage(responses.ResponseOutputMessagePhaseCommentary, "step 1"),
				makeMessage(responses.ResponseOutputMessagePhaseCommentary, "step 2"),
				makeMessage(responses.ResponseOutputMessagePhaseFinalAnswer, "part A"),
				makeMessage(responses.ResponseOutputMessagePhaseFinalAnswer, "part B"),
			},
			wantOther: "step 1step 2",
			wantFinal: "part Apart B",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &openAIResponsesProvider{}
			resp := &responses.Response{Output: tt.output}
			otherText, finalAnswer := p.responseOutputText(resp)
			assert.Equal(t, tt.wantOther, otherText)
			assert.Equal(t, tt.wantFinal, finalAnswer)
		})
	}
}

func TestMapImageDetailToResponses(t *testing.T) {
	logger := testutils.NewTestLogger(t)

	tests := []struct {
		name     string
		detail   *config.ImageDetail
		expected responses.ResponseInputImageDetail
	}{
		{name: "nil defaults to auto", detail: nil, expected: responses.ResponseInputImageDetailAuto},
		{name: "auto", detail: testutils.Ptr(config.ImageDetailAuto), expected: responses.ResponseInputImageDetailAuto},
		{name: "low", detail: testutils.Ptr(config.ImageDetailLow), expected: responses.ResponseInputImageDetailLow},
		{name: "medium maps to high", detail: testutils.Ptr(config.ImageDetailMedium), expected: responses.ResponseInputImageDetailHigh},
		{name: "high", detail: testutils.Ptr(config.ImageDetailHigh), expected: responses.ResponseInputImageDetailHigh},
		{name: "original", detail: testutils.Ptr(config.ImageDetailOriginal), expected: responses.ResponseInputImageDetailOriginal},
		{name: "unknown falls back to auto", detail: testutils.Ptr(config.ImageDetail("unknown")), expected: responses.ResponseInputImageDetailAuto},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mapImageDetailToResponses(context.Background(), logger, tt.detail)
			assert.Equal(t, tt.expected, result)
		})
	}
}
