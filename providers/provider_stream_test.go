// Copyright (C) 2026 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package providers

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatStreamUsage(t *testing.T) {
	const (
		answer  = `{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}`
		partial = `{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"tool","arguments":"{"}}]}}`
		qwen    = `{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":0,"cache_creation_input_tokens":2},"completion_tokens_details":{"reasoning_tokens":3}}`
		kimi    = `{"prompt_tokens":10,"completion_tokens":4,"cached_tokens":5}`
		failure = `{"id":"a","error":{"message":"boom"}}`
	)
	qwenUsage := Usage{
		InputTokens:           testutils.Ptr(int64(10)),
		OutputTokens:          testutils.Ptr(int64(4)),
		InputCacheReadTokens:  testutils.Ptr(int64(0)),
		InputCacheWriteTokens: testutils.Ptr(int64(2)),
		ReasoningTokens:       testutils.Ptr(int64(3)),
	}
	kimiUsage := Usage{
		InputTokens:          testutils.Ptr(int64(10)),
		OutputTokens:         testutils.Ptr(int64(4)),
		InputCacheReadTokens: testutils.Ptr(int64(5)),
	}
	for _, tt := range []struct {
		name        string
		alibaba     bool
		choice      string
		initial     string
		tail        string
		tailID      string
		tailChoices string
		extra       string // raw chunk sent after the tail
		want        Usage
		wantErr     []error
		interrupted bool
		missing     string
	}{
		{name: "usage without choices", alibaba: true, choice: answer, initial: "null", tail: qwen, want: qwenUsage},
		{name: "repeated totals", choice: answer, initial: kimi, tail: kimi, want: kimiUsage},
		{name: "legacy cache on choice", choice: answer, initial: kimi, want: kimiUsage},
		{name: "missing usage", choice: answer, initial: "null", missing: "input,output,cache_read"},
		{name: "missing cache", choice: answer, initial: `{"prompt_tokens":10,"completion_tokens":4}`, want: Usage{InputTokens: kimiUsage.InputTokens, OutputTokens: kimiUsage.OutputTokens}, missing: "cache_read"},
		{name: "usage on unfinished choice", choice: answer, initial: "null", tail: kimi, tailChoices: `{"index":0,"delta":{}}`, want: kimiUsage},
		{name: "unrelated usage", choice: answer, initial: "null", tail: kimi, tailID: "b", interrupted: true, missing: "input,output,cache_read"},
		{name: "rejected choice with matching ID", choice: answer, initial: "null", tail: kimi, tailChoices: `{"index":-1,"delta":{}}`, want: kimiUsage, interrupted: true},
		{name: "interrupted tool arguments", choice: partial, initial: kimi, want: kimiUsage, interrupted: true},
		{name: "no choices", initial: kimi, want: kimiUsage, wantErr: []error{ErrNoResponseCandidates, ErrRetryable}},
		{name: "error chunk", choice: partial, initial: kimi, extra: failure, want: kimiUsage, wantErr: []error{ErrGenerateResponse}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := fmt.Sprintf(`data: {"id":"a","choices":[%s],"usage":%s}`+"\n\n", tt.choice, tt.initial)
			if tt.tail != "" {
				body += fmt.Sprintf(`data: {"id":%q,"choices":[%s],"usage":%s}`+"\n\n", cmp.Or(tt.tailID, "a"), tt.tailChoices, tt.tail)
			}
			if tt.extra != "" {
				body += "data: " + tt.extra + "\n\n"
			}
			if !tt.interrupted {
				body += "data: [DONE]\n\n"
			}
			url := singleProviderResponse(t, http.StatusOK, "text/event-stream", body)
			var provider Provider
			cfg := config.RunConfig{DisableStructuredOutput: true}
			if tt.alibaba {
				provider = NewAlibaba(config.AlibabaClientConfig{
					APIKey:   "test",
					Endpoint: url,
				}, nil)
				cfg.Model = "qwen"
				cfg.ModelParams = config.AlibabaModelParams{Stream: true}
			} else {
				provider = NewMoonshotAI(config.MoonshotAIClientConfig{
					APIKey:   "test",
					Endpoint: url,
				}, nil)
				cfg.Model = "kimi"
				cfg.ModelParams = config.MoonshotAIModelParams{Stream: true}
			}
			logger := newSummaryRecordingLogger()
			result, err := provider.Run(t.Context(), logger, cfg, config.Task{Prompt: "test"}, nil)
			if tt.missing != "" {
				assert.Contains(t, *logger.records, recordedLog{
					level:   logging.LevelDebug,
					message: fmt.Sprintf("stream usage turn=1 interrupted=%t missing=%q", tt.interrupted, tt.missing),
				})
			}
			switch {
			case tt.interrupted:
				require.ErrorIs(t, err, ErrStreamResponse)
				require.ErrorIs(t, err, ErrRetryable)
				assert.Empty(t, result.GetToolCalls())
			case tt.wantErr != nil:
				require.Error(t, err)
				for _, want := range tt.wantErr {
					require.ErrorIs(t, err, want)
				}
				assert.Empty(t, result.GetToolCalls())
			default:
				require.NoError(t, err)
				assert.Equal(t, "done", result.GetFinalAnswerContent())
			}
			got := result.GetUsage()
			assert.Equal(t, tt.want.InputTokens, got.InputTokens)
			assert.Equal(t, tt.want.OutputTokens, got.OutputTokens)
			assert.Equal(t, tt.want.InputCacheReadTokens, got.InputCacheReadTokens)
			assert.Equal(t, tt.want.InputCacheWriteTokens, got.InputCacheWriteTokens)
			assert.Equal(t, tt.want.ReasoningTokens, got.ReasoningTokens)
		})
	}
}

