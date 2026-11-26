// Copyright (C) 2026 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	"github.com/petmal/mindtrial/pkg/logging"
	xai "github.com/petmal/mindtrial/pkg/xai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedLog struct {
	level   slog.Level
	message string
}

type summaryRecordingLogger struct {
	records *[]recordedLog
	prefix  string
}

func newSummaryRecordingLogger() *summaryRecordingLogger {
	records := []recordedLog{}
	return &summaryRecordingLogger{records: &records}
}

func (l *summaryRecordingLogger) Message(_ context.Context, level slog.Level, message string, args ...any) {
	*l.records = append(*l.records, recordedLog{
		level:   level,
		message: l.prefix + fmt.Sprintf(message, args...),
	})
}

func (l *summaryRecordingLogger) Error(ctx context.Context, level slog.Level, err error, message string, args ...any) {
	l.Message(ctx, level, message+": %v", append(args, err)...)
}

func (l *summaryRecordingLogger) WithContext(prefix string) logging.Logger {
	return &summaryRecordingLogger{
		records: l.records,
		prefix:  l.prefix + prefix,
	}
}

func (l *summaryRecordingLogger) infoMessages() []string {
	var messages []string
	for _, record := range *l.records {
		if record.level == logging.LevelInfo {
			messages = append(messages, record.message)
		}
	}
	return messages
}

func TestLogReasoningSummaries(t *testing.T) {
	logger := newSummaryRecordingLogger()
	logReasoningSummaries(t.Context(), logger, 3, []string{"first", "", " \n", "second"})

	assert.Equal(t, []string{
		"thought summary: turn 3 summary 0: first",
		"thought summary: turn 3 summary 3: second",
	}, logger.infoMessages())
}

func TestOpenAIResponseReasoningSummaries(t *testing.T) {
	var response responses.Response
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"resp-1",
		"object":"response",
		"status":"completed",
		"output":[
			{"id":"rs-1","type":"reasoning","status":"completed","summary":[
				{"type":"summary_text","text":"first summary"},
				{"type":"summary_text","text":""}
			]},
			{"id":"msg-1","type":"message","status":"completed","role":"assistant","content":[]},
			{"id":"rs-2","type":"reasoning","status":"completed","summary":[
				{"type":"summary_text","text":"second summary"}
			]}
		]
	}`), &response))

	assert.Equal(t, []string{"first summary", "", "second summary"}, (&openAIResponsesProvider{}).reasoningSummaries(&response))
}

func TestAnthropicThinkingSummaries(t *testing.T) {
	var response anthropic.Message
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"msg-1",
		"type":"message",
		"role":"assistant",
		"model":"claude-test",
		"content":[
			{"type":"thinking","thinking":"summary one","signature":"encrypted-one"},
			{"type":"text","text":"answer"},
			{"type":"thinking","thinking":"","signature":"encrypted-two"}
		],
		"stop_reason":"end_turn",
		"stop_sequence":null,
		"usage":{"input_tokens":1,"output_tokens":2}
	}`), &response))

	assert.Equal(t, []string{"summary one", ""}, (&Anthropic{}).thinkingSummaries(&response))
}

func TestOpenRouterReasoningSummaries(t *testing.T) {
	ctx := context.Background()
	logger := newSummaryRecordingLogger()
	handler := &openRouterCompletionHandler{}
	var completion openai.ChatCompletion
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"chatcmpl-1",
		"object":"chat.completion",
		"created":0,
		"model":"test",
		"choices":[{
			"index":0,
			"finish_reason":"stop",
			"message":{
				"role":"assistant",
				"content":"answer",
				"reasoning":"raw reasoning must not be logged",
				"reasoning_details":[
					{"type":"reasoning.text","text":"raw detail must not be logged"},
					{"type":"reasoning.summary","summary":"display summary"},
					{"type":"reasoning.encrypted","data":"ciphertext must not be logged"},
					{"type":"reasoning.summary","summary":""}
				]
			}
		}]
	}`), &completion))

	assert.Equal(t, []string{"display summary", ""}, handler.ReasoningSummaries(ctx, logger, completion))
}

func TestOpenRouterReasoningSummariesAfterStreaming(t *testing.T) {
	ctx := context.Background()
	logger := newSummaryRecordingLogger()
	handler := &openRouterCompletionHandler{}
	for _, raw := range []string{
		`{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.summary","summary":"display "}]}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.summary","summary":"summary"}]}}]}`,
		`{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.encrypted","data":"cipher"}]}}]}`,
	} {
		var chunk openai.ChatCompletionChunk
		require.NoError(t, json.Unmarshal([]byte(raw), &chunk))
		require.True(t, handler.AddChunk(ctx, logger, chunk))
	}

	assert.Equal(t, []string{"display summary"}, handler.ReasoningSummaries(ctx, logger, *handler.Result()))
}

