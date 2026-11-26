// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

// Package config contains the data models representing the structure of configuration
// and task definition files for the MindTrial application. It provides configuration management
// and handles loading and validation of application settings, provider configurations,
// and task definitions from YAML files.
package config

import (
	"errors"
	"fmt"
	"path"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// OPENAI identifies the OpenAI provider.
	OPENAI string = "openai"
	// OPENROUTER identifies the OpenRouter provider.
	OPENROUTER string = "openrouter"
	// GOOGLE identifies the Google AI provider.
	GOOGLE string = "google"
	// ANTHROPIC identifies the Anthropic provider.
	ANTHROPIC string = "anthropic"
	// DEEPSEEK identifies the DeepSeek provider.
	DEEPSEEK string = "deepseek"
	// MISTRALAI identifies the Mistral AI provider.
	MISTRALAI string = "mistralai"
	// XAI identifies the xAI provider.
	XAI string = "xai"
	// ALIBABA identifies the Alibaba provider.
	ALIBABA string = "alibaba"
	// MOONSHOTAI identifies the Moonshot AI provider.
	MOONSHOTAI string = "moonshotai"
)

// ErrInvalidConfigProperty indicates invalid configuration.
var ErrInvalidConfigProperty = errors.New("invalid configuration property")

// Config represents the top-level configuration structure.
type Config struct {
	// Config contains application-wide settings.
	Config AppConfig `yaml:"config" validate:"required"`
}

// AppConfig defines application-wide settings.
type AppConfig struct {
	// LogFile specifies path to the log file.
	LogFile string `yaml:"log-file" validate:"omitempty,filepath"`

	// OutputDir specifies directory where results will be saved.
	OutputDir string `yaml:"output-dir" validate:"required"`

	// OutputBaseName specifies base filename for result files.
	OutputBaseName string `yaml:"output-basename" validate:"omitempty,filepath"`

	// TaskSource specifies path to the task definitions file.
	TaskSource string `yaml:"task-source" validate:"required,filepath"`

	// Providers lists configurations for AI providers whose models will be used
	// to execute tasks during the trial run.
	Providers []ProviderConfig `yaml:"providers" validate:"required,dive"`

	// Judges lists LLM configurations for semantic evaluation of open-ended task responses.
	Judges []JudgeConfig `yaml:"judges" validate:"omitempty,unique=Name,dive"`

	// Tools lists common tool configurations available to tasks.
	Tools []ToolConfig `yaml:"tools" validate:"omitempty,unique=Name,dive"`

	// Services lists persistent Docker dependencies available to tasks.
	Services []ServiceConfig `yaml:"services" validate:"omitempty,unique=Name,dive"`

	// Validators lists user-defined Docker validators available to tasks.
	Validators []ValidatorConfig `yaml:"validators" validate:"omitempty,unique=Name,dive"`

	// Pricing specifies default token prices inherited by all providers and runs that do
	// not configure their own.
	Pricing *Pricing `yaml:"pricing" validate:"omitempty"`
}

// GetProvidersWithEnabledRuns returns providers with their enabled run configurations.
// Run configurations are resolved using GetRunsResolved before filtering.
// Any disabled run configurations are excluded from the results.
// Providers with no enabled run configurations are excluded from the returned list.
func (ac AppConfig) GetProvidersWithEnabledRuns() []ProviderConfig {
	providers := make([]ProviderConfig, 0, len(ac.Providers))
	for _, provider := range ac.Providers {
		resolved := provider.Resolve(true, ac.Pricing)
		if len(resolved.Runs) > 0 {
			providers = append(providers, resolved)
		}
	}
	return providers
}

// GetJudgesWithEnabledRuns returns judges with their enabled run variant configurations.
// Run variant configurations are resolved using GetRunsResolved before filtering.
// Any disabled run variant configurations are excluded from the results.
// Judges with no enabled run variant configurations are excluded from the returned list.
func (ac AppConfig) GetJudgesWithEnabledRuns() []JudgeConfig {
	judges := make([]JudgeConfig, 0, len(ac.Judges))
	for _, judge := range ac.Judges {
		resolved := judge.Resolve(true, ac.Pricing)
		if len(resolved.Provider.Runs) > 0 {
			judges = append(judges, resolved)
		}
	}
	return judges
}

// ProviderConfig defines settings for an AI provider.
type ProviderConfig struct {
	// Name specifies unique identifier of the provider.
	Name string `yaml:"name" validate:"required,oneof=openai openrouter google anthropic deepseek mistralai xai alibaba moonshotai"`

	// ClientConfig holds provider-specific client settings.
	ClientConfig ClientConfig `yaml:"client-config" validate:"required"`

	// Runs lists run configurations for this provider.
	Runs []RunConfig `yaml:"runs" validate:"required,unique=Name,dive"`

	// MaxParallelRequestsPerMinute enables parallel execution of runs within this provider
	// and limits the aggregate number of API requests per minute across all runs.
	// When set to a value greater than 0, runs execute concurrently with a shared rate limiter.
	// Value of 0 (default) means runs execute sequentially.
	MaxParallelRequestsPerMinute int `yaml:"max-parallel-requests-per-minute" validate:"omitempty,numeric,min=0"`

	// Disabled indicates if all runs should be disabled by default.
	Disabled bool `yaml:"disabled" validate:"omitempty"`

	// RetryPolicy specifies default retry behavior for all runs in this provider.
	RetryPolicy RetryPolicy `yaml:"retry-policy" validate:"omitempty"`

	// Pricing specifies token prices for all runs in this provider, replacing the
	// application-level price list entirely when set. See Pricing.OverriddenBy.
	Pricing *Pricing `yaml:"pricing" validate:"omitempty"`
}

// GetRunsResolved returns runs with retry policies, disabled flags, and prices resolved.
// If RunConfig.RetryPolicy is nil, the parent ProviderConfig.RetryPolicy value is used instead.
// If RunConfig.Disabled is nil, the parent ProviderConfig.Disabled value is used instead.
// Each run's Pricing is resolved from pc.Pricing (this provider's own effective price list,
// see Resolve) and the run's own Pricing, in that order of increasing precedence (see
// Pricing.OverriddenBy).
func (pc ProviderConfig) GetRunsResolved() []RunConfig {
	resolved := make([]RunConfig, 0, len(pc.Runs))
	for _, run := range pc.Runs {
		if run.RetryPolicy == nil {
			run.RetryPolicy = &pc.RetryPolicy
		}
		if run.Disabled == nil {
			run.Disabled = &pc.Disabled
		}
		run.Pricing = pc.Pricing.OverriddenBy(run.Pricing)
		if run.Pricing.IsSet() && run.Pricing.Currency == "" {
			run.Pricing.Currency = defaultPricingCurrency
		}
		resolved = append(resolved, run)
	}
	return resolved
}

// Resolve returns a copy of the provider configuration with its own effective price list
// resolved from appPricing and runs resolved from it (see GetRunsResolved).
// If excludeDisabledRuns is true, only enabled runs are included.
func (pc ProviderConfig) Resolve(excludeDisabledRuns bool, appPricing *Pricing) ProviderConfig {
	resolved := pc
	resolved.Pricing = appPricing.OverriddenBy(pc.Pricing)
	resolved.Runs = resolved.GetRunsResolved()

	if excludeDisabledRuns {
		enabledRuns := make([]RunConfig, 0, len(resolved.Runs))
		for _, run := range resolved.Runs {
			if !*run.Disabled {
				enabledRuns = append(enabledRuns, run)
			}
		}
		resolved.Runs = enabledRuns
	}

	return resolved
}

// ClientConfig is a marker interface for provider-specific configurations.
type ClientConfig interface{}

// OpenAIClientConfig represents OpenAI provider settings.
type OpenAIClientConfig struct {
	// APIKey is the API key for the OpenAI provider.
	APIKey string `yaml:"api-key" validate:"required"`
}

