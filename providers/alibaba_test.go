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
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	openai "github.com/openai/openai-go/v3"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/petmal/mindtrial/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAlibaba_Run_IncompatibleResponseFormat(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := NewAlibaba(config.AlibabaClientConfig{APIKey: "test"}, nil)

	runCfg := config.RunConfig{
		Name:                    "test-run",
		Model:                   "qwen-test",
		DisableStructuredOutput: true,
		// Alibaba does not set ResponseFormat when DisableStructuredOutput is true, so no incompatibility
	}
	task := config.Task{
		Name: "t",
		Files: []config.TaskFile{
			mockTaskFile(t, "test.txt", "file://test.txt", "text/plain"), // Unsupported file type to cause early error
		},
	}
	_, err := p.Run(context.Background(), logger, runCfg, task, nil)
	require.Error(t, err) // Should error due to unsupported file type
	require.NotErrorIs(t, err, ErrIncompatibleResponseFormat)
}

// TestAlibaba_Run_DeprecatedDisableLegacyJsonMode_CompatibleWithDisabledStructuredOutput guards against a
// regression where mapping the deprecated DisableLegacyJsonMode flag to a non-nil ResponseFormat would
// incorrectly trigger ErrIncompatibleResponseFormat when combined with DisableStructuredOutput.
func TestAlibaba_Run_DeprecatedDisableLegacyJsonMode_CompatibleWithDisabledStructuredOutput(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := NewAlibaba(config.AlibabaClientConfig{APIKey: "test"}, nil)

	runCfg := config.RunConfig{
		Name:                    "test-run",
		Model:                   "qwen-test",
		DisableStructuredOutput: true,
		ModelParams: config.AlibabaModelParams{
			DisableLegacyJsonMode: utils.Ptr(true),
		},
	}
	task := config.Task{
		Name: "t",
		Files: []config.TaskFile{
			mockTaskFile(t, "test.txt", "file://test.txt", "text/plain"), // Unsupported file type to cause early error
		},
	}
	_, err := p.Run(context.Background(), logger, runCfg, task, nil)
	require.Error(t, err) // Should error due to unsupported file type
	require.NotErrorIs(t, err, ErrIncompatibleResponseFormat)
}

func TestAlibaba_FileTypeNotSupported(t *testing.T) {
	logger := testutils.NewTestLogger(t)
	p := NewAlibaba(config.AlibabaClientConfig{APIKey: "test"}, nil)

	runCfg := config.RunConfig{Name: "test-run", Model: "qwen-test"}
	task := config.Task{
		Name:  "bad_file_type",
		Files: []config.TaskFile{mockTaskFile(t, "file.txt", "file://file.txt", "text/plain")},
	}
	_, err := p.Run(context.Background(), logger, runCfg, task, nil)
	require.ErrorIs(t, err, ErrFileNotSupported)
}

