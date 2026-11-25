// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package runners

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/petmal/mindtrial/pkg/utils"
	"github.com/petmal/mindtrial/providers"
	"github.com/petmal/mindtrial/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPopulateErrorDetails(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		expects map[string][]string
	}{
		{
			name: "unmarshal response includes stop reason and raw response",
			err: providers.NewErrUnmarshalResponse(
				errors.ErrUnsupported,
				[]byte("{not-json}"),
				[]byte("length"),
			),
			expects: map[string][]string{
				"Stop Reason":  {"length"},
				"Raw Response": {"{not-json}"},
			},
		},
		{
			name: "no actionable content includes stop reason",
			err:  providers.NewErrNoActionableContent([]byte("max_tokens"), nil),
			expects: map[string][]string{
				"Stop Reason": {"max_tokens"},
			},
		},
		{
			name: "no actionable content includes stop reason and stop details",
			err:  providers.NewErrNoActionableContent([]byte("refusal"), map[string]string{"category": "content_policy", "type": "refusal"}),
			expects: map[string][]string{
				"Stop Reason":  {"refusal"},
				"Stop Details": {"{", `  "category": "content_policy",`, `  "type": "refusal"`, "}"},
			},
		},
		{
			name: "api error includes response body",
			err: providers.NewErrAPIResponse(
				errors.ErrUnsupported,
				[]byte("{\"error\":\"invalid\"}"),
			),
			expects: map[string][]string{
				"HTTP Response": {"{\"error\":\"invalid\"}"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errorDetails := &ErrorDetails{}

			populateErrorDetails(errorDetails, tt.err)

			require.NotNil(t, errorDetails.Details)
			assert.Equal(t, tt.expects, errorDetails.Details)
		})
	}
}