// OpenRouterClientConfig represents OpenRouter provider settings.
type OpenRouterClientConfig struct {
	// APIKey is the API key for the OpenRouter provider.
	APIKey string `yaml:"api-key" validate:"required"`
	// Endpoint specifies the network endpoint URL for the API.
	Endpoint string `yaml:"endpoint" validate:"omitempty,url"`
}

// GetEndpoint returns the endpoint URL for OpenRouter, defaulting to the public API base when not specified.
func (c OpenRouterClientConfig) GetEndpoint() string {
	if c.Endpoint == "" {
		return "https://openrouter.ai/api/v1"
	}
	return c.Endpoint
}

// GoogleAIClientConfig represents Google AI provider settings.
type GoogleAIClientConfig struct {
	// APIKey is the API key for the Google AI generative models provider.
	APIKey string `yaml:"api-key" validate:"required"`
}

// AnthropicClientConfig represents Anthropic provider settings.
type AnthropicClientConfig struct {
	// APIKey is the API key for the Anthropic generative models provider.
	APIKey string `yaml:"api-key" validate:"required"`
	// RequestTimeout specifies the timeout for API requests.
	RequestTimeout *time.Duration `yaml:"request-timeout" validate:"omitempty"`
}

// DeepseekClientConfig represents DeepSeek provider settings.
type DeepseekClientConfig struct {
	// APIKey is the API key for the DeepSeek generative models provider.
	APIKey string `yaml:"api-key" validate:"required"`
	// RequestTimeout specifies the timeout for API requests.
	RequestTimeout *time.Duration `yaml:"request-timeout" validate:"omitempty"`
}

// MistralAIClientConfig represents Mistral AI provider settings.
type MistralAIClientConfig struct {
	// APIKey is the API key for the Mistral AI generative models provider.
	APIKey string `yaml:"api-key" validate:"required"`
}

// XAIClientConfig represents xAI provider settings.
type XAIClientConfig struct {
	// APIKey is the API key for the xAI provider.
	APIKey string `yaml:"api-key" validate:"required"`
}

// AlibabaClientConfig represents Alibaba provider settings.
type AlibabaClientConfig struct {
	// APIKey is the API key for the Alibaba provider.
	APIKey string `yaml:"api-key" validate:"required"`
	// Endpoint specifies the network endpoint URL for the API.
	Endpoint string `yaml:"endpoint" validate:"omitempty,url"`
}

// GetEndpoint returns the endpoint URL, defaulting to Singapore endpoint if not specified.
func (c AlibabaClientConfig) GetEndpoint() string {
	if c.Endpoint == "" {
		return "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"
	}
	return c.Endpoint
}

// MoonshotAIClientConfig represents Moonshot AI provider settings.
type MoonshotAIClientConfig struct {
	// APIKey is the API key for the Moonshot AI provider.
	APIKey string `yaml:"api-key" validate:"required"`
	// Endpoint specifies the network endpoint URL for the API.
	Endpoint string `yaml:"endpoint" validate:"omitempty,url"`
}

// GetEndpoint returns the endpoint URL for Moonshot AI, defaulting to the public API base when not specified.
func (c MoonshotAIClientConfig) GetEndpoint() string {
	if c.Endpoint == "" {
		return "https://api.moonshot.ai/v1"
	}
	return c.Endpoint
}

// ToolConfig represents the configuration for a tool.
type ToolConfig struct {
	// Name is the unique identifier for the tool.
	Name string `yaml:"name" validate:"required"`
	// Image is the name of the Docker image to use for the tool.
	Image string `yaml:"image" validate:"required"`
	// Description describes what the tool does. For optimal LLM understanding and tool selection,
	// provide extremely detailed descriptions including:
	// - What the tool does and its primary purpose
	// - When it should be used (and when it shouldn't)
	// - What each parameter in the schema means and how it affects behavior
	// - Any important caveats, limitations, or side effects
	// - Examples of usage if helpful
	// Aim for 3-4 sentences per tool description. Be specific and avoid ambiguity
	// to help the LLM choose the correct tool and provide appropriate parameters.
	Description string `yaml:"description" validate:"required"`
	// Parameters is the JSON schema for the tool's input parameters. Follow these best practices
	// to improve LLM parameter generation accuracy:
	// - Use standard JSON Schema format with detailed "description" fields for each parameter
	// - Specify precise types (string, integer, boolean, array, object)
	// - Use "enum" arrays for parameters with fixed sets of allowed values
	// - Include examples and constraints in parameter descriptions (e.g., "The city name, e.g., 'San Francisco'")
	// - Clearly mark all required parameters in the "required" array
	// - Use "additionalProperties": false for objects to prevent unexpected parameters
	// - Provide comprehensive descriptions that explain parameter purpose and format
	Parameters map[string]interface{} `yaml:"parameters" validate:"required"`
	// ParameterFiles maps parameter field names to file paths where argument values should be written.
	// This allows passing large or complex data to tools via files instead of inline JSON.
	// The tool's command should read these files as needed.
	ParameterFiles map[string]string `yaml:"parameter-files,omitempty"`
	// AuxiliaryDir specifies the directory path where task files with local access will be automatically available.
	// If set, files with local access attached to a task will be copied to this directory using each file's
	// `TaskFile.Name` exactly as provided.
	// This directory is ephemeral: files are reset between tool calls and do not persist
	// across multiple invocations.
	AuxiliaryDir string `yaml:"auxiliary-dir,omitempty"`
	// SharedDir specifies the directory path that persists across all tool calls within a single task.
	// If set, files created in this directory will be available for any subsequent tool calls but
	// will be removed when the task completes.
	SharedDir string `yaml:"shared-dir,omitempty"`
	// BindMounts attaches existing operator-owned directories only to this container.
	BindMounts []BindMountConfig `yaml:"bind-mounts,omitempty" validate:"omitempty,dive"`
	// Command specifies the command to execute as a list of its components.
	Command []string `yaml:"command,omitempty"`
	// Env specifies additional environment variables to set.
	Env map[string]string `yaml:"env,omitempty"`
	// Dependencies lists task-scoped services this tool can access.
	Dependencies []ServiceDependency `yaml:"dependencies,omitempty" validate:"omitempty,unique=Service,dive"`
}

// ServiceEndpointConfig describes the network endpoint exported by a service.
type ServiceEndpointConfig struct {
	// Scheme specifies the URL scheme used by dependent consumers. It defaults to HTTP when omitted.
	Scheme string `yaml:"scheme" validate:"omitempty,oneof=http https"`
	// Port specifies the container port on which the service accepts dependent consumer connections.
	Port int `yaml:"port" validate:"required,min=1,max=65535"`
}

// GetScheme returns the endpoint scheme, defaulting to HTTP.
func (c ServiceEndpointConfig) GetScheme() string {
	if c.Scheme == "" {
		return "http"
	}
	return c.Scheme
}

// ServiceDependency binds a tool or validator to a task-scoped service.
type ServiceDependency struct {
	// Service is the name of the service the consumer depends on.
	Service string `yaml:"service" validate:"required"`
	// Env maps consumer environment variable names to templates resolved from the running service instance.
	Env map[string]string `yaml:"env,omitempty"`
}