func TestAlibabaCopyToOpenAIV3Params(t *testing.T) {
	buildParams := func(t *testing.T, cfg config.RunConfig) openAIV3ModelParams {
		params := openAIV3ModelParams{ExtraFields: map[string]any{}}
		if cfg.ModelParams == nil {
			return params
		}
		alibabaParams, ok := cfg.ModelParams.(config.AlibabaModelParams)
		require.True(t, ok)
		provider := &Alibaba{}
		provider.copyToOpenAIV3Params(alibabaParams, &params)
		return params
	}

	t.Run("DisableLegacyJsonMode disables ResponseFormat", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				DisableLegacyJsonMode: utils.Ptr(true),
			},
		}
		params := buildParams(t, cfg)
		require.Nil(t, params.ResponseFormat)
	})

	t.Run("TextResponseFormat sets ResponseFormat to text", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				TextResponseFormat: utils.Ptr(true),
			},
		}
		params := buildParams(t, cfg)
		require.NotNil(t, params.ResponseFormat)
		require.Equal(t, ResponseFormatText, *params.ResponseFormat)
	})

	t.Run("ResponseFormat maps modern values", func(t *testing.T) {
		for modelFormat, wantFormat := range map[config.ModelResponseFormat]ResponseFormat{
			config.ModelResponseFormatJSONSchema: ResponseFormatJSONSchema,
			config.ModelResponseFormatJSONObject: ResponseFormatJSONObject,
			config.ModelResponseFormatText:       ResponseFormatText,
		} {
			cfg := config.RunConfig{
				Name: "run",
				ModelParams: config.AlibabaModelParams{
					ResponseFormat: utils.Ptr(modelFormat),
				},
			}
			params := buildParams(t, cfg)
			require.NotNil(t, params.ResponseFormat)
			require.Equal(t, wantFormat, *params.ResponseFormat)
		}
	})

	t.Run("ResponseFormat takes precedence over deprecated properties", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				DisableLegacyJsonMode: utils.Ptr(true),
				TextResponseFormat:    utils.Ptr(true),
				ResponseFormat:        utils.Ptr(config.ModelResponseFormatJSONObject),
			},
		}
		params := buildParams(t, cfg)
		require.NotNil(t, params.ResponseFormat)
		require.Equal(t, ResponseFormatJSONObject, *params.ResponseFormat)
	})

	t.Run("numeric parameters with type conversion", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				Temperature:      utils.Ptr(float32(0.7)),
				TopP:             utils.Ptr(float32(0.9)),
				PresencePenalty:  utils.Ptr(float32(0.5)),
				FrequencyPenalty: utils.Ptr(float32(0.3)),
				MaxTokens:        utils.Ptr(int32(1000)),
				Seed:             utils.Ptr(uint32(42)),
			},
		}
		params := buildParams(t, cfg)
		// Assert float32 -> float64 conversion
		require.IsType(t, (*float64)(nil), params.Temperature)
		require.IsType(t, (*float64)(nil), params.TopP)
		require.IsType(t, (*float64)(nil), params.PresencePenalty)
		require.IsType(t, (*float64)(nil), params.FrequencyPenalty)
		require.InDelta(t, 0.7, *params.Temperature, 0.0001)
		require.InDelta(t, 0.9, *params.TopP, 0.0001)
		require.InDelta(t, 0.5, *params.PresencePenalty, 0.0001)
		require.InDelta(t, 0.3, *params.FrequencyPenalty, 0.0001)
		// Assert int32 -> int64 conversion
		require.IsType(t, (*int64)(nil), params.MaxTokens)
		require.Equal(t, int64(1000), *params.MaxTokens)
		// Assert uint32 -> int64 conversion
		require.IsType(t, (*int64)(nil), params.Seed)
		require.Equal(t, int64(42), *params.Seed)
	})

	t.Run("TextResponseFormat takes precedence over DisableLegacyJsonMode", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				DisableLegacyJsonMode: utils.Ptr(true),
				TextResponseFormat:    utils.Ptr(true),
			},
		}
		params := buildParams(t, cfg)
		require.NotNil(t, params.ResponseFormat)
		require.Equal(t, ResponseFormatText, *params.ResponseFormat)
	})

	t.Run("Stream enables streaming mode", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				Stream: true,
			},
		}
		params := buildParams(t, cfg)
		require.NotNil(t, params.Stream)
		require.True(t, *params.Stream)
	})

	t.Run("Stream disabled by default", func(t *testing.T) {
		cfg := config.RunConfig{
			Name: "run",
			ModelParams: config.AlibabaModelParams{
				Stream: false,
			},
		}
		params := buildParams(t, cfg)
		require.Nil(t, params.Stream) // false bool value should not set the pointer
	})

	t.Run("thinking parameters copy through", func(t *testing.T) {
		modelParams := config.AlibabaModelParams{
			EnableThinking:   utils.Ptr(false),
			PreserveThinking: utils.Ptr(true),
			ThinkingBudget:   utils.Ptr(int32(8192)),
		}
		params := buildParams(t, config.RunConfig{ModelParams: modelParams})
		require.Equal(t, false, params.ExtraFields["enable_thinking"])
		require.Equal(t, true, params.ExtraFields["preserve_thinking"])
		require.Equal(t, int32(8192), params.ExtraFields["thinking_budget"])
	})

	t.Run("thinking display copies through without changing other parameters", func(t *testing.T) {
		modelParams := config.AlibabaModelParams{
			ThinkingDisplay:  utils.Ptr("summarized"),
			EnableThinking:   utils.Ptr(true),
			PreserveThinking: utils.Ptr(true),
		}
		params := buildParams(t, config.RunConfig{ModelParams: modelParams})
		require.Equal(t, "summarized", params.ExtraFields["thinking_display"])
		require.Equal(t, true, params.ExtraFields["enable_thinking"])
		require.Equal(t, true, params.ExtraFields["preserve_thinking"])
	})

	t.Run("ReasoningEffort and MaxCompletionTokens copied", func(t *testing.T) {
		modelParams := config.AlibabaModelParams{
			ReasoningEffort:     utils.Ptr("xhigh"),
			MaxCompletionTokens: utils.Ptr(int32(65536)),
		}
		params := buildParams(t, config.RunConfig{ModelParams: modelParams})
		require.NotNil(t, params.ReasoningEffort)
		require.Equal(t, "xhigh", *params.ReasoningEffort)
		require.NotNil(t, params.MaxCompletionTokens)
		require.Equal(t, int64(65536), *params.MaxCompletionTokens)
	})

	t.Run("nil parameters remain nil", func(t *testing.T) {
		cfg := config.RunConfig{
			Name:        "run",
			ModelParams: config.AlibabaModelParams{},
		}
		params := buildParams(t, cfg)
		require.Nil(t, params.ResponseFormat)
		require.Nil(t, params.Temperature)
		require.Nil(t, params.TopP)
		require.Nil(t, params.PresencePenalty)
		require.Nil(t, params.FrequencyPenalty)
		require.Nil(t, params.MaxTokens)
		require.Nil(t, params.MaxCompletionTokens)
		require.Nil(t, params.ReasoningEffort)
		require.Nil(t, params.Seed)
		require.Nil(t, params.Stream)
	})
}