func TestXAIReasoningSummaries(t *testing.T) {
	var response xaiModelResponse
	require.NoError(t, json.Unmarshal([]byte(`{
		"id":"resp-1",
		"status":"completed",
		"output":[
			{"id":"rs-1","type":"reasoning","status":"completed","summary":[
				{"type":"summary_text","text":"official summary"},
				{"type":"summary_text","text":""}
			],"content":[{"type":"reasoning_text","text":"raw reasoning"}],"encrypted_content":"cipher"},
			{"id":"msg-1","type":"message","status":"completed","role":"assistant","content":[]}
		]
	}`), &response))

	assert.Equal(t, []string{"official summary", ""}, (&XAI{}).reasoningSummaries(&response))
	require.NotNil(t, response.Output[0].Reasoning)
	assert.Equal(t, "raw reasoning", response.Output[0].Reasoning.Content[0].Text)
	assert.Equal(t, "cipher", response.Output[0].Reasoning.GetEncryptedContent())
}

func TestAlibabaReasoningSummaryExtraction(t *testing.T) {
	ctx := context.Background()
	logger := newSummaryRecordingLogger()

	t.Run("non-streaming summary only", func(t *testing.T) {
		handler := &alibabaReasoningCompletionHandler{emitReasoningSummaries: true}
		var response openai.ChatCompletion
		require.NoError(t, json.Unmarshal([]byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"content":"answer",
					"reasoning_content":"display summary",
					"encrypted_content":"cipher"
				}
			}]
		}`), &response))

		assert.Equal(t, []string{"display summary"}, handler.ReasoningSummaries(ctx, logger, response))
	})

	t.Run("fully accumulated streaming summary", func(t *testing.T) {
		handler := &alibabaReasoningCompletionHandler{emitReasoningSummaries: true}
		for _, raw := range []string{
			`{"choices":[{"index":0,"delta":{"reasoning_content":"display "}}]}`,
			`{"choices":[{"index":0,"delta":{"encrypted_content":"cipher"}}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"summary"}}]}`,
		} {
			var chunk openai.ChatCompletionChunk
			require.NoError(t, json.Unmarshal([]byte(raw), &chunk))
			require.True(t, handler.AddChunk(ctx, logger, chunk))
		}

		assert.Equal(t, []string{"display summary"}, handler.ReasoningSummaries(ctx, logger, *handler.Result()))
		require.NotNil(t, handler.encryptedContent)
		assert.Equal(t, "cipher", *handler.encryptedContent)
	})

	t.Run("preservation without summary mode does not expose reasoning", func(t *testing.T) {
		handler := &alibabaReasoningCompletionHandler{}
		var response openai.ChatCompletion
		require.NoError(t, json.Unmarshal([]byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"content":"answer",
					"reasoning_content":"raw reasoning",
					"encrypted_content":"cipher"
				}
			}]
		}`), &response))

		assert.Empty(t, handler.ReasoningSummaries(ctx, logger, response))
		param := handler.ToParam(ctx, logger, response.Choices[0].Message)
		raw, err := json.Marshal(param)
		require.NoError(t, err)
		var message map[string]any
		require.NoError(t, json.Unmarshal(raw, &message))
		assert.Equal(t, "raw reasoning", message[reasoningContentKey])
		assert.Equal(t, "cipher", message[encryptedContentKey])
	})
}

func TestXAIReasoningSummaryTypeIsOfficial(t *testing.T) {
	reasoning := xai.NewReasoning(
		[]xai.SummaryText{*xai.NewSummaryText("summary", "summary_text")},
		"reasoning",
	)
	response := &xaiModelResponse{
		Output: []xaiOutputItem{{Type: xaiOutputItemTypeReasoning, Reasoning: reasoning}},
	}
	assert.Equal(t, []string{"summary"}, (&XAI{}).reasoningSummaries(response))
}