// ServiceConfig defines a persistent Docker dependency owned by one task attempt.
type ServiceConfig struct {
	// Name is the unique identifier used by task inputs and consumer dependencies.
	Name string `yaml:"name" validate:"required"`
	// Image is the Docker image used to run the service.
	Image string `yaml:"image" validate:"required"`
	// BindMounts attaches existing operator-owned directories only to this container.
	BindMounts []BindMountConfig `yaml:"bind-mounts,omitempty" validate:"omitempty,dive"`
	// Command overrides the image command used to start the service.
	Command []string `yaml:"command,omitempty"`
	// Env specifies static environment variables applied to every instance of the service.
	Env map[string]string `yaml:"env,omitempty"`
	// Endpoint describes how dependent consumers address the service on its private network.
	Endpoint *ServiceEndpointConfig `yaml:"endpoint" validate:"required"`
	// InputEnv declares task-configurable inputs and maps each logical input name to a service environment variable.
	InputEnv map[string]string `yaml:"input-env,omitempty"`
	// Healthcheck is the command executed in the service container to determine readiness.
	Healthcheck []string `yaml:"healthcheck,omitempty"`
	// StartupTimeout is the maximum time a service with a healthcheck may take to become ready.
	// If nil, DefaultServiceStartupTimeout applies.
	StartupTimeout *time.Duration `yaml:"startup-timeout" validate:"omitempty,gt=0"`
	// MaxMemoryMB is the maximum memory available to the service container in MB. If nil, there is no memory limit.
	MaxMemoryMB *int `yaml:"max-memory-mb" validate:"omitempty,min=1"`
	// CpuPercent is the CPU limit as a percentage of total host CPU. If nil, there is no CPU limit.
	CpuPercent *int `yaml:"cpu-percent" validate:"omitempty,min=1,max=100"`
}

// DefaultServiceStartupTimeout is the readiness deadline of services that do not configure a startup timeout.
const DefaultServiceStartupTimeout = 15 * time.Second

// GetStartupTimeout returns the configured startup timeout, or DefaultServiceStartupTimeout when unset.
func (c ServiceConfig) GetStartupTimeout() time.Duration {
	if c.StartupTimeout == nil {
		return DefaultServiceStartupTimeout
	}
	return *c.StartupTimeout
}

// ValidatorConfig defines a trusted Docker-backed custom validator.
type ValidatorConfig struct {
	// Name is the unique identifier referenced by task validation rules.
	Name string `yaml:"name" validate:"required"`
	// Image is the Docker image used to run the validator.
	Image string `yaml:"image" validate:"required"`
	// BindMounts attaches existing operator-owned directories only to this container.
	BindMounts []BindMountConfig `yaml:"bind-mounts,omitempty" validate:"omitempty,dive"`
	// Command overrides the image command used to run validation. Each argument may use
	// custom-validator template variables and is passed directly to Docker without shell expansion.
	// Prefer TemplateFiles for values that may be large or contain arbitrary bytes, such as candidate responses.
	Command []string `yaml:"command,omitempty"`
	// Env specifies environment variables supplied to the validator container. Values may use
	// custom-validator template variables.
	Env map[string]string `yaml:"env,omitempty"`
	// Dependencies lists task-scoped services the validator may access.
	Dependencies []ServiceDependency `yaml:"dependencies,omitempty" validate:"omitempty,unique=Service,dive"`
	// Timeout is the maximum duration allowed for one validator execution. If nil, there is no timeout.
	Timeout *time.Duration `yaml:"timeout" validate:"omitempty,gt=0"`
	// MaxMemoryMB is the maximum memory available to the validator container in MB. If nil, there is no memory limit.
	MaxMemoryMB *int `yaml:"max-memory-mb" validate:"omitempty,min=1"`
	// CpuPercent is the CPU limit as a percentage of total host CPU. If nil, there is no CPU limit.
	CpuPercent *int `yaml:"cpu-percent" validate:"omitempty,min=1,max=100"`
	// TemplateFiles lists files rendered from custom-validator template variables for each validation
	// and mounted read-only into the validator container.
	TemplateFiles []ValidatorTemplateFile `yaml:"template-files,omitempty" validate:"omitempty,dive"`
}

// ValidatorTemplateFile defines a file whose content is rendered from a template for each validation.
type ValidatorTemplateFile struct {
	// Path is the absolute path of the file inside the validator container.
	Path string `yaml:"path" validate:"required"`
	// Template is the template rendered to produce the file content.
	Template string `yaml:"template" validate:"required"`
}

// Validate checks that every template file targets a unique absolute container path.
func (vc ValidatorConfig) Validate() error {
	targetPaths := make(map[string]bool, len(vc.TemplateFiles))
	for _, file := range vc.TemplateFiles {
		if !path.IsAbs(file.Path) {
			return fmt.Errorf("%w: template file path %q must be an absolute container path", ErrInvalidConfigProperty, file.Path)
		}
		targetPath := path.Clean(file.Path)
		if targetPaths[targetPath] {
			return fmt.Errorf("%w: template file path %q is not unique", ErrInvalidConfigProperty, file.Path)
		}
		targetPaths[targetPath] = true
	}
	return nil
}

// RunConfig defines settings for a single run configuration.
type RunConfig struct {
	// Name is a display-friendly identifier shown in results.
	Name string `yaml:"name" validate:"required"`

	// Model specifies target model's identifier.
	Model string `yaml:"model" validate:"required"`

	// MaxRequestsPerMinute limits the number of API requests per minute sent to this specific model.
	// Value of 0 means no rate limiting will be applied.
	MaxRequestsPerMinute int `yaml:"max-requests-per-minute" validate:"omitempty,numeric,min=0"`

	// Disabled indicates if this run configuration should be skipped.
	// If set, overrides the parent ProviderConfig.Disabled value.
	Disabled *bool `yaml:"disabled" validate:"omitempty"`

	// TextOnly skips tasks that require native file input to the model API.
	// When enabled, only tasks without native file input will be executed.
	// Tasks with files that are only available to local tools (access: [local]) are still executed.
	TextOnly bool `yaml:"text-only" validate:"omitempty"`

	// DisableStructuredOutput forces text response format and expects the model to return
	// the final answer directly without the structured Result wrapper (title, explanation, final_answer).
	// When enabled:
	// - Providers use plain text response format instead of JSON schema.
	// - If model parameters explicitly set a non-text response format, the provider returns ErrFeatureNotSupported.
	// - Tasks with schema-based response-result-format are skipped.
	// - Cannot be used with judge configurations.
	DisableStructuredOutput bool `yaml:"disable-structured-output" validate:"omitempty"`

	// ModelParams holds any model-specific configuration parameters.
	ModelParams ModelParams `yaml:"model-parameters" validate:"omitempty"`

	// RetryPolicy specifies retry behavior on transient errors.
	// If set, overrides the parent ProviderConfig.RetryPolicy value.
	RetryPolicy *RetryPolicy `yaml:"retry-policy" validate:"omitempty"`

	// Pricing specifies token prices for this run, replacing the provider-level price
	// list entirely when set. See Pricing.OverriddenBy.
	Pricing *Pricing `yaml:"pricing" validate:"omitempty"`
}

// RetryPolicy defines retry behavior on transient errors.
type RetryPolicy struct {
	// MaxRetryAttempts specifies the maximum number of retry attempts.
	// Value of 0 means no retry attempts will be made.
	MaxRetryAttempts uint `yaml:"max-retry-attempts" validate:"omitempty,min=0"`

	// InitialDelaySeconds specifies the initial delay in seconds before the first retry attempt.
	InitialDelaySeconds int `yaml:"initial-delay-seconds" validate:"omitempty,gt=0"`
}

// defaultPricingCurrency is used when prices are configured without an explicit currency.
const defaultPricingCurrency = "USD"