// Failures that are not stream interruptions.
func TestChatRunFailure(t *testing.T) {
	for _, tt := range []struct {
		name      string
		stream    bool
		status    int
		body      string
		wantErr   error
		retryable bool
		accounted bool // a turn was recorded in the usage accounting
	}{
		{name: "rejected stream request", stream: true, status: http.StatusTooManyRequests, body: `{"error":{"message":"busy"}}`, wantErr: ErrGenerateResponse, retryable: true},
		{name: "no choices", status: http.StatusOK, body: `{"id":"a","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}`, wantErr: ErrNoResponseCandidates, accounted: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url := singleProviderResponse(t, tt.status, "application/json", tt.body)
			provider := NewMoonshotAI(config.MoonshotAIClientConfig{
				APIKey:   "test",
				Endpoint: url,
			}, nil)
			cfg := config.RunConfig{
				Model:                   "kimi",
				DisableStructuredOutput: true,
				ModelParams:             config.MoonshotAIModelParams{Stream: tt.stream},
			}
			result, err := provider.Run(t.Context(), testutils.NewTestLogger(t), cfg, config.Task{Prompt: "test"}, nil)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.retryable, errors.Is(err, ErrRetryable))
			assert.Equal(t, tt.accounted, result.GetUsage().InputTokenAccounting != "")
		})
	}
}

// A second request would be an implicit retry or an unintended conversation turn.
func singleProviderResponse(t *testing.T, status int, contentType string, body string) string {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(func() {
		server.Close()
		assert.Equal(t, int32(1), calls.Load())
	})
	return server.URL
}

func TestAnthropicStreamCompletion(t *testing.T) {
	event := func(name string, fields string) string {
		return fmt.Sprintf("event: %s\ndata: {\"type\":%q%s}\n\n", name, name, fields)
	}
	start := event("message_start", `,"message":{"role":"assistant","usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":0}}`) +
		event("content_block_start", `,"index":0,"content_block":{"type":"text","text":"{"}`) +
		event("content_block_stop", `,"index":0`) +
		event("content_block_start", `,"index":1,"content_block":{"type":"text","text":"{\"final_answer\":"}`) +
		event("content_block_delta", `,"index":1,"delta":{"type":"text_delta","text":"\"done\"}"}`) +
		event("content_block_stop", `,"index":1`)
	delta := event("message_delta", `,"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}`)
	cacheDelta := func(value string) string {
		return event("message_delta", `,"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4,"cache_creation_input_tokens":`+value+`}`)
	}
	stop := event("message_stop", "")
	refusal := event("message_delta", `,"delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"no"}},"usage":{"output_tokens":4}`)
	for _, tt := range []struct {
		name       string
		tail       string
		output     int64
		cacheWrite *int64
		complete   bool
		wantStop   string
	}{
		{name: "complete", tail: delta + stop, output: 4, complete: true},
		{name: "error after message_stop", tail: delta + stop + event("error", `,"error":{"type":"overloaded_error","message":"busy"}`), output: 4, complete: true},
		{name: "missing message_stop", tail: delta, output: 4},
		{name: "zero first reported in delta", tail: cacheDelta("0"), output: 4, cacheWrite: testutils.Ptr(int64(0))},
		{name: "count first reported in delta", tail: cacheDelta("7"), output: 4, cacheWrite: testutils.Ptr(int64(7))},
		{name: "null counter in delta", tail: cacheDelta("null"), output: 4},
		{name: "missing stop reason", tail: stop, output: 1},
		{name: "refusal details in delta", tail: refusal + stop, output: 4, wantStop: "refusal"},
		{name: "refusal before disconnect", tail: refusal, output: 4, wantStop: "refusal"},
		{name: "limit before disconnect", tail: event("message_delta", `,"delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":4}`), output: 4, wantStop: "max_tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := runClaudeFixture(t, http.StatusOK, start+tt.tail, false, config.AnthropicModelParams{Stream: true})
			usage := result.GetUsage()
			assert.Equal(t, testutils.Ptr(int64(10)), usage.InputTokens)
			assert.Equal(t, &tt.output, usage.OutputTokens)
			assert.Equal(t, testutils.Ptr(int64(0)), usage.InputCacheReadTokens)
			if tt.wantStop != "" {
				var failure *ErrNoActionableContent
				require.ErrorAs(t, err, &failure)
				require.NotErrorIs(t, err, ErrRetryable)
				assert.Nil(t, result.GetFinalAnswerContent())
				assert.Equal(t, tt.wantStop, string(failure.StopReason))
				if tt.wantStop == "refusal" {
					details, ok := failure.StopDetails.(anthropic.RefusalStopDetails)
					require.True(t, ok)
					assert.Equal(t, "cyber", string(details.Category))
				}
				return
			}
			if !tt.complete {
				require.ErrorIs(t, err, ErrStreamResponse)
				require.ErrorIs(t, err, ErrRetryable)
				assert.Equal(t, tt.cacheWrite, usage.InputCacheWriteTokens)
				assert.Nil(t, result.GetFinalAnswerContent())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "done", result.GetFinalAnswerContent())
		})
	}
}