func TestRunnerRun(t *testing.T) {
	expectedUsage := TokenUsage{
		InputTokens:  testutils.Ptr(int64(8200209999917998)),
		OutputTokens: nil,
	}
	schemaValidationSchema := map[string]interface{}{"type": "string", "const": "hello"}
	var schemaValidationErrLines []string
	if err := utils.ValidateAgainstSchema(schemaValidationSchema, "world"); err != nil {
		schemaValidationErrLines = utils.SplitLines(err.Error())
	}
	schemaValidationExpectedAnswer := [][]string{utils.ToLines(schemaValidationSchema)}

	type args struct {
		ctx   context.Context
		tasks []config.Task
	}
	tests := []struct {
		name    string
		r       Runner
		args    args
		want    Results
		wantErr bool
	}{
		{
			name: "test results states",
			r:    createMockRunner(t),
			args: args{
				context.Background(),
				[]config.Task{
					{
						Name:           "success",
						ExpectedResult: utils.NewValueSet("Provident quas tenetur repellat deserunt ut neque culpa."),
					},
					{
						Name:           "failure",
						ExpectedResult: utils.NewValueSet("Aperiam assumenda id provident ratione eos molestiae."),
					},
					{
						Name:           "error",
						ExpectedResult: utils.NewValueSet("Doloribus quis incidunt velit quia."),
					},
					{
						Name:           "failure",
						ExpectedResult: utils.NewValueSet("Veritatis aliquid accusantium dolore voluptate optio dolor."),
					},
					{
						Name:           "success",
						ExpectedResult: utils.NewValueSet("Omnis omnis ea quia et ut est."),
					},
					{
						Name:           "not_supported",
						ExpectedResult: utils.NewValueSet("Unde accusantium sit et enim temporibus qui distinctio assumenda."),
					},
					{
						Name:           "failure",
						ExpectedResult: utils.NewValueSet("rerum nam illo", "dolore praesentium non"),
						ValidationRules: &config.ValidationRules{
							Judge: config.JudgeSelector{
								Enabled: testutils.Ptr(true),
								Name:    testutils.Ptr("test-judge"),
								Variant: testutils.Ptr("judge_evaluation"),
							},
						},
					},
					{
						Name:           "success",
						ExpectedResult: utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
						ValidationRules: &config.ValidationRules{
							Judge: config.JudgeSelector{
								Enabled: testutils.Ptr(true),
								Name:    testutils.Ptr("test-judge"),
								Variant: testutils.Ptr("judge_evaluation"),
							},
						},
					},
				},
			},
			want: Results{
				"mock provider 1": []RunResult{
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "provident quas tenetur repellat deserunt ut neque culpa.",
						Want:      utils.NewValueSet("provident quas tenetur repellat deserunt ut neque culpa."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock success"},
								ActualAnswer:   []string{"Provident quas tenetur repellat deserunt ut neque culpa."},
								ExpectedAnswer: [][]string{{"Provident quas tenetur repellat deserunt ut neque culpa."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Failure,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "facere aperiam recusandae totam magnam nulla corrupti.",
						Want:      utils.NewValueSet("aperiam assumenda id provident ratione eos molestiae."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock failure"},
								ActualAnswer:   []string{"Facere aperiam recusandae totam magnam nulla corrupti."},
								ExpectedAnswer: [][]string{{"Aperiam assumenda id provident ratione eos molestiae."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response does not match any of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Error,
						Task:      "error",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "mock error",
						Want:      utils.NewValueSet("doloribus quis incidunt velit quia."),
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Execution Error",
								Message:   "mock error",
								Usage:     expectedUsage,
								ToolUsage: map[string]ToolUsage{},
							},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Failure,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "facere aperiam recusandae totam magnam nulla corrupti.",
						Want:      utils.NewValueSet("veritatis aliquid accusantium dolore voluptate optio dolor."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock failure"},
								ActualAnswer:   []string{"Facere aperiam recusandae totam magnam nulla corrupti."},
								ExpectedAnswer: [][]string{{"Veritatis aliquid accusantium dolore voluptate optio dolor."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response does not match any of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "omnis omnis ea quia et ut est.",
						Want:      utils.NewValueSet("omnis omnis ea quia et ut est."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock success"},
								ActualAnswer:   []string{"Omnis omnis ea quia et ut est."},
								ExpectedAnswer: [][]string{{"Omnis omnis ea quia et ut est."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      NotSupported,
						Task:      "not_supported",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "feature not supported by provider: mock not supported",
						Want:      utils.NewValueSet("unde accusantium sit et enim temporibus qui distinctio assumenda."),
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Feature Not Supported",
								Message:   "feature not supported by provider: mock not supported",
								Usage:     expectedUsage,
								ToolUsage: map[string]ToolUsage{},
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Failure,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "Facere aperiam recusandae totam magnam nulla corrupti.",
						Want:      utils.NewValueSet("rerum nam illo", "dolore praesentium non"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock failure"},
								ActualAnswer:   []string{"Facere aperiam recusandae totam magnam nulla corrupti."},
								ExpectedAnswer: [][]string{{"rerum nam illo"}, {"dolore praesentium non"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is not semantically equivalent to any of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": false},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "mock",
						RunConfig: RunConfigSnapshot{Name: "mock", Model: "microchip", MaxRequestsPerMinute: 50},
						Got:       "corporis et ipsa",
						Want:      utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock success"},
								ActualAnswer:   []string{"corporis et ipsa"},
								ExpectedAnswer: [][]string{{"corporis et ipsa"}, {"nesciunt sed quia"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "provident quas tenetur repellat deserunt ut neque culpa.",
						Want:      utils.NewValueSet("provident quas tenetur repellat deserunt ut neque culpa."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Provident quas tenetur repellat deserunt ut neque culpa."},
								ExpectedAnswer: [][]string{{"Provident quas tenetur repellat deserunt ut neque culpa."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "aperiam assumenda id provident ratione eos molestiae.",
						Want:      utils.NewValueSet("aperiam assumenda id provident ratione eos molestiae."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Aperiam assumenda id provident ratione eos molestiae."},
								ExpectedAnswer: [][]string{{"Aperiam assumenda id provident ratione eos molestiae."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "error",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "doloribus quis incidunt velit quia.",
						Want:      utils.NewValueSet("doloribus quis incidunt velit quia."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "error",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Doloribus quis incidunt velit quia."},
								ExpectedAnswer: [][]string{{"Doloribus quis incidunt velit quia."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "veritatis aliquid accusantium dolore voluptate optio dolor.",
						Want:      utils.NewValueSet("veritatis aliquid accusantium dolore voluptate optio dolor."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Veritatis aliquid accusantium dolore voluptate optio dolor."},
								ExpectedAnswer: [][]string{{"Veritatis aliquid accusantium dolore voluptate optio dolor."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "omnis omnis ea quia et ut est.",
						Want:      utils.NewValueSet("omnis omnis ea quia et ut est."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Omnis omnis ea quia et ut est."},
								ExpectedAnswer: [][]string{{"Omnis omnis ea quia et ut est."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "not_supported",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "unde accusantium sit et enim temporibus qui distinctio assumenda.",
						Want:      utils.NewValueSet("unde accusantium sit et enim temporibus qui distinctio assumenda."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "not_supported",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Unde accusantium sit et enim temporibus qui distinctio assumenda."},
								ExpectedAnswer: [][]string{{"Unde accusantium sit et enim temporibus qui distinctio assumenda."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "rerum nam illo",
						Want:      utils.NewValueSet("rerum nam illo", "dolore praesentium non"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"rerum nam illo"},
								ExpectedAnswer: [][]string{{"rerum nam illo"}, {"dolore praesentium non"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 1",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "corporis et ipsa",
						Want:      utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"corporis et ipsa"},
								ExpectedAnswer: [][]string{{"corporis et ipsa"}, {"nesciunt sed quia"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
				},
				"mock provider 2": []RunResult{
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "provident quas tenetur repellat deserunt ut neque culpa.",
						Want:      utils.NewValueSet("provident quas tenetur repellat deserunt ut neque culpa."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Provident quas tenetur repellat deserunt ut neque culpa."},
								ExpectedAnswer: [][]string{{"Provident quas tenetur repellat deserunt ut neque culpa."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "aperiam assumenda id provident ratione eos molestiae.",
						Want:      utils.NewValueSet("aperiam assumenda id provident ratione eos molestiae."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Aperiam assumenda id provident ratione eos molestiae."},
								ExpectedAnswer: [][]string{{"Aperiam assumenda id provident ratione eos molestiae."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "error",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "doloribus quis incidunt velit quia.",
						Want:      utils.NewValueSet("doloribus quis incidunt velit quia."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "error",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Doloribus quis incidunt velit quia."},
								ExpectedAnswer: [][]string{{"Doloribus quis incidunt velit quia."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "veritatis aliquid accusantium dolore voluptate optio dolor.",
						Want:      utils.NewValueSet("veritatis aliquid accusantium dolore voluptate optio dolor."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Veritatis aliquid accusantium dolore voluptate optio dolor."},
								ExpectedAnswer: [][]string{{"Veritatis aliquid accusantium dolore voluptate optio dolor."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "omnis omnis ea quia et ut est.",
						Want:      utils.NewValueSet("omnis omnis ea quia et ut est."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Omnis omnis ea quia et ut est."},
								ExpectedAnswer: [][]string{{"Omnis omnis ea quia et ut est."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "not_supported",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "unde accusantium sit et enim temporibus qui distinctio assumenda.",
						Want:      utils.NewValueSet("unde accusantium sit et enim temporibus qui distinctio assumenda."),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "not_supported",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"Unde accusantium sit et enim temporibus qui distinctio assumenda."},
								ExpectedAnswer: [][]string{{"Unde accusantium sit et enim temporibus qui distinctio assumenda."}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "failure",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "rerum nam illo",
						Want:      utils.NewValueSet("rerum nam illo", "dolore praesentium non"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "failure",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"rerum nam illo"},
								ExpectedAnswer: [][]string{{"rerum nam illo"}, {"dolore praesentium non"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "success",
						Provider:  "mock provider 2",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", Model: "parsing"},
						Got:       "corporis et ipsa",
						Want:      utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "success",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"corporis et ipsa"},
								ExpectedAnswer: [][]string{{"corporis et ipsa"}, {"nesciunt sed quia"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
				},
			},
			wantErr: false,
		},
		{
			name: "test judge evaluation error",
			r: createMockRunnerFromConfig(t, []config.ProviderConfig{
				{
					Name: "mock provider 1",
					Runs: []config.RunConfig{
						{
							Name:  "custom", // uses task name as final answer from mock run
							Model: "custom-model",
						},
					},
				},
			}, []config.JudgeConfig{
				{
					Name: "test-judge",
					Provider: config.ProviderConfig{
						Name: "mock",
						Runs: []config.RunConfig{
							{
								Name:  "judge_evaluation",
								Model: "judge-model-default",
							},
						},
					},
				},
			}, nil, zerolog.Nop()),
			args: args{
				context.Background(),
				[]config.Task{
					{
						Name:           "error", // returned as final answer, causing judge to fail
						ExpectedResult: utils.NewValueSet("Expected answer"),
						ValidationRules: &config.ValidationRules{
							Judge: config.JudgeSelector{
								Enabled: testutils.Ptr(true),
								Name:    testutils.Ptr("test-judge"),
								Variant: testutils.Ptr("judge_evaluation"),
							},
						},
					},
				},
			},
			want: Results{
				"mock provider 1": []RunResult{
					{
						Kind:      Error,
						Task:      "error",
						Provider:  "mock provider 1",
						Run:       "custom",
						RunConfig: RunConfigSnapshot{Name: "custom", Model: "custom-model"},
						Got:       "error", // provider returns task name ("error") as response
						Want:      utils.NewValueSet("Expected answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "error",
								Explanation:    []string{},
								ActualAnswer:   []string{"error"},
								ExpectedAnswer: [][]string{{"Expected answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Semantic: &SemanticValidationDetails{
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{
								Title:          "Validation Error",
								Message:        "judge evaluation failed: mock error",
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
								FromValidation: true,
							},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
				},
			},
			wantErr: false,
		},
		{
			name: "test disable-structured-output",
			r: createMockRunnerFromConfig(t, []config.ProviderConfig{
				{
					Name: "mock",
					Runs: []config.RunConfig{
						{
							Name: "pass",
						},
						{
							Name:                    "pass",
							DisableStructuredOutput: true,
						},
					},
				},
			}, []config.JudgeConfig{
				{
					Name: "test-judge",
					Provider: config.ProviderConfig{
						Name: "mock",
						Runs: []config.RunConfig{
							{
								Name: "judge_evaluation",
							},
						},
					},
				},
			}, nil, zerolog.Nop()),
			args: args{
				context.Background(),
				[]config.Task{
					{
						Name:           "string_task",
						ExpectedResult: utils.NewValueSet("string answer"),
					},
					{
						Name:                 "schema_task",
						ResponseResultFormat: config.NewResponseFormat(map[string]interface{}{"type": "string"}),
						ExpectedResult:       utils.NewValueSet("schema answer"),
					},
					{
						Name:           "judge_task",
						ExpectedResult: utils.NewValueSet("judge answer"),
						ValidationRules: &config.ValidationRules{
							Judge: config.JudgeSelector{
								Enabled: testutils.Ptr(true),
								Name:    testutils.Ptr("test-judge"),
								Variant: testutils.Ptr("judge_evaluation"),
							},
						},
					},
				},
			},
			want: Results{
				"mock": []RunResult{
					// structured run - all tasks succeed
					{
						Kind:     Success,
						Task:     "string_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name: "pass",
						},
						Got:  "string answer",
						Want: utils.NewValueSet("string answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "string_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"string answer"},
								ExpectedAnswer: [][]string{{"string answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:     Success,
						Task:     "schema_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name: "pass",
						},
						Got:  "schema answer",
						Want: utils.NewValueSet("schema answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "schema_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"schema answer"},
								ExpectedAnswer: [][]string{{"schema answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:     Success,
						Task:     "judge_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name: "pass",
						},
						Got:  "judge answer",
						Want: utils.NewValueSet("judge answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "judge_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"judge answer"},
								ExpectedAnswer: [][]string{{"judge answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					// unstructured run - schema task skipped, others succeed
					{
						Kind:     Success,
						Task:     "string_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name:                    "pass",
							DisableStructuredOutput: true,
						},
						Got:  "string answer",
						Want: utils.NewValueSet("string answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "string_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"string answer"},
								ExpectedAnswer: [][]string{{"string answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:     NotSupported,
						Task:     "schema_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name:                    "pass",
							DisableStructuredOutput: true,
						},
						Got: "task requires schema response format but disable-structured-output is enabled for this configuration",
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Incompatible Response Format",
								Message:   "task requires schema response format but disable-structured-output is enabled for this configuration",
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 0,
					},
					{
						Kind:     Success,
						Task:     "judge_task",
						Provider: "mock",
						Run:      "pass",
						RunConfig: RunConfigSnapshot{
							Name:                    "pass",
							DisableStructuredOutput: true,
						},
						Got:  "judge answer",
						Want: utils.NewValueSet("judge answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "judge_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"judge answer"},
								ExpectedAnswer: [][]string{{"judge answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Semantic Assessment",
								Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
								Usage:       expectedUsage,
								ToolUsage:   map[string]ToolUsage{},
								Semantic: &SemanticValidationDetails{
									Verdict:       map[string]interface{}{"correct": true},
									JudgeName:     "test-judge",
									Variant:       "judge_evaluation",
									Provider:      "mock",
									VariantConfig: RunConfigSnapshot{Name: "judge_evaluation"},
								},
								Method: ValidationMethodSemantic,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
				},
			},
			wantErr: false,
		},
		{
			name: "test text-only",
			r: createMockRunnerFromConfig(t, []config.ProviderConfig{
				{
					Name: "mock",
					Runs: []config.RunConfig{
						{
							Name: "pass",
						},
						{
							Name:     "pass",
							TextOnly: true,
						},
					},
				},
			}, nil, nil, zerolog.Nop()),
			args: args{
				context.Background(),
				[]config.Task{
					{
						Name:           "text_task",
						ExpectedResult: utils.NewValueSet("text answer"),
					},
					{
						Name:           "default_file_task",
						ExpectedResult: utils.NewValueSet("default answer"),
						Files: []config.TaskFile{
							mockTaskFile(t, "default.jpg", "image/jpeg", "default.jpg"),
						},
					},
					{
						Name:           "native_only_task",
						ExpectedResult: utils.NewValueSet("native answer"),
						Files: []config.TaskFile{
							mockTaskFileWithAccess(t, "native.jpg", "image/jpeg", "native.jpg", []config.FileAccess{config.FileAccessNative}),
						},
					},
					{
						Name:           "native_local_task",
						ExpectedResult: utils.NewValueSet("both answer"),
						Files: []config.TaskFile{
							mockTaskFileWithAccess(t, "both.jpg", "image/jpeg", "both.jpg", []config.FileAccess{config.FileAccessNative, config.FileAccessLocal}),
						},
					},
					{
						Name:           "local_only_task",
						ExpectedResult: utils.NewValueSet("local answer"),
						Files: []config.TaskFile{
							mockTaskFileWithAccess(t, "local.jpg", "image/jpeg", "local.jpg", []config.FileAccess{config.FileAccessLocal}),
						},
					},
					{
						Name:           "mixed_native_task",
						ExpectedResult: utils.NewValueSet("mixed answer"),
						Files: []config.TaskFile{
							mockTaskFileWithAccess(t, "native2.jpg", "image/jpeg", "native2.jpg", []config.FileAccess{config.FileAccessNative}),
							mockTaskFileWithAccess(t, "local2.jpg", "image/jpeg", "local2.jpg", []config.FileAccess{config.FileAccessLocal}),
						},
					},
				},
			},
			want: Results{
				"mock": []RunResult{
					// normal run - all tasks succeed
					{
						Kind:      Success,
						Task:      "text_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "text answer",
						Want:      utils.NewValueSet("text answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "text_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"text answer"},
								ExpectedAnswer: [][]string{{"text answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "default_file_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "default answer",
						Want:      utils.NewValueSet("default answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "default_file_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"default answer"},
								ExpectedAnswer: [][]string{{"default answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "native_only_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "native answer",
						Want:      utils.NewValueSet("native answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "native_only_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"native answer"},
								ExpectedAnswer: [][]string{{"native answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "native_local_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "both answer",
						Want:      utils.NewValueSet("both answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "native_local_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"both answer"},
								ExpectedAnswer: [][]string{{"both answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "local_only_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "local answer",
						Want:      utils.NewValueSet("local answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "local_only_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"local answer"},
								ExpectedAnswer: [][]string{{"local answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Success,
						Task:      "mixed_native_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass"},
						Got:       "mixed answer",
						Want:      utils.NewValueSet("mixed answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "mixed_native_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"mixed answer"},
								ExpectedAnswer: [][]string{{"mixed answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					// text-only run - only text and local-only succeed, others skipped
					{
						Kind:      Success,
						Task:      "text_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "text answer",
						Want:      utils.NewValueSet("text answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "text_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"text answer"},
								ExpectedAnswer: [][]string{{"text answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      NotSupported,
						Task:      "default_file_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "task requires native file input but text-only mode is enabled for this configuration",
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Feature Disabled",
								Message:   "task requires native file input but text-only mode is enabled for this configuration",
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 0,
					},
					{
						Kind:      NotSupported,
						Task:      "native_only_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "task requires native file input but text-only mode is enabled for this configuration",
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Feature Disabled",
								Message:   "task requires native file input but text-only mode is enabled for this configuration",
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 0,
					},
					{
						Kind:      NotSupported,
						Task:      "native_local_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "task requires native file input but text-only mode is enabled for this configuration",
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Feature Disabled",
								Message:   "task requires native file input but text-only mode is enabled for this configuration",
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 0,
					},
					{
						Kind:      Success,
						Task:      "local_only_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "local answer",
						Want:      utils.NewValueSet("local answer"),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "local_only_task",
								Explanation:    []string{"mock pass"},
								ActualAnswer:   []string{"local answer"},
								ExpectedAnswer: [][]string{{"local answer"}},
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Response Assessment",
								Explanation: []string{"Response matches one of the accepted answers."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodExact,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      NotSupported,
						Task:      "mixed_native_task",
						Provider:  "mock",
						Run:       "pass",
						RunConfig: RunConfigSnapshot{Name: "pass", TextOnly: true},
						Got:       "task requires native file input but text-only mode is enabled for this configuration",
						Details: Details{
							Answer:     AnswerDetails{},
							Validation: ValidationDetails{},
							Error: ErrorDetails{
								Title:     "Feature Disabled",
								Message:   "task requires native file input but text-only mode is enabled for this configuration",
								Transient: testutils.Ptr(false),
							},
						},
						Duration: 0,
					},
				},
			},
			wantErr: false,
		},
		{
			name: "test schema validation",
			r: createMockRunnerFromConfig(t, []config.ProviderConfig{
				{
					Name: "mock provider 1",
					Runs: []config.RunConfig{
						{
							Name:  "custom",
							Model: "custom-model",
						},
					},
				},
			}, nil, nil, zerolog.Nop()),
			args: args{
				context.Background(),
				[]config.Task{
					{
						Name:           "hello",
						ExpectedResult: utils.NewValueSet(schemaValidationSchema),
						ValidationRules: &config.ValidationRules{
							SchemaValidation: testutils.Ptr(true),
						},
					},
					{
						Name:           "world",
						ExpectedResult: utils.NewValueSet(schemaValidationSchema),
						ValidationRules: &config.ValidationRules{
							SchemaValidation: testutils.Ptr(true),
						},
					},
				},
			},
			want: Results{
				"mock provider 1": []RunResult{
					{
						Kind:      Success,
						Task:      "hello",
						Provider:  "mock provider 1",
						Run:       "custom",
						RunConfig: RunConfigSnapshot{Name: "custom", Model: "custom-model"},
						Got:       "hello",
						Want:      utils.NewValueSet(schemaValidationSchema),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "hello",
								Explanation:    []string{},
								ActualAnswer:   []string{"hello"},
								ExpectedAnswer: schemaValidationExpectedAnswer,
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Schema Assessment",
								Explanation: []string{"Response conforms to the expected schema."},
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodSchema,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
					{
						Kind:      Failure,
						Task:      "world",
						Provider:  "mock provider 1",
						Run:       "custom",
						RunConfig: RunConfigSnapshot{Name: "custom", Model: "custom-model"},
						Got:       "world",
						Want:      utils.NewValueSet(schemaValidationSchema),
						Details: Details{
							Answer: AnswerDetails{
								Title:          "world",
								Explanation:    []string{},
								ActualAnswer:   []string{"world"},
								ExpectedAnswer: schemaValidationExpectedAnswer,
								Usage:          expectedUsage,
								ToolUsage:      map[string]ToolUsage{},
							},
							Validation: ValidationDetails{
								Title:       "Schema Assessment",
								Explanation: schemaValidationErrLines,
								ToolUsage:   map[string]ToolUsage{},
								Method:      ValidationMethodSchema,
							},
							Error: ErrorDetails{},
						},
						Duration: 7211609999927884 * time.Nanosecond,
					},
				},
			},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := range tt.args.tasks {
				if err := tt.args.tasks[i].ResolveValidationRules(config.ValidationRules{}); err != nil {
					t.Fatalf("failed to resolve validation rules: %v", err)
				}
			}

			got, err := tt.r.Run(tt.args.ctx, tt.args.tasks)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)

				// Clear random TraceID and evaluation seed from results before comparison.
				results := got.GetResults()
				for provider := range results {
					for i := range results[provider] {
						assert.NotEmpty(t, results[provider][i].TraceID, "TraceID should not be empty")
						assert.NotEmpty(t, results[provider][i].Evaluation.Seed, "evaluation seed should not be empty")
						results[provider][i].TraceID = ""
						results[provider][i].Evaluation = EvaluationMetadata{}
					}
				}

				assert.Equal(t, tt.want, results)
			}
		})
	}
}

func TestRunnerCancellationPreservesFinishedResults(t *testing.T) {
	completed := make(chan struct{})
	inFlightStarted := make(chan struct{})
	inFlightStopped := make(chan struct{})
	var calls []string

	provider := &cancellationTestProvider{
		name: "cancellation test provider",
		run: func(ctx context.Context, _ config.RunConfig, task config.Task) (providers.Result, error) {
			calls = append(calls, task.Name)
			switch task.Name {
			case "completed":
				close(completed)
				return cancellationTestResult(task), nil
			case "in-flight":
				close(inFlightStarted)
				<-ctx.Done()
				close(inFlightStopped)
				return providers.Result{}, fmt.Errorf("provider request interrupted: %w", ctx.Err())
			default:
				return cancellationTestResult(task), nil
			}
		},
	}
	runner := newCancellationTestRunner(provider, []config.RunConfig{{Name: "default"}})
	tasks := cancellationTestTasks(t, "completed", "in-flight", "not-started")

	resultSet, err := runner.Start(context.Background(), tasks)
	require.NoError(t, err)
	waitForCancellationTestSignal(t, completed)
	waitForCancellationTestSignal(t, inFlightStarted)

	resultSet.Cancel()
	results := resultSet.GetResults()
	waitForCancellationTestSignal(t, inFlightStopped)

	assert.Equal(t, []string{"completed", "in-flight"}, calls)
	providerResults := results[provider.Name()]
	require.Len(t, providerResults, 1)
	assert.Equal(t, "completed", providerResults[0].Task)
	assert.Equal(t, Success, providerResults[0].Kind)
}

func TestRunnerRunReturnsCancellationCause(t *testing.T) {
	started := make(chan struct{})
	provider := &cancellationTestProvider{
		name: "canceled synchronous runner",
		run: func(ctx context.Context, _ config.RunConfig, _ config.Task) (providers.Result, error) {
			close(started)
			<-ctx.Done()
			return providers.Result{}, ctx.Err()
		},
	}
	runner := newCancellationTestRunner(provider, []config.RunConfig{{Name: "default"}})
	ctx, cancel := context.WithCancel(context.Background())
	tasks := cancellationTestTasks(t, "blocked")

	type runOutcome struct {
		result ResultSet
		err    error
	}
	outcome := make(chan runOutcome, 1)
	go func() {
		result, err := runner.Run(ctx, tasks)
		outcome <- runOutcome{result: result, err: err}
	}()

	waitForCancellationTestSignal(t, started)
	cancel()

	select {
	case got := <-outcome:
		require.ErrorIs(t, got.err, context.Canceled)
		require.NotNil(t, got.result)
		assert.Empty(t, got.result.GetResults())
	case <-time.After(time.Second):
		t.Fatal("Runner.Run did not return after cancellation")
	}
}

func TestIsContextCancellation(t *testing.T) {
	activeCtx := context.Background()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	deadlineCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{
			name: "active context",
			ctx:  activeCtx,
			err:  context.Canceled,
			want: false,
		},
		{
			name: "parent canceled",
			ctx:  canceledCtx,
			err:  context.Canceled,
			want: true,
		},
		{
			name: "wrapped canceled",
			ctx:  canceledCtx,
			err:  fmt.Errorf("request interrupted: %w", context.Canceled),
			want: true,
		},
		{
			name: "provider deadline with active context",
			ctx:  activeCtx,
			err:  context.DeadlineExceeded,
			want: false,
		},
		{
			name: "provider deadline with canceled context",
			ctx:  canceledCtx,
			err:  context.DeadlineExceeded,
			want: false,
		},
		{
			name: "parent deadline exceeded",
			ctx:  deadlineCtx,
			err:  context.DeadlineExceeded,
			want: true,
		},
		{
			name: "wrapped deadline exceeded",
			ctx:  deadlineCtx,
			err:  fmt.Errorf("request timed out: %w", context.DeadlineExceeded),
			want: true,
		},
		{
			name: "unrelated error",
			ctx:  canceledCtx,
			err:  errors.ErrUnsupported,
			want: false,
		},
		{
			name: "no error",
			ctx:  canceledCtx,
			err:  nil,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isContextCancellation(tt.ctx, tt.err))
		})
	}
}

func TestRunnerTreatsProviderDeadlineAsTaskError(t *testing.T) {
	provider := &cancellationTestProvider{
		name: "provider deadline",
		run: func(_ context.Context, _ config.RunConfig, task config.Task) (providers.Result, error) {
			if task.Name == "deadline" {
				return providers.Result{}, fmt.Errorf("provider request timed out: %w", context.DeadlineExceeded)
			}
			return cancellationTestResult(task), nil
		},
	}
	runner := newCancellationTestRunner(provider, []config.RunConfig{{Name: "default"}})

	resultSet, err := runner.Run(context.Background(), cancellationTestTasks(t, "deadline", "next"))
	require.NoError(t, err)

	providerResults := resultSet.GetResults()[provider.Name()]
	require.Len(t, providerResults, 2)
	assert.Equal(t, "deadline", providerResults[0].Task)
	assert.Equal(t, Error, providerResults[0].Kind)
	assert.Equal(t, "next", providerResults[1].Task)
	assert.Equal(t, Success, providerResults[1].Kind)
}

func TestRunnerCancellationWaitsForInFlightTaskToUnwind(t *testing.T) {
	started := make(chan struct{})
	cancellationObserved := make(chan struct{})
	release := make(chan struct{})

	provider := &cancellationTestProvider{
		name: "context-independent provider",
		run: func(ctx context.Context, _ config.RunConfig, task config.Task) (providers.Result, error) {
			close(started)
			<-ctx.Done()
			close(cancellationObserved)
			<-release
			return cancellationTestResult(task), nil
		},
	}
	runner := newCancellationTestRunner(provider, []config.RunConfig{{Name: "default"}})
	resultSet, err := runner.Start(context.Background(), cancellationTestTasks(t, "finishes-during-cancellation"))
	require.NoError(t, err)
	waitForCancellationTestSignal(t, started)

	resultSet.Cancel()
	waitForCancellationTestSignal(t, cancellationObserved)

	resultsReady := make(chan Results, 1)
	go func() {
		resultsReady <- resultSet.GetResults()
	}()

	select {
	case <-resultsReady:
		t.Fatal("GetResults returned before the in-flight task unwound")
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	var results Results
	select {
	case results = <-resultsReady:
	case <-time.After(time.Second):
		t.Fatal("GetResults did not return after the in-flight task unwound")
	}

	require.Len(t, results[provider.Name()], 1)
	assert.Equal(t, "finishes-during-cancellation", results[provider.Name()][0].Task)
	assert.Equal(t, Success, results[provider.Name()][0].Kind)
}

func TestRunnerCancellationPreservesParallelResults(t *testing.T) {
	slowStarted := make(chan struct{})
	fastFinished := make(chan struct{})

	provider := &cancellationTestProvider{
		name: "parallel cancellation provider",
		run: func(ctx context.Context, run config.RunConfig, task config.Task) (providers.Result, error) {
			switch run.Name {
			case "slow":
				close(slowStarted)
				<-ctx.Done()
				return providers.Result{}, ctx.Err()
			case "fast":
				<-slowStarted
				close(fastFinished)
				return cancellationTestResult(task), nil
			default:
				return providers.Result{}, errors.ErrUnsupported
			}
		},
	}
	runner := newCancellationTestRunner(provider, []config.RunConfig{
		{Name: "slow"},
		{Name: "fast"},
	})
	providerConfig := runner.targets[provider]
	providerConfig.MaxParallelRequestsPerMinute = 120
	runner.targets[provider] = providerConfig

	resultSet, err := runner.Start(context.Background(), cancellationTestTasks(t, "shared-task"))
	require.NoError(t, err)
	waitForCancellationTestSignal(t, fastFinished)
	resultSet.Cancel()

	results := resultSet.GetResults()
	providerResults := results[provider.Name()]
	require.Len(t, providerResults, 1)
	assert.Equal(t, "fast", providerResults[0].Run)
	assert.Equal(t, Success, providerResults[0].Kind)
}

type cancellationTestProvider struct {
	name string
	run  func(context.Context, config.RunConfig, config.Task) (providers.Result, error)
}

func (p *cancellationTestProvider) Name() string {
	return p.name
}

func (p *cancellationTestProvider) Run(ctx context.Context, _ logging.Logger, run config.RunConfig, task config.Task, _ providers.ExecutionEnvironment) (providers.Result, error) {
	return p.run(ctx, run, task)
}

func (p *cancellationTestProvider) Close(context.Context) error {
	return nil
}

func newCancellationTestRunner(provider providers.Provider, runs []config.RunConfig) *defaultRunner {
	providerConfig := config.ProviderConfig{
		Name: provider.Name(),
		Runs: runs,
	}
	return &defaultRunner{
		targets: map[providers.Provider]config.ProviderConfig{
			provider: providerConfig,
		},
		totalTargetCount: len(runs),
		validatorFactory: validators.NewFactory(nil),
		evaluationSeed:   "cancellation-test-seed",
		logger:           zerolog.Nop(),
	}
}

func cancellationTestTasks(t *testing.T, names ...string) []config.Task {
	t.Helper()
	tasks := make([]config.Task, len(names))
	for i, name := range names {
		tasks[i] = config.Task{
			Name:           name,
			ExpectedResult: utils.NewValueSet(name),
		}
		require.NoError(t, tasks[i].ResolveValidationRules(config.ValidationRules{}))
	}
	return tasks
}

func cancellationTestResult(task config.Task) providers.Result {
	return providers.Result{
		Title:       task.Name,
		Explanation: "completed",
		FinalAnswer: providers.Answer{Content: task.Name},
	}
}

func waitForCancellationTestSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for cancellation test signal")
	}
}

func TestRunnerRunWithRetry(t *testing.T) {
	tests := []struct {
		name              string
		maxRetryAttempts  uint
		taskName          string
		expectedKind      ResultKind
		expectedGot       string
		expectedInDetails string
	}{
		{
			name:              "retry succeeds within max attempts",
			maxRetryAttempts:  uint(4),
			taskName:          "retry_2",
			expectedKind:      Success,
			expectedGot:       "provident quas tenetur repellat deserunt ut neque culpa.",
			expectedInDetails: "mock success after 3 attempts",
		},
		{
			name:              "retry exhausted - max attempts reached",
			maxRetryAttempts:  uint(2),
			taskName:          "retry_5",
			expectedKind:      Error,
			expectedGot:       "failed to generate response: retryable error: mock transient error (retry 2)",
			expectedInDetails: "mock transient error (retry 2)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockRunner := createMockRunnerFromConfig(t, []config.ProviderConfig{
				{
					Name: "mock provider",
					Runs: []config.RunConfig{
						{
							Name: "mock",
							RetryPolicy: &config.RetryPolicy{
								MaxRetryAttempts:    tt.maxRetryAttempts,
								InitialDelaySeconds: 1,
							},
						},
					},
				},
			}, []config.JudgeConfig{}, nil, zerolog.New(zerolog.NewTestWriter(t)))

			tasks := []config.Task{
				{
					Name:           tt.taskName,
					ExpectedResult: utils.NewValueSet("Provident quas tenetur repellat deserunt ut neque culpa."),
				},
			}

			got, err := mockRunner.Run(context.Background(), tasks)
			require.NoError(t, err)

			results := got.GetResults()
			require.Len(t, results, 1)
			require.Contains(t, results, "mock provider")
			require.Len(t, results["mock provider"], 1)

			result := results["mock provider"][0]
			assert.Equal(t, "mock provider", result.Provider)
			assert.Equal(t, "mock", result.Run)
			assert.Equal(t, tt.taskName, result.Task)
			assert.Equal(t, tt.expectedKind, result.Kind)
			assert.Equal(t, tt.expectedGot, result.Got)

			switch tt.expectedKind {
			case Success:
				assert.NotZero(t, result.Details.Answer, "Success should have Answer details")
				assert.NotZero(t, result.Details.Validation, "Success should have Validation details")
				assert.Zero(t, result.Details.Error, "Success should not have Error details")
				assert.Contains(t, result.Details.Answer.Explanation, tt.expectedInDetails)
			case Error:
				assert.Zero(t, result.Details.Answer, "Error should not have Answer details")
				assert.Zero(t, result.Details.Validation, "Error should not have Validation details")
				assert.NotZero(t, result.Details.Error, "Error should have Error details")
				assert.Contains(t, result.Details.Error.Message, tt.expectedInDetails)
			}
		})
	}
}

func TestRunnerRunWithTools(t *testing.T) {
	// Define tools for the test.
	tools := []config.ToolConfig{
		{Name: "tool1"},
		{Name: "tool2"},
	}

	// Create runner with tools using createMockRunnerFromConfig.
	runner := createMockRunnerFromConfig(t, []config.ProviderConfig{
		{
			Name: "mock provider 1",
			Runs: []config.RunConfig{
				{Name: "mock", Model: "test-model"},
			},
		},
	}, []config.JudgeConfig{}, tools, zerolog.New(zerolog.NewTestWriter(t)))

	// Helper function to verify tool usage.
	verifyToolUsage := func(t *testing.T, toolUsage map[string]ToolUsage) {
		require.NotNil(t, toolUsage, "ToolUsage should not be nil")
		assert.Len(t, toolUsage, 2, "Should have usage for 2 tools")

		for _, tool := range tools {
			tu, exists := toolUsage[tool.Name]
			assert.True(t, exists, "Tool %s should have usage", tool.Name)
			assert.Equal(t, int64(2), *tu.CallCount, "CallCount should be 2 for tool %s", tool.Name)
			expectedDuration := 150 * time.Millisecond
			assert.Equal(t, &expectedDuration, tu.TotalDuration, "TotalDuration should be 150ms for tool %s", tool.Name)
		}
	}

	// Helper function to verify token usage.
	verifyTokenUsage := func(t *testing.T, usage TokenUsage) {
		expectedInputTokens := int64(8200209999917998)
		assert.Equal(t, &expectedInputTokens, usage.InputTokens, "InputTokens should match")
		assert.Nil(t, usage.OutputTokens, "OutputTokens should be nil")
	}

	tests := []struct {
		name           string
		task           config.Task
		wantResultKind ResultKind
	}{
		{
			name: "success with tools",
			task: config.Task{
				Name:           "test_task_with_tools",
				ExpectedResult: utils.NewValueSet("test_task_with_tools"), // mock returns task name as answer
			},
			wantResultKind: Success,
		},
		{
			name: "failure with tools",
			task: config.Task{
				Name:           "failure",
				ExpectedResult: utils.NewValueSet("different_expected"), // won't match the mock failure response
			},
			wantResultKind: Failure,
		},
		{
			name: "error with tools",
			task: config.Task{
				Name:           "error",
				ExpectedResult: utils.NewValueSet("some_expected"),
			},
			wantResultKind: Error,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Run the task.
			results, err := runner.Run(context.Background(), []config.Task{tt.task})
			require.NoError(t, err)

			// Verify results.
			allResults := results.GetResults()
			require.Contains(t, allResults, "mock provider 1")

			providerResults := allResults["mock provider 1"]
			require.Len(t, providerResults, 1, "Should have exactly one result")

			result := providerResults[0]
			assert.Equal(t, tt.wantResultKind, result.Kind, "Result kind should match expected")
			assert.Equal(t, tt.task.Name, result.Task, "Task name should match")
			assert.Equal(t, "mock", result.Run, "Should use mock run")

			// Check usage in appropriate details based on result kind.
			switch tt.wantResultKind {
			case Success, Failure:
				verifyTokenUsage(t, result.Details.Answer.Usage)
				verifyToolUsage(t, result.Details.Answer.ToolUsage)
			case Error:
				verifyTokenUsage(t, result.Details.Error.Usage)
				verifyToolUsage(t, result.Details.Error.ToolUsage)
			}
		})
	}
}

func TestRunnerRunParallel(t *testing.T) {
	runner := createParallelMockRunner(t)
	defer runner.Close(context.Background())

	expectedUsage := TokenUsage{
		InputTokens:  testutils.Ptr(int64(8200209999917998)),
		OutputTokens: nil,
	}
	expectedToolUsage := map[string]ToolUsage{
		"tool1": {
			CallCount:     testutils.Ptr(int64(2)),
			TotalDuration: testutils.Ptr(150 * time.Millisecond),
		},
	}
	emptyToolUsage := map[string]ToolUsage{}

	tasks := []config.Task{
		{
			Name:           "success",
			ExpectedResult: utils.NewValueSet("Provident quas tenetur repellat deserunt ut neque culpa."),
		},
		{
			Name:           "failure",
			ExpectedResult: utils.NewValueSet("Aperiam assumenda id provident ratione eos molestiae."),
		},
		{
			Name:           "error",
			ExpectedResult: utils.NewValueSet("Doloribus quis incidunt velit quia."),
		},
		{
			Name:           "not_supported",
			ExpectedResult: utils.NewValueSet("Unde accusantium sit et enim temporibus qui distinctio assumenda."),
		},
		{
			Name:           "judge_success",
			ExpectedResult: utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
			ValidationRules: &config.ValidationRules{
				Judge: config.JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("test-judge"),
					Variant: testutils.Ptr("judge_evaluation"),
				},
			},
		},
	}

	for i := range tasks {
		if err := tasks[i].ResolveValidationRules(config.ValidationRules{}); err != nil {
			t.Fatalf("failed to resolve validation rules: %v", err)
		}
	}

	results, err := runner.Run(context.Background(), tasks)
	require.NoError(t, err)

	allResults := results.GetResults()
	require.Contains(t, allResults, "mock provider 1")

	providerResults := allResults["mock provider 1"]
	// 5 tasks * 2 runs = 10 results
	require.Len(t, providerResults, 10, "Should have results from all runs executing in parallel")

	// Group results by run+task for order-independent verification.
	type resultKey struct{ run, task string }
	resultMap := make(map[resultKey]RunResult, len(providerResults))
	for _, r := range providerResults {
		key := resultKey{r.Run, r.Task}
		require.NotContains(t, resultMap, key, "Duplicate result for %s/%s", r.Run, r.Task)
		resultMap[key] = r
	}

	// Verify each expected result.
	type expected struct {
		kind       ResultKind
		got        string
		want       utils.ValueSet
		answer     AnswerDetails
		validation ValidationDetails
		errDetails ErrorDetails
	}
	expectations := map[resultKey]expected{
		// --- mock run ---
		{run: "mock", task: "success"}: {
			kind: Success,
			got:  "provident quas tenetur repellat deserunt ut neque culpa.",
			want: utils.NewValueSet("provident quas tenetur repellat deserunt ut neque culpa."),
			answer: AnswerDetails{
				Title:          "success",
				Explanation:    []string{"mock success"},
				ActualAnswer:   []string{"Provident quas tenetur repellat deserunt ut neque culpa."},
				ExpectedAnswer: [][]string{{"Provident quas tenetur repellat deserunt ut neque culpa."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response matches one of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "mock", task: "failure"}: {
			kind: Failure,
			got:  "facere aperiam recusandae totam magnam nulla corrupti.",
			want: utils.NewValueSet("aperiam assumenda id provident ratione eos molestiae."),
			answer: AnswerDetails{
				Title:          "failure",
				Explanation:    []string{"mock failure"},
				ActualAnswer:   []string{"Facere aperiam recusandae totam magnam nulla corrupti."},
				ExpectedAnswer: [][]string{{"Aperiam assumenda id provident ratione eos molestiae."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response does not match any of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "mock", task: "error"}: {
			kind: Error,
			got:  "mock error",
			want: utils.NewValueSet("doloribus quis incidunt velit quia."),
			errDetails: ErrorDetails{
				Title:     "Execution Error",
				Message:   "mock error",
				Usage:     expectedUsage,
				ToolUsage: expectedToolUsage,
			},
		},
		{run: "mock", task: "not_supported"}: {
			kind: NotSupported,
			got:  "feature not supported by provider: mock not supported",
			want: utils.NewValueSet("unde accusantium sit et enim temporibus qui distinctio assumenda."),
			errDetails: ErrorDetails{
				Title:     "Feature Not Supported",
				Message:   "feature not supported by provider: mock not supported",
				Usage:     expectedUsage,
				ToolUsage: expectedToolUsage,
				Transient: testutils.Ptr(false),
			},
		},
		{run: "mock", task: "judge_success"}: {
			kind: Success,
			got:  "corporis et ipsa",
			want: utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
			answer: AnswerDetails{
				Title:          "judge_success",
				Explanation:    []string{"mock success"},
				ActualAnswer:   []string{"corporis et ipsa"},
				ExpectedAnswer: [][]string{{"corporis et ipsa"}, {"nesciunt sed quia"}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Semantic Assessment",
				Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
				Usage:       expectedUsage,
				ToolUsage:   emptyToolUsage,
				Semantic: &SemanticValidationDetails{
					Verdict:       map[string]interface{}{"correct": true},
					JudgeName:     "test-judge",
					Variant:       "judge_evaluation",
					Provider:      "mock",
					VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
				},
				Method: ValidationMethodSemantic,
			},
		},
		// --- pass run ---
		{run: "pass", task: "success"}: {
			kind: Success,
			got:  "provident quas tenetur repellat deserunt ut neque culpa.",
			want: utils.NewValueSet("provident quas tenetur repellat deserunt ut neque culpa."),
			answer: AnswerDetails{
				Title:          "success",
				Explanation:    []string{"mock pass"},
				ActualAnswer:   []string{"Provident quas tenetur repellat deserunt ut neque culpa."},
				ExpectedAnswer: [][]string{{"Provident quas tenetur repellat deserunt ut neque culpa."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response matches one of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "pass", task: "failure"}: {
			kind: Success,
			got:  "aperiam assumenda id provident ratione eos molestiae.",
			want: utils.NewValueSet("aperiam assumenda id provident ratione eos molestiae."),
			answer: AnswerDetails{
				Title:          "failure",
				Explanation:    []string{"mock pass"},
				ActualAnswer:   []string{"Aperiam assumenda id provident ratione eos molestiae."},
				ExpectedAnswer: [][]string{{"Aperiam assumenda id provident ratione eos molestiae."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response matches one of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "pass", task: "error"}: {
			kind: Success,
			got:  "doloribus quis incidunt velit quia.",
			want: utils.NewValueSet("doloribus quis incidunt velit quia."),
			answer: AnswerDetails{
				Title:          "error",
				Explanation:    []string{"mock pass"},
				ActualAnswer:   []string{"Doloribus quis incidunt velit quia."},
				ExpectedAnswer: [][]string{{"Doloribus quis incidunt velit quia."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response matches one of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "pass", task: "not_supported"}: {
			kind: Success,
			got:  "unde accusantium sit et enim temporibus qui distinctio assumenda.",
			want: utils.NewValueSet("unde accusantium sit et enim temporibus qui distinctio assumenda."),
			answer: AnswerDetails{
				Title:          "not_supported",
				Explanation:    []string{"mock pass"},
				ActualAnswer:   []string{"Unde accusantium sit et enim temporibus qui distinctio assumenda."},
				ExpectedAnswer: [][]string{{"Unde accusantium sit et enim temporibus qui distinctio assumenda."}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Response Assessment",
				Explanation: []string{"Response matches one of the accepted answers."},
				ToolUsage:   emptyToolUsage,
				Method:      ValidationMethodExact,
			},
		},
		{run: "pass", task: "judge_success"}: {
			kind: Success,
			got:  "corporis et ipsa",
			want: utils.NewValueSet("corporis et ipsa", "nesciunt sed quia"),
			answer: AnswerDetails{
				Title:          "judge_success",
				Explanation:    []string{"mock pass"},
				ActualAnswer:   []string{"corporis et ipsa"},
				ExpectedAnswer: [][]string{{"corporis et ipsa"}, {"nesciunt sed quia"}},
				Usage:          expectedUsage,
				ToolUsage:      expectedToolUsage,
			},
			validation: ValidationDetails{
				Title:       "Semantic Assessment",
				Explanation: []string{"Response is semantically equivalent to one of the accepted answers.", "", "Judge reasoning:", "mock success"},
				Usage:       expectedUsage,
				ToolUsage:   emptyToolUsage,
				Semantic: &SemanticValidationDetails{
					Verdict:       map[string]interface{}{"correct": true},
					JudgeName:     "test-judge",
					Variant:       "judge_evaluation",
					Provider:      "mock",
					VariantConfig: RunConfigSnapshot{Name: "judge_evaluation", Model: "judge-model-default"},
				},
				Method: ValidationMethodSemantic,
			},
		},
	}

	for key, exp := range expectations {
		r, ok := resultMap[key]
		require.True(t, ok, "Missing result for %s/%s", key.run, key.task)

		assert.Equal(t, exp.kind, r.Kind, "%s/%s: Kind", key.run, key.task)
		assert.Equal(t, "mock provider 1", r.Provider, "%s/%s: Provider", key.run, key.task)
		assert.Equal(t, key.run, r.Run, "%s/%s: Run", key.run, key.task)
		assert.Equal(t, key.task, r.Task, "%s/%s: Task", key.run, key.task)
		assert.Equal(t, exp.got, r.Got, "%s/%s: Got", key.run, key.task)
		assert.Equal(t, exp.want, r.Want, "%s/%s: Want", key.run, key.task)
		assert.Equal(t, 7211609999927884*time.Nanosecond, r.Duration, "%s/%s: Duration", key.run, key.task)
		assert.Equal(t, exp.answer, r.Details.Answer, "%s/%s: Answer", key.run, key.task)
		assert.Equal(t, exp.validation, r.Details.Validation, "%s/%s: Validation", key.run, key.task)
		assert.Equal(t, exp.errDetails, r.Details.Error, "%s/%s: Error", key.run, key.task)
	}
}

func TestRunTaskCopiesTaskMetadata(t *testing.T) {
	r := createMockRunner(t)

	results, err := r.Run(context.Background(), []config.Task{
		{
			Name:           "success",
			ExpectedResult: utils.NewValueSet("Provident quas tenetur repellat deserunt ut neque culpa."),
			Suite:          "core-suite",
			Category:       "reasoning",
			Difficulty:     "hard",
			Tags:           []string{"nightly", "regression"},
		},
		{
			Name:           "failure",
			ExpectedResult: utils.NewValueSet("Aperiam assumenda id provident ratione eos molestiae."),
		},
	})
	require.NoError(t, err)

	wantWithMetadata := TaskMetadata{
		Suite:      "core-suite",
		Category:   "reasoning",
		Difficulty: "hard",
		Tags:       []string{"nightly", "regression"},
	}

	for _, providerResults := range results.GetResults() {
		for _, result := range providerResults {
			switch result.Task {
			case "success":
				assert.Equal(t, wantWithMetadata, result.TaskMetadata, "task with metadata")
			case "failure":
				assert.Equal(t, TaskMetadata{}, result.TaskMetadata, "task without metadata")
			}
		}
	}
}

func TestRunTaskClassifiesTransientErrors(t *testing.T) {
	// Configure a retry policy that is guaranteed to be exhausted before the mock
	// provider's simulated transient error stops recurring, so the final result is
	// still an error, but one that went through the retryable-error code path.
	cfg := []config.ProviderConfig{
		{
			Name: "mock provider 1",
			Runs: []config.RunConfig{
				{
					Name:        "mock",
					Model:       "microchip",
					RetryPolicy: &config.RetryPolicy{MaxRetryAttempts: 1, InitialDelaySeconds: 1},
				},
			},
		},
	}
	r := createMockRunnerFromConfig(t, cfg, nil, nil, zerolog.New(zerolog.NewTestWriter(t)))

	results, err := r.Run(context.Background(), []config.Task{
		{
			Name:           "retry_5: pending",
			ExpectedResult: utils.NewValueSet("irrelevant"),
		},
		{
			Name:           "error",
			ExpectedResult: utils.NewValueSet("irrelevant"),
		},
		{
			Name:           "not_supported",
			ExpectedResult: utils.NewValueSet("irrelevant"),
		},
	})
	require.NoError(t, err)

	resultByTask := make(map[string]RunResult)
	for _, r := range results.GetResults()["mock provider 1"] {
		resultByTask[r.Task] = r
	}

	t.Run("retryable error is marked transient", func(t *testing.T) {
		result, ok := resultByTask["retry_5: pending"]
		require.True(t, ok)
		require.Equal(t, Error, result.Kind)
		require.NotNil(t, result.Details.Error.Transient)
		assert.True(t, *result.Details.Error.Transient)
	})

	t.Run("generic error transience is unknown", func(t *testing.T) {
		result, ok := resultByTask["error"]
		require.True(t, ok)
		require.Equal(t, Error, result.Kind)
		assert.Nil(t, result.Details.Error.Transient)
	})

	t.Run("unsupported feature is marked permanent", func(t *testing.T) {
		result, ok := resultByTask["not_supported"]
		require.True(t, ok)
		require.Equal(t, NotSupported, result.Kind)
		require.NotNil(t, result.Details.Error.Transient)
		assert.False(t, *result.Details.Error.Transient)
	})
}

func createMockRunner(t *testing.T) Runner {
	return createMockRunnerFromConfig(t, []config.ProviderConfig{
		{
			Name: "mock provider 1",
			Runs: []config.RunConfig{
				{
					Name:                 "mock",
					Model:                "microchip",
					MaxRequestsPerMinute: 50,
				},
				{
					Name:  "pass",
					Model: "parsing",
				},
			},
		},
		{
			Name: "mock provider 2",
			Runs: []config.RunConfig{
				{
					Name:  "pass",
					Model: "parsing",
				},
			},
		},
	}, []config.JudgeConfig{
		{
			Name: "test-judge",
			Provider: config.ProviderConfig{
				Name: "mock",
				Runs: []config.RunConfig{
					{
						Name:  "judge_evaluation",
						Model: "judge-model-default",
					},
				},
			},
		},
	}, nil, zerolog.New(zerolog.NewTestWriter(t)))
}

func createParallelMockRunner(t *testing.T) Runner {
	return createMockRunnerFromConfig(t, []config.ProviderConfig{
		{
			Name:                         "mock provider 1",
			MaxParallelRequestsPerMinute: 120,
			Runs: []config.RunConfig{
				{
					Name:                 "mock",
					Model:                "microchip",
					MaxRequestsPerMinute: 50,
				},
				{
					Name:  "pass",
					Model: "parsing",
				},
			},
		},
	}, []config.JudgeConfig{
		{
			Name: "test-judge",
			Provider: config.ProviderConfig{
				Name: "mock",
				Runs: []config.RunConfig{
					{
						Name:  "judge_evaluation",
						Model: "judge-model-default",
					},
				},
			},
		},
	}, []config.ToolConfig{
		{
			Name: "tool1",
		},
	}, zerolog.New(zerolog.NewTestWriter(t)))
}

func createMockRunnerFromConfig(t *testing.T, cfg []config.ProviderConfig, judges []config.JudgeConfig, tools []config.ToolConfig, logger zerolog.Logger) Runner {
	runner, err := NewDefaultRunner(context.Background(), cfg, judges, tools, logger)
	if err != nil {
		t.Fatalf("failed to create runner: %v", err)
	}

	return runner
}

type stubToolValidator struct {
	validatedTools          []string
	validatedImages         []string
	validateErr             error
	imageErr                error
	taskServiceSupportErr   error
	taskServiceSupportCalls int
	closed                  bool
}

func (s *stubToolValidator) ValidateTool(ctx context.Context, cfg config.ToolConfig) error {
	s.validatedTools = append(s.validatedTools, cfg.Name)
	if s.validateErr != nil {
		return s.validateErr
	}
	return nil
}

func (s *stubToolValidator) ValidateImage(_ context.Context, image string) error {
	s.validatedImages = append(s.validatedImages, image)
	return s.imageErr
}

func (s *stubToolValidator) ValidateTaskServiceSupport(context.Context) error {
	s.taskServiceSupportCalls++
	return s.taskServiceSupportErr
}

func (s *stubToolValidator) Close() error {
	s.closed = true
	return nil
}

func TestRunnerRun_JudgeValidationErrorSetsResponseParsing(t *testing.T) {
	r := createMockRunnerFromConfig(t, []config.ProviderConfig{
		{
			Name: "mock provider 1",
			Runs: []config.RunConfig{{
				Name:  "mock",
				Model: "microchip",
			}},
		},
	}, []config.JudgeConfig{
		{
			Name: "test-judge",
			Provider: config.ProviderConfig{
				Name: "mock",
				Runs: []config.RunConfig{{
					Name:  "judge_evaluation",
					Model: "judge-model-default",
				}},
			},
		},
	}, nil, zerolog.New(zerolog.NewTestWriter(t)))

	task := config.Task{
		Name:           "judge_response_malformed",
		ExpectedResult: utils.NewValueSet("Expected answer"),
		ValidationRules: &config.ValidationRules{
			Judge: config.JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("test-judge"),
				Variant: testutils.Ptr("judge_evaluation"),
			},
		},
	}
	require.NoError(t, task.ResolveValidationRules(config.ValidationRules{}))

	results, err := r.Run(context.Background(), []config.Task{task})
	require.NoError(t, err)
	allResults := results.GetResults()
	require.Contains(t, allResults, "mock provider 1")
	require.Len(t, allResults["mock provider 1"], 1)

	result := allResults["mock provider 1"][0]
	require.Equal(t, Error, result.Kind)
	require.Equal(t, "Validation Response Parsing Error", result.Details.Error.Title)
	require.NotNil(t, result.Details.Error.ResponseParsing)
	assert.True(t, *result.Details.Error.ResponseParsing)
	assert.True(t, result.Details.Error.FromValidation)
	assert.Contains(t, result.Details.Error.Message, "unsupported operation")
}

func TestDefaultRunnerAssertCanRun(t *testing.T) {
	tests := []struct {
		name          string
		tools         []config.ToolConfig
		taskToolNames []string
		validateErr   error
		expectedTools []string
		expectedError string
		wantErr       bool
	}{
		{
			name: "validates single tool",
			tools: []config.ToolConfig{
				{Name: "echo", Image: "alpine:latest"},
				{Name: "cat", Image: "linux:latest"},
			},
			taskToolNames: []string{"echo"},
			expectedTools: []string{"echo"},
			wantErr:       false,
		},
		{
			name: "validates multiple tools",
			tools: []config.ToolConfig{
				{Name: "echo", Image: "alpine:latest"},
				{Name: "cat", Image: "linux:latest"},
			},
			taskToolNames: []string{"echo", "cat"},
			expectedTools: []string{"echo", "cat"},
			wantErr:       false,
		},
		{
			name: "deduplicates tools - validates each tool once",
			tools: []config.ToolConfig{
				{Name: "echo", Image: "alpine:latest"},
				{Name: "cat", Image: "alpine:latest"},
			},
			taskToolNames: []string{"echo", "cat"},
			expectedTools: []string{"echo", "cat"},
			wantErr:       false,
		},
		{
			name: "reports validation failure",
			tools: []config.ToolConfig{
				{Name: "echo", Image: "alpine:latest"},
			},
			taskToolNames: []string{"echo"},
			validateErr:   errors.New("docker image missing"), //nolint:err113
			expectedTools: []string{"echo"},
			expectedError: "could not start because:\ntool 'echo' cannot be used: docker image missing",
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			stub := &stubToolValidator{validateErr: tt.validateErr}

			runner := &defaultRunner{
				validatorFactory: validators.NewFactory(nil),
				tools:            tt.tools,
				toolValidator:    stub,
			}

			task := newToolTask(t, tt.taskToolNames...)

			err := runner.assertCanRun(ctx, []config.Task{task})
			if tt.wantErr {
				require.Error(t, err)
				require.EqualError(t, err, tt.expectedError)
			} else {
				require.NoError(t, err)
			}
			assert.ElementsMatch(t, tt.expectedTools, stub.validatedTools)
			assert.False(t, stub.closed)

			runner.Close(ctx)
			assert.True(t, stub.closed)
		})
	}
}

func newToolTask(t *testing.T, toolNames ...string) config.Task {
	t.Helper()

	toolSelections := make([]config.ToolSelection, len(toolNames))
	for i, name := range toolNames {
		toolSelections[i] = config.ToolSelection{Name: name}
	}

	task := config.Task{
		Name:                 "tool-task",
		Prompt:               "use tool",
		ResponseResultFormat: config.NewResponseFormat("text"),
		ExpectedResult:       utils.NewValueSet("expected"),
		ToolSelector: &config.ToolSelector{
			Tools: toolSelections,
		},
	}

	require.NoError(t, task.ResolveValidationRules(config.ValidationRules{}))
	task.ResolveToolSelector(config.ToolSelector{})

	return task
}

func mockTaskFile(t *testing.T, name, mediaType, uri string) config.TaskFile {
	t.Helper()
	f := config.TaskFile{Name: name, Type: mediaType}
	if err := f.URI.Parse(uri); err != nil {
		t.Fatalf("failed to parse task file uri: %v", err)
	}
	return f
}

func mockTaskFileWithAccess(t *testing.T, name, mediaType, uri string, access []config.FileAccess) config.TaskFile {
	t.Helper()
	f := mockTaskFile(t, name, mediaType, uri)
	if access != nil {
		f.Options = &config.FileOptions{Access: access}
	}
	f.ResolveFileOptions(config.FileOptions{})
	return f
}

func TestProviderResultsByRunAndKind(t *testing.T) {
	mockResults := Results{
		"mock provider 1": []RunResult{
			{
				Kind:     Success,
				Task:     "success",
				Provider: "mock provider 1",
				Run:      "p1r1",
				Got:      "provident quas tenetur repellat deserunt ut neque culpa.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation success",
						Explanation: []string{"mock validation pass"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
			{
				Kind:     Failure,
				Task:     "failure",
				Provider: "mock provider 1",
				Run:      "p1r1",
				Got:      "aperiam assumenda id provident ratione eos molestiae.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation failed",
						Explanation: []string{"mock validation fail"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
			{
				Kind:     Success,
				Task:     "success",
				Provider: "mock provider 1",
				Run:      "p1r1",
				Got:      "autem aspernatur pariatur iure accusamus.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation success",
						Explanation: []string{"mock validation pass"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
			{
				Kind:     Success,
				Task:     "success",
				Provider: "mock provider 1",
				Run:      "p1r2",
				Got:      "provident aperiam quaerat.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation success",
						Explanation: []string{"mock validation pass"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
		},
		"mock provider 2": []RunResult{
			{
				Kind:     Error,
				Task:     "error",
				Provider: "mock provider 2",
				Run:      "p2r1",
				Got:      "mock error",
				Details: Details{
					Answer:     AnswerDetails{},
					Validation: ValidationDetails{},
					Error: ErrorDetails{
						Title:     "error",
						Message:   "mock error",
						ToolUsage: map[string]ToolUsage{},
					},
				},
			},
			{
				Kind:     Failure,
				Task:     "failure",
				Provider: "mock provider 2",
				Run:      "p2r1",
				Got:      "saepe aperiam culpa voluptatem est.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation failed",
						Explanation: []string{"mock validation fail"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
			{
				Kind:     Success,
				Task:     "success",
				Provider: "mock provider 2",
				Run:      "p2r1",
				Got:      "aliquam nesciunt et laboriosam.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation success",
						Explanation: []string{"mock validation pass"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
			{
				Kind:     NotSupported,
				Task:     "not_supported",
				Provider: "mock provider 2",
				Run:      "p2r1",
				Got:      "feature not supported by provider: mock not supported",
				Details: Details{
					Answer:     AnswerDetails{},
					Validation: ValidationDetails{},
					Error: ErrorDetails{
						Title:     "not_supported",
						Message:   "mock not supported",
						ToolUsage: map[string]ToolUsage{},
					},
				},
			},
		},
		"mock provider 3": []RunResult{
			{
				Kind:     Success,
				Task:     "success",
				Provider: "mock provider 3",
				Run:      "p3r2",
				Got:      "consectetur doloremque sit quibusdam.",
				Details: Details{
					Answer: AnswerDetails{
						Title:       "success",
						Explanation: []string{"mock success"},
					},
					Validation: ValidationDetails{
						Title:       "validation success",
						Explanation: []string{"mock validation pass"},
						ToolUsage:   map[string]ToolUsage{},
						Method:      ValidationMethodExact,
					},
					Error: ErrorDetails{},
				},
			},
		},
		"mock provider 4": []RunResult{},
	}
	type args struct {
		provider string
	}
	tests := []struct {
		name string
		r    Results
		args args
		want map[string]map[ResultKind][]RunResult
	}{
		{
			name: "multiple runs, multiple results",
			r:    mockResults,
			args: args{
				provider: "mock provider 1",
			},
			want: map[string]map[ResultKind][]RunResult{
				"p1r1": {
					Success: {
						{
							Kind:     Success,
							Task:     "success",
							Provider: "mock provider 1",
							Run:      "p1r1",
							Got:      "provident quas tenetur repellat deserunt ut neque culpa.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation success",
									Explanation: []string{"mock validation pass"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
						{
							Kind:     Success,
							Task:     "success",
							Provider: "mock provider 1",
							Run:      "p1r1",
							Got:      "autem aspernatur pariatur iure accusamus.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation success",
									Explanation: []string{"mock validation pass"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
					Failure: {
						{
							Kind:     Failure,
							Task:     "failure",
							Provider: "mock provider 1",
							Run:      "p1r1",
							Got:      "aperiam assumenda id provident ratione eos molestiae.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation failed",
									Explanation: []string{"mock validation fail"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
				},
				"p1r2": {
					Success: {
						{
							Kind:     Success,
							Task:     "success",
							Provider: "mock provider 1",
							Run:      "p1r2",
							Got:      "provident aperiam quaerat.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation success",
									Explanation: []string{"mock validation pass"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
				},
			},
		},
		{
			name: "single run, multiple results",
			r:    mockResults,
			args: args{
				provider: "mock provider 2",
			},
			want: map[string]map[ResultKind][]RunResult{
				"p2r1": {
					Error: {
						{
							Kind:     Error,
							Task:     "error",
							Provider: "mock provider 2",
							Run:      "p2r1",
							Got:      "mock error",
							Details: Details{
								Answer:     AnswerDetails{},
								Validation: ValidationDetails{},
								Error: ErrorDetails{
									Title:     "error",
									Message:   "mock error",
									ToolUsage: map[string]ToolUsage{},
								},
							},
						},
					},
					Failure: {
						{
							Kind:     Failure,
							Task:     "failure",
							Provider: "mock provider 2",
							Run:      "p2r1",
							Got:      "saepe aperiam culpa voluptatem est.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation failed",
									Explanation: []string{"mock validation fail"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
					Success: {
						{
							Kind:     Success,
							Task:     "success",
							Provider: "mock provider 2",
							Run:      "p2r1",
							Got:      "aliquam nesciunt et laboriosam.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation success",
									Explanation: []string{"mock validation pass"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
					NotSupported: {
						{
							Kind:     NotSupported,
							Task:     "not_supported",
							Provider: "mock provider 2",
							Run:      "p2r1",
							Got:      "feature not supported by provider: mock not supported",
							Details: Details{
								Answer:     AnswerDetails{},
								Validation: ValidationDetails{},
								Error: ErrorDetails{
									Title:     "not_supported",
									Message:   "mock not supported",
									ToolUsage: map[string]ToolUsage{},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "single run, single result",
			r:    mockResults,
			args: args{
				provider: "mock provider 3",
			},
			want: map[string]map[ResultKind][]RunResult{
				"p3r2": {
					Success: {
						{
							Kind:     Success,
							Task:     "success",
							Provider: "mock provider 3",
							Run:      "p3r2",
							Got:      "consectetur doloremque sit quibusdam.",
							Details: Details{
								Answer: AnswerDetails{
									Title:       "success",
									Explanation: []string{"mock success"},
								},
								Validation: ValidationDetails{
									Title:       "validation success",
									Explanation: []string{"mock validation pass"},
									ToolUsage:   map[string]ToolUsage{},
									Method:      ValidationMethodExact,
								},
								Error: ErrorDetails{},
							},
						},
					},
				},
			},
		},
		{
			name: "no runs, no results",
			r:    mockResults,
			args: args{
				provider: "mock provider 4",
			},
			want: map[string]map[ResultKind][]RunResult{},
		},
		{
			name: "unknown provider",
			r:    mockResults,
			args: args{
				provider: "mock provider 5",
			},
			want: map[string]map[ResultKind][]RunResult{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.r.ProviderResultsByRunAndKind(tt.args.provider))
		})
	}
}

func TestTokenUsageEffectiveInputTokens(t *testing.T) {
	tests := []struct {
		name  string
		usage TokenUsage
		want  *int64
	}{
		{
			name: "separate accounting adds the cache counters to input",
			usage: TokenUsage{
				InputTokens:           testutils.Ptr(int64(100)),
				InputCacheWriteTokens: testutils.Ptr(int64(20)),
				InputCacheReadTokens:  testutils.Ptr(int64(30)),
				InputTokenAccounting:  InputTokenAccountingCacheTokensSeparate,
			},
			want: testutils.Ptr(int64(150)),
		},
		{
			name: "absent accounting is treated as separate",
			usage: TokenUsage{
				InputTokens:          testutils.Ptr(int64(100)),
				InputCacheReadTokens: testutils.Ptr(int64(30)),
			},
			want: testutils.Ptr(int64(130)),
		},
		{
			name: "absent accounting with only an input count matches legacy pre-cache data",
			usage: TokenUsage{
				InputTokens: testutils.Ptr(int64(100)),
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "included accounting reports input alone",
			usage: TokenUsage{
				InputTokens:           testutils.Ptr(int64(100)),
				InputCacheWriteTokens: testutils.Ptr(int64(20)),
				InputCacheReadTokens:  testutils.Ptr(int64(30)),
				InputTokenAccounting:  InputTokenAccountingCacheTokensIncluded,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "separate accounting with cache counters only",
			usage: TokenUsage{
				InputCacheReadTokens: testutils.Ptr(int64(30)),
				InputTokenAccounting: InputTokenAccountingCacheTokensSeparate,
			},
			want: testutils.Ptr(int64(30)),
		},
		{
			name: "separate accounting without any cache counters falls back to input alone",
			usage: TokenUsage{
				InputTokens:          testutils.Ptr(int64(100)),
				InputTokenAccounting: InputTokenAccountingCacheTokensSeparate,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "separate accounting with a reported zero cache counter",
			usage: TokenUsage{
				InputTokens:          testutils.Ptr(int64(100)),
				InputCacheReadTokens: testutils.Ptr(int64(0)),
				InputTokenAccounting: InputTokenAccountingCacheTokensSeparate,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name:  "nothing reported",
			usage: TokenUsage{InputTokenAccounting: InputTokenAccountingCacheTokensSeparate},
		},
		{
			name:  "included accounting without an input count",
			usage: TokenUsage{InputCacheReadTokens: testutils.Ptr(int64(30)), InputTokenAccounting: InputTokenAccountingCacheTokensIncluded},
		},
		{
			name:  "included accounting without an input count and without cache counters",
			usage: TokenUsage{InputTokenAccounting: InputTokenAccountingCacheTokensIncluded},
		},
		{
			name:  "unrecognized accounting is unknown",
			usage: TokenUsage{InputTokens: testutils.Ptr(int64(100)), InputTokenAccounting: InputTokenAccounting("future_mode")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.usage.EffectiveInputTokens())
		})
	}
}

func TestTokenUsageGeneratedTokens(t *testing.T) {
	tests := []struct {
		name  string
		usage TokenUsage
		want  *int64
	}{
		{
			name: "included accounting never double counts reasoning",
			usage: TokenUsage{
				OutputTokens:          testutils.Ptr(int64(100)),
				ReasoningTokens:       testutils.Ptr(int64(40)),
				OutputTokenAccounting: OutputTokenAccountingReasoningTokensIncluded,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "absent accounting is treated as included",
			usage: TokenUsage{
				OutputTokens: testutils.Ptr(int64(100)),
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "separate accounting adds reasoning to output",
			usage: TokenUsage{
				OutputTokens:          testutils.Ptr(int64(100)),
				ReasoningTokens:       testutils.Ptr(int64(40)),
				OutputTokenAccounting: OutputTokenAccountingReasoningTokensSeparate,
			},
			want: testutils.Ptr(int64(140)),
		},
		{
			name: "separate accounting with a reported zero reasoning count",
			usage: TokenUsage{
				OutputTokens:          testutils.Ptr(int64(100)),
				ReasoningTokens:       testutils.Ptr(int64(0)),
				OutputTokenAccounting: OutputTokenAccountingReasoningTokensSeparate,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "separate accounting without a reasoning count falls back to output alone",
			usage: TokenUsage{
				OutputTokens:          testutils.Ptr(int64(100)),
				OutputTokenAccounting: OutputTokenAccountingReasoningTokensSeparate,
			},
			want: testutils.Ptr(int64(100)),
		},
		{
			name: "separate accounting with a reasoning counter only",
			usage: TokenUsage{
				ReasoningTokens:       testutils.Ptr(int64(40)),
				OutputTokenAccounting: OutputTokenAccountingReasoningTokensSeparate,
			},
			want: testutils.Ptr(int64(40)),
		},
		{
			name:  "nothing reported",
			usage: TokenUsage{OutputTokenAccounting: OutputTokenAccountingReasoningTokensIncluded},
		},
		{
			name:  "included accounting without an output count",
			usage: TokenUsage{ReasoningTokens: testutils.Ptr(int64(40)), OutputTokenAccounting: OutputTokenAccountingReasoningTokensIncluded},
		},
		{
			name:  "unrecognized accounting is unknown",
			usage: TokenUsage{OutputTokens: testutils.Ptr(int64(100)), OutputTokenAccounting: OutputTokenAccounting("future_mode")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.usage.GeneratedTokens())
		})
	}
}

func TestRunResultGetID(t *testing.T) {
	tests := []struct {
		name      string
		runResult RunResult
		want      string
	}{
		{
			name: "simple case",
			runResult: RunResult{
				Task:     "test-task",
				Provider: "test-provider",
				Run:      "test-run",
			},
			want: "run-test-provider-test-run-test-task",
		},
		{
			name: "with spaces",
			runResult: RunResult{
				Task:     "test task",
				Provider: "test provider",
				Run:      "test run",
			},
			want: "run-test-provider-test-run-test-task",
		},
		{
			name: "with special characters",
			runResult: RunResult{
				Task:     "test!@#$%task",
				Provider: "test&*()provider",
				Run:      "test+=[]{};:'run",
			},
			want: "run-test____provider-test_________run-test_____task",
		},
		{
			name: "with Unicode characters",
			runResult: RunResult{
				Task:     "testλ♥task",
				Provider: "testπøprovider",
				Run:      "test★☆run",
			},
			want: "run-test__provider-test__run-test__task",
		},
		{
			name: "with empty fields",
			runResult: RunResult{
				Task:     "",
				Provider: "",
				Run:      "",
			},
			want: "run---",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.runResult.GetID()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRunnerIntegrationWithValidation(t *testing.T) {
	// Default validation rules.
	defaultRules := config.ValidationRules{
		CaseSensitive:    testutils.Ptr(false),
		IgnoreWhitespace: testutils.Ptr(false),
	}

	// Set up runner.
	runner, err := NewDefaultRunner(context.Background(), []config.ProviderConfig{
		{
			Name: "mock provider 1",
			Runs: []config.RunConfig{
				{Name: "custom", Model: "test-model"}, // uses task name as answer
			},
		},
	}, []config.JudgeConfig{}, nil, zerolog.Nop())
	require.NoError(t, err)

	tests := []struct {
		name           string
		task           config.Task
		wantResultKind ResultKind
	}{
		{
			name: "case insensitive match by default",
			task: config.Task{
				Name:           "Hello_World",
				ExpectedResult: utils.NewValueSet("hello_world"), // should match case insensitively
			},
			wantResultKind: Success,
		},
		{
			name: "task rule override - case sensitive causes failure",
			task: config.Task{
				Name:           "Case_Test",
				ExpectedResult: utils.NewValueSet("case_test"), // won't match due to case difference
				ValidationRules: &config.ValidationRules{
					CaseSensitive: testutils.Ptr(true), // override to case sensitive
				},
			},
			wantResultKind: Failure,
		}, {
			name: "task rule override - ignore whitespace enables match",
			task: config.Task{
				Name:           "white space test",                  // task name contains spaces
				ExpectedResult: utils.NewValueSet("whitespacetest"), // expected without spaces
				ValidationRules: &config.ValidationRules{
					IgnoreWhitespace: testutils.Ptr(true), // override to ignore whitespace
				},
			},
			wantResultKind: Success,
		},
		{
			name: "task rule override - whitespace sensitivity causes failure",
			task: config.Task{
				Name:           "spaced out test",                  // task name contains spaces
				ExpectedResult: utils.NewValueSet("spacedouttest"), // expected without spaces
				ValidationRules: &config.ValidationRules{
					IgnoreWhitespace: testutils.Ptr(false), // override to be whitespace sensitive
				},
			},
			wantResultKind: Failure, // should fail because "spaced out test" != "spacedouttest"
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.task.ResolveValidationRules(defaultRules); err != nil {
				t.Fatalf("failed to resolve validation rules: %v", err)
			}

			results, err := runner.Run(context.Background(), []config.Task{tt.task})
			require.NoError(t, err)

			allResults := results.GetResults()
			require.Contains(t, allResults, "mock provider 1")

			providerResults := allResults["mock provider 1"]
			require.Len(t, providerResults, 1, "Should have exactly one result")

			result := providerResults[0]
			assert.Equal(t, tt.wantResultKind, result.Kind, "Result kind should match expected")
			assert.Equal(t, "custom", result.Run, "Should use custom run")
			assert.Equal(t, tt.task.Name, result.Task, "Task name should match")
		})
	}
}

func TestToLines(t *testing.T) {
	tests := []struct {
		name string
		set  utils.ValueSet
		want [][]string
	}{
		{
			name: "empty set",
			set:  utils.NewValueSet(),
			want: [][]string{},
		},
		{
			name: "single string",
			set:  utils.NewValueSet("single line"),
			want: [][]string{{"single line"}},
		},
		{
			name: "multiple lines",
			set:  utils.NewValueSet("first line\r\nsecond line\nthird line"),
			want: [][]string{{"first line", "second line", "third line"}},
		},
		{
			name: "double newlines",
			set:  utils.NewValueSet("alpha\n\nbeta", "gamma\r\n\r\ndelta"),
			want: [][]string{{"alpha", "", "beta"}, {"gamma", "", "delta"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := toLines(tt.set)
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

func TestMergeResults(t *testing.T) {
	resultA1 := RunResult{Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success, Got: "a1"}
	resultA2 := RunResult{Provider: "ProviderA", Run: "run1", Task: "task2", Kind: Failure, Got: "a2"}
	resultA3 := RunResult{Provider: "ProviderA", Run: "run2", Task: "task1", Kind: Success, Got: "a3"}
	resultB1 := RunResult{Provider: "ProviderB", Run: "run1", Task: "task1", Kind: Success, Got: "b1"}
	resultA1Updated := RunResult{Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success, Got: "a1-updated"}

	t.Run("merge with no overlap", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1}}
		rs2 := Results{"ProviderB": {resultB1}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 2)
		require.Len(t, merged["ProviderA"], 1)
		require.Len(t, merged["ProviderB"], 1)
		assert.Equal(t, "a1", merged["ProviderA"][0].Got)
		assert.Equal(t, "b1", merged["ProviderB"][0].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderB"]["run1"])
	})

	t.Run("merge with full overlap last-in wins", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1}}
		rs2 := Results{"ProviderA": {resultA1Updated}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 1)
		assert.Equal(t, "a1-updated", merged["ProviderA"][0].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 1}, stats.Runs["ProviderA"]["run1"])
	})

	t.Run("merge with partial overlap", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1, resultA2}}
		rs2 := Results{"ProviderA": {resultA1Updated}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 2)
		assert.Equal(t, "a1-updated", merged["ProviderA"][0].Got)
		assert.Equal(t, "a2", merged["ProviderA"][1].Got)
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 1}, stats.Runs["ProviderA"]["run1"])
	})

	t.Run("merge distinct keys same provider", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1}}
		rs2 := Results{"ProviderA": {resultA3}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 2)
		assert.Equal(t, "a1", merged["ProviderA"][0].Got)
		assert.Equal(t, "a3", merged["ProviderA"][1].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge empty results", func(t *testing.T) {
		merged, stats := MergeResults(Results{}, Results{})
		assert.Empty(t, merged)
		assert.Empty(t, stats.Runs)
	})

	t.Run("merge ignores empty provider entries", func(t *testing.T) {
		rs := Results{
			"ProviderA": {},
			"ProviderB": {resultB1},
		}

		merged, stats := MergeResults(rs)
		require.Len(t, merged, 1)
		require.Len(t, stats.Runs, 1)
		assert.NotContains(t, merged, "ProviderA")
		assert.NotContains(t, stats.Runs, "ProviderA")
		require.Len(t, merged["ProviderB"], 1)
		assert.Equal(t, "b1", merged["ProviderB"][0].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderB"]["run1"])
	})

	t.Run("merge keeps provider after earlier empty entry", func(t *testing.T) {
		rs1 := Results{"ProviderA": {}}
		rs2 := Results{"ProviderA": {resultA1}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, stats.Runs, 1)
		require.Len(t, merged["ProviderA"], 1)
		assert.Equal(t, "a1", merged["ProviderA"][0].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run1"])
	})

	t.Run("merge ignores later empty provider entry", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1}}
		rs2 := Results{"ProviderA": {}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, stats.Runs, 1)
		require.Len(t, merged["ProviderA"], 1)
		assert.Equal(t, "a1", merged["ProviderA"][0].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run1"])
	})

	t.Run("merge single input", func(t *testing.T) {
		rs := Results{"ProviderA": {resultA1, resultA2, resultA3}}
		merged, stats := MergeResults(rs)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 3)
		assert.Equal(t, "a1", merged["ProviderA"][0].Got)
		assert.Equal(t, "a2", merged["ProviderA"][1].Got)
		assert.Equal(t, "a3", merged["ProviderA"][2].Got)
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge no inputs", func(t *testing.T) {
		merged, stats := MergeResults()
		assert.Empty(t, merged)
		assert.Empty(t, stats.Runs)
	})

	t.Run("merge groups new tasks with existing run", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1, resultA3}} // run1/task1, run2/task1
		rs2 := Results{"ProviderA": {resultA2}}           // run1/task2

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 3)
		// run1 tasks should be grouped together, not fragmented.
		assert.Equal(t, "a1", merged["ProviderA"][0].Got) // run1/task1 (from rs1)
		assert.Equal(t, "a2", merged["ProviderA"][1].Got) // run1/task2 (from rs2, grouped with run1)
		assert.Equal(t, "a3", merged["ProviderA"][2].Got) // run2/task1 (from rs1)
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge multiple insertions same run", func(t *testing.T) {
		resultA4 := RunResult{Provider: "ProviderA", Run: "run1", Task: "task3", Kind: Success, Got: "a4"}
		rs1 := Results{"ProviderA": {resultA1, resultA3}} // run1/task1, run2/task1
		rs2 := Results{"ProviderA": {resultA2, resultA4}} // run1/task2, run1/task3

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 4)
		// All run1 tasks grouped consecutively.
		assert.Equal(t, "a1", merged["ProviderA"][0].Got) // run1/task1
		assert.Equal(t, "a2", merged["ProviderA"][1].Got) // run1/task2
		assert.Equal(t, "a4", merged["ProviderA"][2].Got) // run1/task3
		assert.Equal(t, "a3", merged["ProviderA"][3].Got) // run2/task1
		assert.Equal(t, RunMergeStats{Total: 3, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 0}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge interleaved runs with updates and insertions", func(t *testing.T) {
		resultRun2Task2 := RunResult{Provider: "ProviderA", Run: "run2", Task: "task2", Kind: Failure, Got: "a5"}
		resultRun2Task1Updated := RunResult{Provider: "ProviderA", Run: "run2", Task: "task1", Kind: Success, Got: "a3-updated"}
		rs1 := Results{"ProviderA": {resultA1, resultA3}}                      // run1/task1, run2/task1
		rs2 := Results{"ProviderA": {resultRun2Task2}}                         // run2/task2
		rs3 := Results{"ProviderA": {resultA2}}                                // run1/task2
		rs4 := Results{"ProviderA": {resultA1Updated, resultRun2Task1Updated}} // updates in both runs

		merged, stats := MergeResults(rs1, rs2, rs3, rs4)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 4)
		assert.Equal(t, "a1-updated", merged["ProviderA"][0].Got)
		assert.Equal(t, "a2", merged["ProviderA"][1].Got)
		assert.Equal(t, "a3-updated", merged["ProviderA"][2].Got)
		assert.Equal(t, "a5", merged["ProviderA"][3].Got)
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 1}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 1}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge updates same task name independently per run", func(t *testing.T) {
		resultRun2Task1Updated := RunResult{Provider: "ProviderA", Run: "run2", Task: "task1", Kind: Success, Got: "a3-updated"}
		rs1 := Results{"ProviderA": {resultA1, resultA3}}
		rs2 := Results{"ProviderA": {resultA1Updated, resultRun2Task1Updated}}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 1)
		require.Len(t, merged["ProviderA"], 2)
		assert.Equal(t, "a1-updated", merged["ProviderA"][0].Got)
		assert.Equal(t, "a3-updated", merged["ProviderA"][1].Got)
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 1}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 1}, stats.Runs["ProviderA"]["run2"])
	})

	t.Run("merge multi-file replacement counts unique updates", func(t *testing.T) {
		resultA1V2 := RunResult{Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success, Got: "a1-v2"}
		resultA1V3 := RunResult{Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success, Got: "a1-v3"}
		rs1 := Results{"ProviderA": {resultA1}}
		rs2 := Results{"ProviderA": {resultA1V2}}
		rs3 := Results{"ProviderA": {resultA1V3}}

		merged, stats := MergeResults(rs1, rs2, rs3)
		require.Len(t, merged["ProviderA"], 1)
		assert.Equal(t, "a1-v3", merged["ProviderA"][0].Got)
		// Updated should be 1 (unique task), not 2 (number of overwrites).
		assert.Equal(t, RunMergeStats{Total: 1, Updated: 1}, stats.Runs["ProviderA"]["run1"])
	})

	t.Run("merge does not mutate inputs", func(t *testing.T) {
		rs1 := Results{"ProviderA": {resultA1, resultA3}}
		rs2 := Results{"ProviderA": {resultA2}, "ProviderB": {resultB1}}
		rs1Before := Results{"ProviderA": append([]RunResult(nil), rs1["ProviderA"]...)}
		rs2Before := Results{
			"ProviderA": append([]RunResult(nil), rs2["ProviderA"]...),
			"ProviderB": append([]RunResult(nil), rs2["ProviderB"]...),
		}

		merged, stats := MergeResults(rs1, rs2)
		require.Len(t, merged, 2)
		assert.Equal(t, RunMergeStats{Total: 2, Updated: 0}, stats.Runs["ProviderA"]["run1"])
		assert.Equal(t, rs1Before, rs1)
		assert.Equal(t, rs2Before, rs2)
	})
}

func TestToTokenUsage(t *testing.T) {
	tests := []struct {
		name string
		in   providers.Usage
		want TokenUsage
	}{
		{
			name: "all fields populated",
			in: providers.Usage{
				InputTokens:           testutils.Ptr(int64(10)),
				OutputTokens:          testutils.Ptr(int64(20)),
				InputCacheWriteTokens: testutils.Ptr(int64(30)),
				InputCacheReadTokens:  testutils.Ptr(int64(40)),
			},
			want: TokenUsage{
				InputTokens:           testutils.Ptr(int64(10)),
				OutputTokens:          testutils.Ptr(int64(20)),
				InputCacheWriteTokens: testutils.Ptr(int64(30)),
				InputCacheReadTokens:  testutils.Ptr(int64(40)),
			},
		},
		{
			name: "all fields populated with large values",
			in: providers.Usage{
				InputTokens:           testutils.Ptr(int64(6297909999937021)),
				OutputTokens:          testutils.Ptr(int64(57709999999423)),
				InputCacheWriteTokens: testutils.Ptr(int64(8802309999911977)),
				InputCacheReadTokens:  testutils.Ptr(int64(1750409999982496)),
			},
			want: TokenUsage{
				InputTokens:           testutils.Ptr(int64(6297909999937021)),
				OutputTokens:          testutils.Ptr(int64(57709999999423)),
				InputCacheWriteTokens: testutils.Ptr(int64(8802309999911977)),
				InputCacheReadTokens:  testutils.Ptr(int64(1750409999982496)),
			},
		},
		{
			name: "only some fields populated",
			in: providers.Usage{
				OutputTokens:         testutils.Ptr(int64(0)),
				InputCacheReadTokens: testutils.Ptr(int64(5)),
			},
			want: TokenUsage{
				OutputTokens:         testutils.Ptr(int64(0)),
				InputCacheReadTokens: testutils.Ptr(int64(5)),
			},
		},
		{
			name: "empty usage",
			in:   providers.Usage{},
			want: TokenUsage{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, toTokenUsage(tt.in))
		})
	}
}

func TestTokenUsageJSONRoundTrip(t *testing.T) {
	original := TokenUsage{
		InputTokens:           testutils.Ptr(int64(4705009999952950)),
		OutputTokens:          testutils.Ptr(int64(8149309999918507)),
		InputCacheWriteTokens: testutils.Ptr(int64(6972209999930278)),
		InputCacheReadTokens:  testutils.Ptr(int64(7772909999922271)),
	}

	data, err := json.Marshal(original)
	require.NoError(t, err)

	var got TokenUsage
	require.NoError(t, json.Unmarshal(data, &got))

	assert.Equal(t, original, got)
}

func TestMergeResultsPreservesTokenUsage(t *testing.T) {
	rs1 := Results{
		"ProviderA": {
			{
				Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success,
				Details: Details{
					Answer: AnswerDetails{
						Usage: TokenUsage{
							InputTokens:           testutils.Ptr(int64(1)),
							OutputTokens:          testutils.Ptr(int64(2)),
							InputCacheWriteTokens: testutils.Ptr(int64(3)),
							InputCacheReadTokens:  testutils.Ptr(int64(4)),
						},
					},
				},
			},
		},
	}
	rs2 := Results{
		"ProviderA": {
			{
				Provider: "ProviderA", Run: "run1", Task: "task1", Kind: Success,
				Details: Details{
					Answer: AnswerDetails{
						Usage: TokenUsage{
							InputTokens:           testutils.Ptr(int64(10)),
							OutputTokens:          testutils.Ptr(int64(20)),
							InputCacheWriteTokens: testutils.Ptr(int64(30)),
							InputCacheReadTokens:  testutils.Ptr(int64(40)),
						},
					},
				},
			},
		},
	}

	merged, _ := MergeResults(rs1, rs2)
	require.Len(t, merged["ProviderA"], 1)
	assert.Equal(t, TokenUsage{
		InputTokens:           testutils.Ptr(int64(10)),
		OutputTokens:          testutils.Ptr(int64(20)),
		InputCacheWriteTokens: testutils.Ptr(int64(30)),
		InputCacheReadTokens:  testutils.Ptr(int64(40)),
	}, merged["ProviderA"][0].Details.Answer.Usage)
}