// Pricing defines static token prices used to estimate run costs. Rates are per million
// tokens. A price list is inherited as a whole from the application, provider and run
// levels: the nearest level that configures any field (including just Currency) is used
// in its entirety, rather than merging individual fields across levels. This is
// deliberate: a price list is one coherent quote (e.g. for a specific model), and its
// rates are rarely independent of one another, so overriding just one field at a more
// specific level while inheriting the rest from another risks mixing rates that were never
// quoted together (and, concretely, could pair a rate with a currency it wasn't quoted
// in). To override a single rate, restate the full price list at that level. An unset rate
// is unknown and makes any estimate that depends on it unavailable; zero is a valid free
// rate.
type Pricing struct {
	// Currency is the ISO 4217 code the rates are expressed in.
	// Defaults to USD when prices are configured without one.
	Currency string `yaml:"currency" validate:"omitempty,len=3,alpha"`

	// InputPerMillion is the price per million uncached input tokens.
	InputPerMillion *float64 `yaml:"input-per-million" validate:"omitempty,gte=0"`

	// OutputPerMillion is the price per million generated output tokens.
	OutputPerMillion *float64 `yaml:"output-per-million" validate:"omitempty,gte=0"`

	// CacheReadPerMillion is the price per million input tokens read from a prompt cache.
	// Falls back to InputPerMillion when unset.
	CacheReadPerMillion *float64 `yaml:"cache-read-per-million" validate:"omitempty,gte=0"`

	// CacheWritePerMillion is the price per million input tokens written to a prompt cache.
	// Falls back to InputPerMillion when unset.
	CacheWritePerMillion *float64 `yaml:"cache-write-per-million" validate:"omitempty,gte=0"`

	// ReasoningPerMillion is the price per million reasoning tokens.
	// Falls back to OutputPerMillion when unset.
	ReasoningPerMillion *float64 `yaml:"reasoning-per-million" validate:"omitempty,gte=0"`
}

// OverriddenBy returns a copy of other if configured (non-nil), otherwise a copy of these
// (nil if neither is configured). The price list is replaced as a whole, never merged
// field-by-field like the other MergeWith implementations in this package: a price list is
// one coherent quote, so overriding a single rate risks mixing rates that were never quoted
// together. The result is always a copy, safe for callers to mutate without affecting a
// price list shared by another level.
func (these *Pricing) OverriddenBy(other *Pricing) *Pricing {
	winner := these
	if other != nil {
		winner = other
	}
	if winner == nil {
		return nil
	}
	copied := *winner
	return &copied
}

// IsSet reports whether any price is configured. A currency alone is not a price, so it
// does not by itself make the price list usable for estimating costs. A nil price list
// reports false.
func (p *Pricing) IsSet() bool {
	return p != nil && (p.InputPerMillion != nil || p.OutputPerMillion != nil || p.CacheReadPerMillion != nil ||
		p.CacheWritePerMillion != nil || p.ReasoningPerMillion != nil)
}

// Validate reports an error if Currency is set without any price, since a currency with
// nothing priced in it can never contribute to a cost estimate and is most likely a
// mistake (e.g. a price list that lost its rates but kept its currency override). A nil
// price list is valid.
func (p *Pricing) Validate() error {
	if p != nil && p.Currency != "" && !p.IsSet() {
		return fmt.Errorf("%w: currency specified without any price", ErrInvalidConfigProperty)
	}
	return nil
}

// ModelParams is a marker interface for model-specific parameters.
type ModelParams interface{}

// OpenAIModelParams represents OpenAI model-specific settings.
type OpenAIModelParams struct {
	// ReasoningEffort controls effort level on reasoning for reasoning models.
	// Valid values are: "none", "minimal", "low", "medium", "high", "xhigh", "max".
	// The "max" level is supported on GPT-5.6 and later reasoning models.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=none minimal low medium high xhigh max"`

	// ReasoningContext controls which prior reasoning items are reused across
	// conversation turns (persisted reasoning). Valid values are: "auto",
	// "current_turn", "all_turns". Supported on GPT-5.6 and later reasoning models.
	ReasoningContext *string `yaml:"reasoning-context" validate:"omitempty,oneof=auto current_turn all_turns"`

	// ReasoningMode selects an alternate reasoning execution mode. Currently the
	// only supported value is "pro", which performs additional model work before
	// returning a single final answer. This increases latency and token usage;
	// use selectively for demanding tasks where the marginal quality gain
	// matters. Supported on GPT-5.6 and later models.
	ReasoningMode *string `yaml:"reasoning-mode" validate:"omitempty,oneof=pro"`

	// ReasoningSummary controls whether the Responses API returns a user-facing
	// summary of the model's reasoning. Valid values: "auto", "concise",
	// "detailed". When omitted, the model's default applies.
	ReasoningSummary *string `yaml:"reasoning-summary" validate:"omitempty,oneof=auto concise detailed"`

	// Verbosity determines how many output tokens are generated.
	// Valid values are: "low", "medium", "high".
	// Note: May not be supported by legacy models.
	Verbosity *string `yaml:"verbosity" validate:"omitempty,oneof=low medium high"`

	// TextResponseFormat indicates whether to use plain-text response format
	// for compatibility with models that do not support JSON.
	TextResponseFormat bool `yaml:"text-response-format" validate:"omitempty"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 2.0, with lower values making the output more focused and deterministic.
	// The default value is 1.0.
	// It is generally recommended to alter this or `TopP` but not both.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// The default value is 1.0.
	// It is generally recommended to alter this or `Temperature` but not both.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use new tokens,
	// increasing the model's likelihood to talk about new topics.
	// The default value is 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use less frequent tokens,
	// decreasing the model's likelihood to repeat the same line verbatim.
	// The default value is 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// MaxCompletionTokens controls the maximum number of tokens available to the model for generating a response,
	// including visible output tokens and reasoning tokens.
	MaxCompletionTokens *int32 `yaml:"max-completion-tokens" validate:"omitempty,min=1"`

	// MaxTokens controls the maximum number of tokens available to the model for generating a response.
	// This field is for internal use only and not exposed in YAML configuration.
	//
	// Deprecated: Use `MaxCompletionTokens` instead for user configuration.
	MaxTokens *int32 `yaml:"-"`

	// Seed makes text generation more deterministic. If specified, the system will
	// attempt to return the same result for the same inputs with the same seed value and parameters.
	// This field is for internal use only and not exposed in YAML configuration.
	Seed *int64 `yaml:"-"`
}

// ModelResponseFormat configures how a model should format its responses.
type ModelResponseFormat string

const (
	// ResponseFormatJSONSchema uses strict schema-based structured outputs (default).
	ModelResponseFormatJSONSchema ModelResponseFormat = "json-schema"
	// ResponseFormatJSONObject uses json_object mode (no schema validation).
	ModelResponseFormatJSONObject ModelResponseFormat = "json-object"
	// ResponseFormatText uses plain text response format (least reliable).
	ModelResponseFormatText ModelResponseFormat = "text"
)

// OpenRouterModelParams represents OpenRouter model-specific settings.
//
// OpenRouter accepts a superset of OpenAI-compatible chat completion parameters.
// MindTrial supports a typed subset of commonly used parameters and also allows
// passing through arbitrary OpenRouter/model-specific parameters via Extra.
type OpenRouterModelParams struct {
	// ResponseFormat configures how the model should format the response.
	//
	// OpenRouter exposes this via the `response_format` request field.
	// - "json-schema": request structured outputs using a JSON schema (default)
	// - "json-object": request valid JSON output (no schema validation)
	// - "text": plain text output
	//
	// Note: MindTrial controls OpenRouter's `response_format` request field to ensure
	// it can reliably parse results. Use this enum instead of passing `response_format`
	// via Extra.
	ResponseFormat *ModelResponseFormat `yaml:"response-format" validate:"omitempty,oneof=json-schema json-object text"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 2.0, with lower values making the output more focused and deterministic.
	// The default value is 1.0.
	// It is generally recommended to alter this or `TopP` but not both.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP limits token selection to the smallest set whose probabilities sum to P.
	// Range: 0.0 to 1.0. Default: 1.0.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// TopK limits token selection to the top K candidates.
	// Value 0 disables this setting.
	// Range: 0 or above. Default: 0.
	TopK *int32 `yaml:"top-k" validate:"omitempty,min=0"`

	// MinP filters tokens below a minimum probability relative to the most likely token.
	// Range: 0.0 to 1.0. Default: 0.0.
	MinP *float32 `yaml:"min-p" validate:"omitempty,min=0,max=1"`

	// TopA considers only tokens with sufficiently high probability relative to the most likely token.
	// Range: 0.0 to 1.0. Default: 0.0.
	TopA *float32 `yaml:"top-a" validate:"omitempty,min=0,max=1"`

	// PresencePenalty adjusts how often the model repeats tokens already used in the input.
	// Range: -2.0 to 2.0. Default: 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty controls repetition based on how often tokens appear in the input.
	// Range: -2.0 to 2.0. Default: 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// RepetitionPenalty reduces repetition of tokens from the input.
	// Range: 0.0 to 2.0. Default: 1.0.
	RepetitionPenalty *float32 `yaml:"repetition-penalty" validate:"omitempty,min=0,max=2"`

	// MaxTokens sets an upper limit on the number of tokens the model can generate.
	// Range: 1 or above. The maximum usable value is model context length minus prompt length.
	// Mutually exclusive with MaxCompletionTokens.
	MaxTokens *int32 `yaml:"max-tokens" validate:"omitempty,min=1,excluded_with=MaxCompletionTokens"`

	// MaxCompletionTokens sets the modern upper limit on generated tokens.
	// Range: 1 or above. Default: model-dependent.
	// Mutually exclusive with MaxTokens.
	MaxCompletionTokens *int32 `yaml:"max-completion-tokens" validate:"omitempty,min=1,excluded_with=MaxTokens"`

	// ReasoningEffort controls reasoning depth for supported OpenRouter models.
	// Valid values: "none", "minimal", "low", "medium", "high", "xhigh", "max".
	// Default: model-dependent.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=none minimal low medium high xhigh max"`

	// Seed enables deterministic sampling when supported.
	Seed *int64 `yaml:"seed" validate:"omitempty"`

	// ParallelToolCalls enables parallel function calling during tool use.
	// Default: true.
	ParallelToolCalls *bool `yaml:"parallel-tool-calls" validate:"omitempty"`

	// Verbosity constrains how verbose the model's response should be.
	// Values: "low", "medium", "high". Default: "medium".
	Verbosity *string `yaml:"verbosity" validate:"omitempty,oneof=low medium high"`

	// ServerTools lists provider-managed (server-side) tools to inject into every
	// request for this run. Each tool is appended to the request's tools array
	// alongside any enabled local tools. Use Extra to pass tool_choice if needed
	// (e.g., tool_choice: required to guarantee a tool is invoked on every request).
	ServerTools []ServerToolConfig `yaml:"server-tools" validate:"omitempty,dive"`

	// Extra holds arbitrary OpenRouter/model-specific parameters.
	//
	// These values are attached to the outgoing request JSON using the OpenAI SDK's
	// SetExtraFields helper. If both a typed parameter and an equivalent extra parameter
	// are specified (e.g., MaxTokens and max_tokens in Extra), the extra parameter takes
	// precedence and the API receives the extra parameter's value.
	Extra map[string]any `yaml:",inline"`
}