func TestAlibaba_Run_ThinkingDisplayRequiresReasoningPreservation(t *testing.T) {
	tests := []struct {
		name             string
		enableThinking   *bool
		preserveThinking *bool
	}{
		{
			name:             "enable-thinking is required",
			preserveThinking: utils.Ptr(true),
		},
		{
			name:           "enable-thinking must be true",
			enableThinking: utils.Ptr(false),
		},
		{
			name:           "preserve-thinking is required",
			enableThinking: utils.Ptr(true),
		},
		{
			name:             "preserve-thinking must be true",
			enableThinking:   utils.Ptr(true),
			preserveThinking: utils.Ptr(false),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := NewAlibaba(config.AlibabaClientConfig{APIKey: "test-key"}, nil)
			_, err := provider.Run(t.Context(), testutils.NewTestLogger(t), config.RunConfig{
				Name:                    "qwen-summary",
				Model:                   "qwen4-max",
				DisableStructuredOutput: true,
				ModelParams: config.AlibabaModelParams{
					ThinkingDisplay:  utils.Ptr("summarized"),
					EnableThinking:   test.enableThinking,
					PreserveThinking: test.preserveThinking,
				},
			}, config.Task{
				Name:                 "test",
				Prompt:               "Answer.",
				ResponseResultFormat: config.NewResponseFormat("text"),
			}, nil)
			require.ErrorIs(t, err, ErrInvalidModelParams)
		})
	}
}

func TestAlibaba_CompletionHandlerSelection(t *testing.T) {
	provider := NewAlibaba(config.AlibabaClientConfig{APIKey: "test-key"}, nil)

	t.Run("PreserveThinking enabled selects the reasoning-preserving handler", func(t *testing.T) {
		handler := provider.openaiProvider.NewCompletionHandler(alibabaCompletionHandlerArgs{
			PreserveThinking:       true,
			EmitReasoningSummaries: true,
		})
		require.IsType(t, &alibabaCompletionHandler{}, handler)
		require.IsType(t, &alibabaReasoningCompletionHandler{}, handler.(*alibabaCompletionHandler).CompletionHandler)
		assert.True(t, handler.(*alibabaCompletionHandler).CompletionHandler.(*alibabaReasoningCompletionHandler).emitReasoningSummaries)
	})

	t.Run("summary emission defaults to false", func(t *testing.T) {
		handler := provider.openaiProvider.NewCompletionHandler(alibabaCompletionHandlerArgs{PreserveThinking: true})
		reasoningHandler := handler.(*alibabaCompletionHandler).CompletionHandler.(*alibabaReasoningCompletionHandler)
		assert.False(t, reasoningHandler.emitReasoningSummaries)
	})

	t.Run("PreserveThinking disabled keeps the default handler", func(t *testing.T) {
		handler := provider.openaiProvider.NewCompletionHandler(alibabaCompletionHandlerArgs{PreserveThinking: false})
		require.IsType(t, &alibabaCompletionHandler{}, handler)
		require.IsType(t, &defaultCompletionHandler{}, handler.(*alibabaCompletionHandler).CompletionHandler)
	})

	t.Run("unexpected args type keeps the default handler", func(t *testing.T) {
		handler := provider.openaiProvider.NewCompletionHandler(nil)
		require.IsType(t, &alibabaCompletionHandler{}, handler)
		require.IsType(t, &defaultCompletionHandler{}, handler.(*alibabaCompletionHandler).CompletionHandler)
	})
}