// ServerToolConfig defines a provider-managed (server-side) tool to inject into
// every request for a run. Unlike local Docker-based tools, server tools are
// executed by the API provider, not MindTrial. The Type field identifies the
// tool; Parameters is optional and tool-type-specific.
type ServerToolConfig struct {
	// Type is the server tool identifier (e.g. "openrouter:fusion").
	Type string `yaml:"type" validate:"required"`
	// Parameters holds optional tool-specific configuration passed verbatim to the
	// API. The accepted fields depend on the tool type.
	Parameters map[string]any `yaml:"parameters" validate:"omitempty"`
}

// GoogleAIModelParams represents Google AI model-specific settings.
type GoogleAIModelParams struct {
	// TextResponseFormat indicates whether to use plain-text response format
	// for compatibility with models that do not support JSON.
	// This setting applies to all tasks, including those with and without tools enabled.
	TextResponseFormat bool `yaml:"text-response-format" validate:"omitempty"`

	// TextResponseFormatWithTools forces plain-text response format when tools are enabled.
	// If true, forces plain-text mode when tools are used (required for pre-Gemini 3 models).
	// If false or unset, uses JSON schema mode with tools (Gemini 3+ default behavior).
	// This setting only applies to tasks with tools enabled.
	TextResponseFormatWithTools bool `yaml:"text-response-format-with-tools" validate:"omitempty"`

	// ThinkingLevel controls the maximum depth of the model's internal reasoning process.
	// Valid values: "minimal", "low", "medium", "high". The default is model-dependent.
	// - "minimal": Minimizes reasoning for lowest latency; does not guarantee thinking is disabled
	// - "low": Minimizes latency and cost, best for simple instruction following
	// - "medium": Balances reasoning depth and latency
	// - "high": Maximizes reasoning depth, the model may take longer but output is more carefully reasoned
	ThinkingLevel *string `yaml:"thinking-level" validate:"omitempty,oneof=minimal low medium high"`

	// ThinkingSummaries controls whether summaries of the model's internal reasoning are returned.
	// Valid values: "auto" (include summaries when available), "none" (no summaries).
	// Available summaries are logged at info level. If unspecified, the model default applies.
	ThinkingSummaries *string `yaml:"thinking-summaries" validate:"omitempty,oneof=auto none"`

	// MediaResolution controls the maximum number of tokens allocated per input image.
	// Valid values: "low", "medium", "high", "ultra_high". Higher resolutions improve fine text reading
	// and small detail identification but increase token usage and latency.
	// A per-file image-detail setting takes precedence over this value; "auto" lets the model decide.
	// Documents (e.g. PDF) are not affected.
	// If unspecified, the model uses optimal defaults based on media type.
	MediaResolution *string `yaml:"media-resolution" validate:"omitempty,oneof=low medium high ultra_high"`

	// MaxOutputTokens limits the combined number of thinking and output tokens the model can generate
	// in a response. The response is cut off once the limit is reached, so it must be high enough
	// not to truncate the answer.
	MaxOutputTokens *int32 `yaml:"max-output-tokens" validate:"omitempty,min=1"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 2.0, with lower values making the output more focused and deterministic.
	// The default value is typically around 1.0.
	//
	// Deprecated: The Interactions API deprecates this parameter and may ignore it.
	// It is still sent to the API, and a warning is logged.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// The default value is typically around 1.0.
	//
	// Deprecated: The Interactions API deprecates this parameter and may ignore it.
	// It is still sent to the API, and a warning is logged.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// TopK limits response tokens to top K options for each token position.
	// Higher values allow more diverse outputs by considering more token options.
	//
	// Deprecated: Not supported by the Interactions API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	TopK *int32 `yaml:"top-k" validate:"omitempty,min=0"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Positive values discourage the use of tokens that have already been used in the response,
	// increasing the vocabulary. Negative values encourage the use of tokens that have already been used.
	// This penalty is binary on/off and not dependent on the number of times the token is used.
	//
	// Deprecated: Not supported by the Interactions API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	// Positive values discourage the use of tokens that have already been used, proportional to
	// the number of times the token has been used. Negative values encourage the model to reuse tokens.
	// This differs from PresencePenalty as it scales with frequency.
	//
	// Deprecated: Not supported by the Interactions API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty"`

	// Seed is used for deterministic generation. When set to a specific value, the model
	// makes a best effort to provide the same response for repeated requests.
	// If not set, a randomly generated seed is used.
	Seed *int32 `yaml:"seed" validate:"omitempty"`
}

// AnthropicModelParams represents Anthropic model-specific settings.
type AnthropicModelParams struct {
	// MaxTokens controls the maximum number of tokens available to the model for generating a response.
	// This includes the thinking budget for reasoning models.
	MaxTokens *int64 `yaml:"max-tokens" validate:"omitempty,min=0"`

	// ThinkingBudgetTokens enables extended thinking with a fixed token budget, giving the model
	// more reasoning capacity on complex tasks. Must be at least 1024 and less than MaxTokens.
	// Ignored when Effort is also set. When neither is set, behavior depends on the model default.
	//
	// Deprecated: Claude Opus 4.7+ removed fixed thinking budgets; setting this returns a 400 error.
	// Use Effort with adaptive thinking instead. Retained for backward compatibility with older models.
	ThinkingBudgetTokens *int64 `yaml:"thinking-budget-tokens" validate:"omitempty,min=1024,ltfield=MaxTokens"`

	// Effort enables adaptive extended thinking and guides how deeply the model reasons before responding,
	// from quick answers ("low") to thorough multi-step reasoning ("max").
	// Valid values: "low", "medium", "high", "xhigh", "max".
	// When neither this nor ThinkingBudgetTokens is set, behavior depends on the model default.
	// When set, ThinkingBudgetTokens is ignored.
	// Use MaxTokens to cap total output (thinking + response text).
	// The "xhigh" level is recommended for coding and agentic use cases on Claude Opus 4.7+.
	Effort *string `yaml:"effort" validate:"omitempty,oneof=low medium high xhigh max"`

	// Thinking explicitly overrides the thinking mode when supported.
	//
	// Accepted values:
	//   - "disabled": explicitly disable thinking; cannot be combined with ThinkingBudgetTokens, or with Effort levels greater than "high"
	//   - "between_tools": disables up-front thinking while preserving progress thinking between tool calls; supports Effort up to "high" and cannot be combined with ThinkingBudgetTokens
	//
	// When omitted, the model's default thinking behaviour is used unless
	// Effort or ThinkingBudgetTokens requests an explicit mode.
	Thinking *string `yaml:"thinking" validate:"omitempty,oneof=disabled between_tools"`

	// ThinkingDisplay controls whether user-facing thinking summaries are returned.
	// Valid values: "summarized", "omitted". When not set, the model's default
	// display mode applies.
	// It requires an explicit adaptive configuration through Effort or an
	// explicit ThinkingBudgetTokens value. Disabled and between-tools modes
	// do not support this field.
	ThinkingDisplay *string `yaml:"thinking-display" validate:"omitempty,oneof=summarized omitted"`

	// Temperature controls the randomness or "creativity" of responses.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// The default value is 1.0.
	// It is generally recommended to alter this or `TopP` but not both.
	//
	// Deprecated: Claude Opus 4.7+ rejects non-default values with a 400 error.
	// Retained for backward compatibility with older models.
	Temperature *float64 `yaml:"temperature" validate:"omitempty,min=0,max=1"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// You usually only need to use `Temperature`.
	//
	// Deprecated: Claude Opus 4.7+ rejects non-default values with a 400 error.
	// Retained for backward compatibility with older models.
	TopP *float64 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// TopK limits response tokens to top K options for each token position.
	// Higher values allow more diverse outputs by considering more token options.
	// You usually only need to use `Temperature`.
	//
	// Deprecated: Claude Opus 4.7+ rejects any value with a 400 error.
	// Retained for backward compatibility with older models.
	TopK *int64 `yaml:"top-k" validate:"omitempty,min=0"`

	// Stream enables streaming mode for the API response.
	// Streaming is recommended for requests with large MaxTokens values, especially
	// when extended thinking is enabled, to prevent HTTP timeouts on long-running requests.
	// When enabled, responses are streamed incrementally and buffered internally
	// before processing. This is functionally transparent to the user.
	Stream bool `yaml:"stream" validate:"omitempty"`

	// LegacyStructuredOutput enables tool-based structured output as a workaround
	// for models that have difficulty producing valid responses with native JSON schema
	// output when extended thinking is enabled. When set, the provider registers a
	// submit_response tool and instructs the model to use it instead of relying
	// on output_config.format constrained decoding.
	LegacyStructuredOutput bool `yaml:"legacy-structured-output" validate:"omitempty"`

	// PromptCacheTTL enables Anthropic prompt caching and selects the cache
	// lifetime. When set, MindTrial enables top-level automatic caching and
	// places one explicit cache breakpoint on the most reusable request
	// prefix.
	//
	// Supported values are "5m" and "1h". When omitted or empty, MindTrial
	// does not add prompt cache controls.
	PromptCacheTTL *string `yaml:"prompt-cache-ttl" validate:"omitempty,oneof=5m 1h"`
}

// DeepseekModelParams represents DeepSeek model-specific settings.
type DeepseekModelParams struct {
	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 2.0, with lower values making the output more focused.
	// The default value is 1.0.
	// Recommended values by use case:
	// - 0.0: Coding / Math (best for precise, deterministic outputs)
	// - 1.0: Data Cleaning / Data Analysis
	// - 1.3: General Conversation / Translation
	// - 1.5: Creative Writing / Poetry (more varied and creative outputs)
	// Note: silently ignored by V4 and newer models when thinking mode is enabled.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// You usually only need to use `Temperature`.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use new tokens,
	// increasing the model's likelihood to talk about new topics.
	// The default value is 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use less frequent tokens,
	// decreasing the model's likelihood to repeat the same line verbatim.
	// The default value is 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// Thinking toggles the reasoning (thinking) capability for V4 and newer thinking-capable
	// models. Accepted values are "enabled" (default for V4 models) and "disabled".
	// When thinking is enabled, the model produces chain-of-thought reasoning before the final
	// answer. Note: temperature, top-p, presence-penalty, and frequency-penalty are silently
	// ignored in thinking mode.
	Thinking *string `yaml:"thinking" validate:"omitempty,oneof=enabled disabled"`

	// ReasoningEffort controls how deeply the model reasons in thinking mode.
	// Accepted values: "low", "medium", "high", "xhigh", "max". The server defaults
	// to "high" when omitted. Note: at this time only "high" and "max" are distinct
	// effective values — "low" and "medium" are mapped to "high", and "xhigh" is
	// mapped to "max".
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=low medium high xhigh max"`

	// MaxTokens controls the maximum number of tokens generated by the model.
	MaxTokens *int32 `yaml:"max-tokens" validate:"omitempty,min=1"`
}