func TestAlibaba_Run_SummaryModeReplaysEncryptedThinking(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprintf("streaming=%t", streaming), func(t *testing.T) {
			var mu sync.Mutex
			var requests []map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, "failed to read request", http.StatusBadRequest)
					return
				}
				var request map[string]any
				if err := json.Unmarshal(body, &request); err != nil {
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}

				mu.Lock()
				index := len(requests)
				requests = append(requests, request)
				mu.Unlock()

				toolCall := index < 2
				if streaming {
					writeAlibabaStreamResponse(t, w, index, toolCall)
					return
				}
				writeAlibabaNonStreamingResponse(t, w, index, toolCall)
			}))
			t.Cleanup(server.Close)

			tool := config.ToolConfig{
				Name:        "available-tool",
				Image:       "available-tool:latest",
				Description: "An available tool.",
				Parameters:  map[string]any{"type": "object"},
			}
			provider := NewAlibaba(config.AlibabaClientConfig{
				APIKey:   "test",
				Endpoint: server.URL,
			}, []config.ToolConfig{tool})
			task := config.Task{
				Name:                 "two tools",
				Prompt:               "Use tools twice.",
				ResponseResultFormat: config.NewResponseFormat("text"),
				ToolSelector:         &config.ToolSelector{Tools: []config.ToolSelection{{Name: tool.Name}}},
			}
			task.ResolveToolSelector(config.ToolSelector{})
			runCfg := config.RunConfig{
				Name:                    "qwen-summary",
				Model:                   "qwen4-max",
				DisableStructuredOutput: true,
				ModelParams: config.AlibabaModelParams{
					ThinkingDisplay:  utils.Ptr("summarized"),
					EnableThinking:   utils.Ptr(true),
					PreserveThinking: utils.Ptr(true),
					Stream:           streaming,
				},
			}
			logger := newSummaryRecordingLogger()

			result, err := provider.Run(t.Context(), logger, runCfg, task, nil)
			require.NoError(t, err)
			assert.Equal(t, "done", result.GetFinalAnswerContent())

			mu.Lock()
			recordedRequests := append([]map[string]any(nil), requests...)
			mu.Unlock()
			require.Len(t, recordedRequests, 3)
			for _, request := range recordedRequests {
				assert.Equal(t, "summarized", request["thinking_display"])
				assert.Equal(t, true, request["enable_thinking"])
				assert.Equal(t, true, request["preserve_thinking"])
			}

			secondMessages := recordedRequests[1]["messages"].([]any)
			secondAssistant := lastAlibabaAssistantMessage(t, secondMessages)
			assert.Equal(t, "summary-1", secondAssistant["reasoning_content"])
			assert.Equal(t, "cipher-1", secondAssistant["encrypted_content"])

			thirdMessages := recordedRequests[2]["messages"].([]any)
			assistantMessages := alibabaAssistantMessages(t, thirdMessages)
			require.Len(t, assistantMessages, 2)
			assert.Equal(t, "cipher-1", assistantMessages[0]["encrypted_content"])
			assert.Equal(t, "cipher-2", assistantMessages[1]["encrypted_content"])
			assert.Equal(t, "summary-2", assistantMessages[1]["reasoning_content"])

			summaries := logger.infoMessages()
			require.Len(t, summaries, 3)
			assert.Contains(t, summaries[0], "thought summary: turn 1 summary 0: summary-1")
			assert.Contains(t, summaries[1], "thought summary: turn 2 summary 0: summary-2")
			assert.Contains(t, summaries[2], "thought summary: turn 3 summary 0: summary-3")
			for _, summary := range summaries {
				assert.NotContains(t, summary, "cipher-")
			}
		})
	}
}

func writeAlibabaNonStreamingResponse(t *testing.T, w http.ResponseWriter, index int, toolCall bool) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if toolCall {
		_, err := fmt.Fprintf(w, `{
			"id":"chatcmpl-%d",
			"object":"chat.completion",
			"created":0,
			"model":"qwen4-max",
			"choices":[{
				"index":0,
				"finish_reason":"tool_calls",
				"message":{
					"role":"assistant",
					"content":"",
					"reasoning_content":"summary-%d",
					"encrypted_content":"cipher-%d",
					"tool_calls":[{
						"id":"call-%d",
						"type":"function",
						"function":{"name":"unknown-tool","arguments":"{}"}
					}]
				}
			}],
			"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}
		}`, index+1, index+1, index+1, index+1)
		require.NoError(t, err)
		return
	}
	_, err := io.WriteString(w, `{
		"id":"chatcmpl-final",
		"object":"chat.completion",
		"created":0,
		"model":"qwen4-max",
		"choices":[{
			"index":0,
			"finish_reason":"stop",
			"message":{
				"role":"assistant",
				"content":"done",
				"reasoning_content":"summary-3",
				"encrypted_content":"cipher-3"
			}
		}],
		"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}
	}`)
	require.NoError(t, err)
}

func writeAlibabaStreamResponse(t *testing.T, w http.ResponseWriter, index int, toolCall bool) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	turn := index + 1
	chunks := []string{
		fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"summary-%d"},"finish_reason":null}]}`, turn, turn),
		fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{"encrypted_content":"cipher-%d"},"finish_reason":null}]}`, turn, turn),
	}
	if toolCall {
		chunks = append(chunks,
			fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"unknown-tool","arguments":"{}"}}]},"finish_reason":null}]}`, turn, turn),
			fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, turn),
		)
	} else {
		chunks = append(chunks,
			fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{"content":"done"},"finish_reason":null}]}`, turn),
			fmt.Sprintf(`{"id":"chatcmpl-%d","object":"chat.completion.chunk","created":0,"model":"qwen4-max","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, turn),
		)
	}
	for _, chunk := range chunks {
		_, err := fmt.Fprintf(w, "data: %s\n\n", chunk)
		require.NoError(t, err)
	}
	_, err := io.WriteString(w, "data: [DONE]\n\n")
	require.NoError(t, err)
}

func alibabaAssistantMessages(t *testing.T, messages []any) []map[string]any {
	t.Helper()
	var assistants []map[string]any
	for _, raw := range messages {
		message, ok := raw.(map[string]any)
		require.True(t, ok)
		if message["role"] == "assistant" {
			assistants = append(assistants, message)
		}
	}
	return assistants
}

func lastAlibabaAssistantMessage(t *testing.T, messages []any) map[string]any {
	t.Helper()
	assistants := alibabaAssistantMessages(t, messages)
	require.NotEmpty(t, assistants)
	return assistants[len(assistants)-1]
}

func TestAlibabaCompletionHandler_InputCacheTokens(t *testing.T) {
	tests := []struct {
		name      string
		usageJSON string
		write     *int64
		read      *int64
	}{
		{name: "omitted", usageJSON: `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}`},
		{name: "read only, no explicit cache creation", usageJSON: `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":7}}`, read: testutils.Ptr(int64(7))},
		{name: "read and write reported", usageJSON: `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":4,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":6}}}`, write: testutils.Ptr(int64(6)), read: testutils.Ptr(int64(4))},
		{name: "cache_creation object without the sibling field is absent", usageJSON: `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":4,"cache_creation":{"ephemeral_5m_input_tokens":6}}}`, read: testutils.Ptr(int64(4))},
		{name: "top-level cached_tokens is ignored", usageJSON: `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"cached_tokens":9,"prompt_tokens_details":{"cached_tokens":4}}`, read: testutils.Ptr(int64(4))},
	}

	// A top-level cached_tokens must be ignored so cache accounting does not
	// depend on preserve-thinking or the selected completion handler.
	wrapped := map[string]CompletionHandler{
		"default handler":   &defaultCompletionHandler{},
		"reasoning handler": &alibabaReasoningCompletionHandler{},
	}
	for wrappedName, base := range wrapped {
		handler := &alibabaCompletionHandler{CompletionHandler: base}
		for _, test := range tests {
			t.Run(fmt.Sprintf("%s/%s", wrappedName, test.name), func(t *testing.T) {
				var usage openai.CompletionUsage
				require.NoError(t, json.Unmarshal([]byte(test.usageJSON), &usage))
				write, read := handler.InputCacheTokens(usage)
				require.Equal(t, test.write, write)
				require.Equal(t, test.read, read)
			})
		}
	}
}