// MistralAIModelParams represents Mistral AI model-specific settings.
type MistralAIModelParams struct {
	// ReasoningEffort controls reasoning depth for supported Mistral models.
	// Valid values: "none", "minimal", "low", "medium", "high", "xhigh".
	// Default: model-dependent.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=none minimal low medium high xhigh"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 1.5, with lower values making the output more focused and deterministic.
	// The default value varies depending on the model.
	// It is generally recommended to alter this or `TopP` but not both.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=1.5"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// The default value is 1.0.
	// It is generally recommended to alter this or `Temperature` but not both.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// MaxTokens controls the maximum number of tokens to generate in the completion.
	// The token count of the prompt plus max_tokens cannot exceed the model's context length.
	MaxTokens *int32 `yaml:"max-tokens" validate:"omitempty,min=0"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use new tokens,
	// increasing the model's likelihood to talk about new topics.
	// The default value is 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use less frequent tokens,
	// decreasing the model's likelihood to repeat the same line verbatim.
	// The default value is 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// RandomSeed provides the seed to use for random sampling.
	// If set, requests will generate deterministic results.
	RandomSeed *int32 `yaml:"random-seed" validate:"omitempty"`

	// PromptMode sets the prompt mode for the request.
	// When set to "reasoning", a system prompt will be used to instruct the model to reason if supported.
	PromptMode *string `yaml:"prompt-mode" validate:"omitempty,oneof=reasoning"`

	// SafePrompt controls whether to inject a safety prompt before all conversations.
	SafePrompt *bool `yaml:"safe-prompt" validate:"omitempty"`
}

// XAIModelParams represents xAI model-specific settings.
type XAIModelParams struct {
	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Notes: Higher values (e.g. 0.8) make outputs more random; lower values
	// (e.g. 0.2) make outputs more focused and deterministic.
	// Valid range: 0.0 — 2.0. Default: 1.0.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP controls diversity via nucleus sampling (probability mass cutoff).
	// Notes: Use either Temperature or TopP, not both, for sampling control.
	// Valid range: 0.0 — 1.0. Default: 1.0.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// MaxCompletionTokens controls the maximum number of visible output tokens to generate
	// in the response. Tokens used for reasoning or function calls do not count towards the limit.
	MaxCompletionTokens *int32 `yaml:"max-completion-tokens" validate:"omitempty,min=0"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	//
	// Deprecated: Not supported by the Responses API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	//
	// Deprecated: Not supported by the Responses API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// ReasoningEffort constrains how much "reasoning" budget to spend for reasoning-capable models.
	// Notes: Not all reasoning models support this option.
	// Valid values: "low", "medium", "high", "xhigh". The "xhigh" level is available
	// on Grok 4.6 and later.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=low medium high xhigh"`

	// Seed requests deterministic sampling when possible.
	//
	// Deprecated: Not supported by the Responses API; ignored with a warning.
	// Retained for backward compatibility with existing configurations.
	Seed *int32 `yaml:"seed" validate:"omitempty"`
}

// AlibabaModelParams represents Alibaba model-specific settings.
type AlibabaModelParams struct {
	// EnableThinking enables hybrid thinking on supported Qwen models.
	// Default: model-dependent.
	EnableThinking *bool `yaml:"enable-thinking" validate:"omitempty"`

	// ThinkingDisplay requests a user-facing summary of Qwen4-Max thinking.
	// The only valid value is "summarized". It requires EnableThinking and
	// PreserveThinking to both be explicitly set to true.
	ThinkingDisplay *string `yaml:"thinking-display" validate:"omitempty,oneof=summarized"`

	// PreserveThinking retains reasoning content across conversation turns.
	// Default: false.
	PreserveThinking *bool `yaml:"preserve-thinking" validate:"omitempty"`

	// ThinkingBudget limits thinking tokens when explicitly configured.
	// Range: 1 or above. When omitted, the provider uses the model's default budget.
	// Mutually exclusive with ReasoningEffort.
	ThinkingBudget *int32 `yaml:"thinking-budget" validate:"omitempty,gt=0,excluded_with=ReasoningEffort"`

	// ReasoningEffort controls reasoning depth for supported Qwen models (e.g. Qwen 3.8 Max).
	// Valid values: "none", "minimal", "low", "medium", "high", "xhigh", "max". Default: model-dependent.
	// Mutually exclusive with ThinkingBudget.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=none minimal low medium high xhigh max,excluded_with=ThinkingBudget"`

	// ResponseFormat selects the API response format.
	// Valid values: "json-schema", "json-object", "text".
	// MindTrial applies the legacy schema-instruction behavior when this is omitted and structured output is not disabled.
	// Cannot be combined with the deprecated TextResponseFormat or DisableLegacyJsonMode properties.
	ResponseFormat *ModelResponseFormat `yaml:"response-format" validate:"omitempty,oneof=json-schema json-object text,excluded_with=TextResponseFormat DisableLegacyJsonMode"`

	// TextResponseFormat indicates whether to use plain-text response format
	// for compatibility with models that do not support JSON mode (e.g., when
	// thinking is enabled on certain Qwen models).
	//
	// Deprecated: use ResponseFormat="text" instead.
	TextResponseFormat *bool `yaml:"text-response-format" validate:"omitempty,excluded_with=ResponseFormat"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Notes: Higher values (e.g. 0.8) make outputs more random; lower values
	// (e.g. 0.2) make outputs more focused and deterministic.
	// Notes: Use either `Temperature` or `TopP`, not both, for sampling control.
	// Valid range: 0.0 — 2.0. Default: 1.0.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=2"`

	// TopP controls diversity via nucleus sampling (probability mass cutoff).
	// Notes: Use either `Temperature` or `TopP`, not both, for sampling control.
	// Valid range: 0.0 — 1.0. Default varies by model.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Notes: Positive values encourage the model to introduce new topics.
	// Valid range: [-2.0, 2.0]. Default: 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in text so far.
	// Notes: Positive values encourage model to use less frequent tokens.
	// Valid range: [-2.0, 2.0]. Default: 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// MaxTokens controls the maximum number of tokens available to the model for generating a response.
	//
	// Deprecated: use MaxCompletionTokens instead. Mutually exclusive with MaxCompletionTokens.
	MaxTokens *int32 `yaml:"max-tokens" validate:"omitempty,min=0,excluded_with=MaxCompletionTokens"`

	// MaxCompletionTokens controls the maximum number of tokens available to the model for generating
	// a response, including reasoning tokens for thinking models. Mutually exclusive with MaxTokens.
	MaxCompletionTokens *int32 `yaml:"max-completion-tokens" validate:"omitempty,min=1,excluded_with=MaxTokens"`

	// Seed makes text generation more deterministic. If specified, the system will
	// attempt to return the same result for the same inputs with the same seed value and parameters.
	Seed *uint32 `yaml:"seed" validate:"omitempty"`

	// DisableLegacyJsonMode toggles a compatibility behavior for certain models.
	// In the legacy mode (default), a standard response format instruction is included
	// in the prompt to guide the model to respond in a structured JSON format.
	// This is necessary for models that do not fully support schema-based structured JSON output.
	//
	// Deprecated: use ResponseFormat="json-schema" instead.
	DisableLegacyJsonMode *bool `yaml:"disable-legacy-json-mode" validate:"omitempty,excluded_with=ResponseFormat"`

	// Stream enables streaming mode for the API response.
	// Some models (e.g. QvQ, QwQ) require streaming to be enabled.
	// When enabled, responses are streamed incrementally and buffered internally
	// before processing. This is functionally transparent to the user.
	Stream bool `yaml:"stream" validate:"omitempty"`
}

// MoonshotAIModelParams represents Moonshot AI model-specific settings.
type MoonshotAIModelParams struct {
	// ReasoningEffort controls reasoning depth for Kimi K3.
	// Valid values: "low", "high", "max". Default: "max" for Kimi K3.
	ReasoningEffort *string `yaml:"reasoning-effort" validate:"omitempty,oneof=low high max"`

	// MaxCompletionTokens is the modern completion limit for Moonshot models.
	// Range: 1 or above. Default: model-dependent. Mutually exclusive with MaxTokens.
	MaxCompletionTokens *int32 `yaml:"max-completion-tokens" validate:"omitempty,min=1,excluded_with=MaxTokens"`

	// ResponseFormat selects the API response format.
	// Valid values: "json-schema", "json-object", "text".
	// MindTrial applies "json-object" when this is omitted and structured output is not disabled.
	ResponseFormat *ModelResponseFormat `yaml:"response-format" validate:"omitempty,oneof=json-schema json-object text"`

	// Stream enables streaming responses.
	// Default: false.
	Stream bool `yaml:"stream" validate:"omitempty"`

	// Temperature controls the randomness or "creativity" of the model's outputs.
	// Values range from 0.0 to 1.0, with lower values making the output more focused and deterministic.
	// The default value is 0.0.
	// Moonshot AI recommends 0.6 for kimi-k2 models and 1.0 for kimi-k2-thinking models.
	// It is generally recommended to alter this or `TopP` but not both.
	Temperature *float32 `yaml:"temperature" validate:"omitempty,min=0,max=1"`

	// TopP controls diversity via nucleus sampling.
	// Values range from 0.0 to 1.0, with lower values making the output more focused.
	// The default value is 1.0.
	// It is generally recommended to alter this or `Temperature` but not both.
	TopP *float32 `yaml:"top-p" validate:"omitempty,min=0,max=1"`

	// MaxTokens controls the maximum number of tokens available to the model for generating a response.
	// Mutually exclusive with MaxCompletionTokens.
	MaxTokens *int32 `yaml:"max-tokens" validate:"omitempty,min=0,excluded_with=MaxCompletionTokens"`

	// PresencePenalty penalizes new tokens based on whether they appear in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use new tokens,
	// increasing the model's likelihood to talk about new topics.
	// The default value is 0.0.
	PresencePenalty *float32 `yaml:"presence-penalty" validate:"omitempty,min=-2,max=2"`

	// FrequencyPenalty penalizes new tokens based on their frequency in the text so far.
	// Values range from -2.0 to 2.0, with positive values encouraging the model to use less frequent tokens,
	// decreasing the model's likelihood to repeat the same line verbatim.
	// The default value is 0.0.
	FrequencyPenalty *float32 `yaml:"frequency-penalty" validate:"omitempty,min=-2,max=2"`

	// Thinking toggles the reasoning (thinking) capability for Kimi K2.6 and newer
	// thinking-capable models. Accepted values are "enabled" (default for K2.6) and "disabled".
	Thinking *string `yaml:"thinking" validate:"omitempty,oneof=enabled disabled"`

	// PreserveThinking enables Moonshot's "Preserved Thinking" feature for Kimi K2.6 and newer
	// thinking-capable models. It preserves the model's chain-of-thought across model calls
	// that share the same conversation context (e.g. successive calls in a tool-using task),
	// so the model can build on its earlier reasoning. When nil/omitted, prior reasoning is
	// dropped between calls (shorter context and lower cost, at the expense of reasoning
	// continuity). The only accepted value is "all" (mapped to the API's thinking.keep field).
	PreserveThinking *string `yaml:"preserve-thinking" validate:"omitempty,oneof=all"`
}

// JudgeConfig defines configuration for an LLM judge used for semantic evaluation of complex open-ended task responses.
// Judges analyze the meaning and quality of answers rather than performing exact text matching,
// enabling evaluation of subjective or creative tasks where multiple valid interpretations exist.
type JudgeConfig struct {
	// Name is the unique identifier for this judge configuration.
	Name string `yaml:"name" validate:"required"`

	// Provider encapsulates the provider configuration for the judge.
	Provider ProviderConfig `yaml:"provider" validate:"required"`
}

// Resolve returns a copy of the judge configuration with run variants resolved.
// If excludeDisabledRuns is true, only enabled run variants are included.
func (jc JudgeConfig) Resolve(excludeDisabledRuns bool, appPricing *Pricing) JudgeConfig {
	resolved := jc
	resolved.Provider = jc.Provider.Resolve(excludeDisabledRuns, appPricing)
	return resolved
}

// ErrInvalidJudgeVariant is returned when a judge variant has invalid configuration.
var ErrInvalidJudgeVariant = errors.New("invalid judge variant configuration")

// Validate checks the judge configuration for invalid settings.
// Returns an error if any run variant has DisableStructuredOutput enabled,
// which is not allowed for judge configurations.
func (jc JudgeConfig) Validate() error {
	for _, run := range jc.Provider.Runs {
		if run.DisableStructuredOutput {
			return fmt.Errorf("%w: variant '%s' has disable-structured-output enabled which is not allowed for judge configurations", ErrInvalidJudgeVariant, run.Name)
		}
	}
	return nil
}

// UnmarshalYAML implements custom YAML unmarshaling for ProviderConfig.
// It handles provider-specific client configuration based on provider name.
func (pc *ProviderConfig) UnmarshalYAML(value *yaml.Node) error {
	var temp struct {
		Name                         string      `yaml:"name"`
		ClientConfig                 yaml.Node   `yaml:"client-config"`
		Runs                         yaml.Node   `yaml:"runs"`
		MaxParallelRequestsPerMinute int         `yaml:"max-parallel-requests-per-minute"`
		Disabled                     bool        `yaml:"disabled"`
		RetryPolicy                  RetryPolicy `yaml:"retry-policy"`
		Pricing                      *Pricing    `yaml:"pricing"`
	}

	if err := value.Decode(&temp); err != nil {
		return err
	}

	pc.Name = temp.Name
	pc.MaxParallelRequestsPerMinute = temp.MaxParallelRequestsPerMinute
	pc.Disabled = temp.Disabled
	pc.RetryPolicy = temp.RetryPolicy
	pc.Pricing = temp.Pricing

	if err := decodeRuns(temp.Name, &temp.Runs, &pc.Runs); err != nil {
		return err
	}

	switch temp.Name {
	case OPENAI:
		cfg := OpenAIClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case OPENROUTER:
		cfg := OpenRouterClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case GOOGLE:
		cfg := GoogleAIClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case ANTHROPIC:
		cfg := AnthropicClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case DEEPSEEK:
		cfg := DeepseekClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case MISTRALAI:
		cfg := MistralAIClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case XAI:
		cfg := XAIClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case ALIBABA:
		cfg := AlibabaClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	case MOONSHOTAI:
		cfg := MoonshotAIClientConfig{}
		if err := temp.ClientConfig.Decode(&cfg); err != nil {
			return err
		}
		pc.ClientConfig = cfg
	default:
		return fmt.Errorf("%w: unknown client-config for provider: %s", ErrInvalidConfigProperty, temp.Name)
	}

	return nil
}

func decodeRuns(provider string, value *yaml.Node, out *[]RunConfig) error {
	var temp []struct {
		Name                    string       `yaml:"name"`
		Model                   string       `yaml:"model"`
		MaxRequestsPerMinute    int          `yaml:"max-requests-per-minute"`
		Disabled                *bool        `yaml:"disabled"`
		TextOnly                bool         `yaml:"text-only"`
		DisableStructuredOutput bool         `yaml:"disable-structured-output"`
		ModelParams             yaml.Node    `yaml:"model-parameters"`
		RetryPolicy             *RetryPolicy `yaml:"retry-policy"`
		Pricing                 *Pricing     `yaml:"pricing"`
	}

	if err := value.Decode(&temp); err != nil {
		return err
	}

	*out = make([]RunConfig, len(temp))
	for i := range temp {
		(*out)[i].Name = temp[i].Name
		(*out)[i].Model = temp[i].Model
		(*out)[i].MaxRequestsPerMinute = temp[i].MaxRequestsPerMinute
		(*out)[i].Disabled = temp[i].Disabled
		(*out)[i].TextOnly = temp[i].TextOnly
		(*out)[i].DisableStructuredOutput = temp[i].DisableStructuredOutput
		(*out)[i].RetryPolicy = temp[i].RetryPolicy
		(*out)[i].Pricing = temp[i].Pricing

		if !temp[i].ModelParams.IsZero() {
			switch provider {
			case OPENAI:
				params := OpenAIModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case OPENROUTER:
				params := OpenRouterModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case GOOGLE:
				params := GoogleAIModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case ANTHROPIC:
				params := AnthropicModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case DEEPSEEK:
				params := DeepseekModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case MISTRALAI:
				params := MistralAIModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case XAI:
				params := XAIModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case ALIBABA:
				params := AlibabaModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			case MOONSHOTAI:
				params := MoonshotAIModelParams{}
				if err := temp[i].ModelParams.Decode(&params); err != nil {
					return err
				}
				(*out)[i].ModelParams = params
			default:
				return fmt.Errorf("%w: provider '%s' does not support model parameters", ErrInvalidConfigProperty, provider)
			}
		}
	}

	return nil
}
