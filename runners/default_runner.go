// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package runners

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/petmal/mindtrial/config"
	"github.com/petmal/mindtrial/pkg/logging"
	"github.com/petmal/mindtrial/pkg/utils"
	"github.com/petmal/mindtrial/providers"
	"github.com/petmal/mindtrial/providers/execution"
	providertools "github.com/petmal/mindtrial/providers/tools"
	"github.com/petmal/mindtrial/validators"
	"github.com/rs/zerolog"
	"golang.org/x/time/rate"
	"gopkg.in/yaml.v3"
)

const asyncEventBufferSize = 3

type toolValidator interface {
	ValidateTool(ctx context.Context, cfg config.ToolConfig) error
	ValidateImage(ctx context.Context, image string) error
	ValidateTaskServiceSupport(ctx context.Context) error
	Close() error
}

type eventEmitter interface {
	emitProgressEvent()
	emitMessageEvent(message string)
}

type resultCollector interface {
	eventEmitter
	appendResult(result RunResult)
}

type resultSet struct {
	sync.RWMutex
	results       Results
	resultCounter atomic.Uint32
}

func (r *resultSet) GetResults() Results {
	if r != nil {
		r.RLock()
		defer r.RUnlock()
		return r.results
	}
	return Results{}
}

func (r *resultSet) appendResult(result RunResult) {
	r.Lock()
	defer r.Unlock()
	r.results[result.Provider] = append(r.results[result.Provider], result)
	r.resultCounter.Add(1)
}

func (r *resultSet) emitProgressEvent()        {}
func (r *resultSet) emitMessageEvent(_ string) {}

type asyncResultSet struct {
	*resultSet
	done           *sync.WaitGroup
	totalTaskCount int
	progressEvents chan float32
	messageEvents  chan string
	cancel         context.CancelFunc
}

func (r *asyncResultSet) GetResults() Results {
	if r != nil {
		r.done.Wait()
		return r.resultSet.GetResults()
	}
	return Results{}
}

func (r *asyncResultSet) ProgressEvents() <-chan float32 {
	return r.progressEvents
}

func (r *asyncResultSet) MessageEvents() <-chan string {
	return r.messageEvents
}

func (r *asyncResultSet) Cancel() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}

func (r *asyncResultSet) emitProgressEvent() {
	select {
	case r.progressEvents <- float32(r.resultCounter.Load()) / float32(r.totalTaskCount):
	default:
		// drop event if channel is not ready or full
	}
}

func (r *asyncResultSet) emitMessageEvent(message string) {
	select {
	case r.messageEvents <- message:
	default:
		// drop event if channel is not ready or full
	}
}

// TaskRuntimeSettings configures optional task-scoped execution infrastructure.
type TaskRuntimeSettings struct {
	// Services lists the task-scoped services available to tools.
	Services []config.ServiceConfig
	// CustomValidators lists the Docker-backed validators available to tasks.
	CustomValidators []config.ValidatorConfig
	// EvaluationSeed fixes the seed shared by all task attempts of every evaluation.
	// If empty, each evaluation generates its own random seed.
	EvaluationSeed string
}

// NewDefaultRunner creates a new Runner that executes tasks on all configured providers
// in parallel. The individual runs on a single provider are executed sequentially by default,
// or in parallel when the provider's MaxParallelRequestsPerMinute is set to a value greater than 0.
// It returns an error if any provider initialization fails. The runner has no task-scoped services.
func NewDefaultRunner(ctx context.Context, cfg []config.ProviderConfig, judges []config.JudgeConfig, tools []config.ToolConfig, logger zerolog.Logger) (Runner, error) {
	return NewDefaultRunnerWithRuntime(ctx, cfg, judges, tools, TaskRuntimeSettings{}, logger)
}

// NewDefaultRunnerWithRuntime creates a runner like NewDefaultRunner that additionally provides
// the task-scoped execution infrastructure described by runtimeSettings.
func NewDefaultRunnerWithRuntime(ctx context.Context, cfg []config.ProviderConfig, judges []config.JudgeConfig, tools []config.ToolConfig, runtimeSettings TaskRuntimeSettings, logger zerolog.Logger) (Runner, error) {
	toolValidator, err := providertools.NewDockerToolExecutor(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize tool validator: %w", err)
	}

	targets := make(map[providers.Provider]config.ProviderConfig, len(cfg))
	totalTargetCount := 0
	for _, providerConfig := range cfg {
		client, err := providers.NewProvider(ctx, providerConfig, tools)
		if err != nil {
			if cleanupErr := toolValidator.Close(); cleanupErr != nil {
				logger.Warn().Err(cleanupErr).Msg("failed to close tool validator")
			}
			return nil, fmt.Errorf("failed to initialize task runner: %w", err)
		}
		targets[client] = providerConfig
		totalTargetCount += len(providerConfig.Runs)
	}

	validatorFactory := validators.NewFactoryWithCustomValidators(judges, runtimeSettings.CustomValidators)

	return &defaultRunner{
		targets:          targets,
		totalTargetCount: totalTargetCount,
		validatorFactory: validatorFactory,
		tools:            tools,
		taskRuntime: taskRuntimeConfig{
			services:         runtimeSettings.Services,
			customValidators: runtimeSettings.CustomValidators,
		},
		evaluationSeed: runtimeSettings.EvaluationSeed,
		newTaskRuntime: newDockerTaskRuntime,
		logger:         logger,
		toolValidator:  toolValidator,
	}, nil
}

// taskRuntimeFactory creates the attempt-scoped environment of one provider task attempt.
type taskRuntimeFactory func(ctx context.Context, logger logging.Logger, cfg providertools.TaskRuntimeConfig) (execution.ScopedEnvironment, error)

func newDockerTaskRuntime(ctx context.Context, logger logging.Logger, cfg providertools.TaskRuntimeConfig) (execution.ScopedEnvironment, error) {
	taskRuntime, err := providertools.NewTaskRuntime(ctx, logger, cfg)
	if err != nil {
		return nil, err
	}
	return taskRuntime, nil
}

type taskRuntimeConfig struct {
	services         []config.ServiceConfig
	customValidators []config.ValidatorConfig
}

type defaultRunner struct {
	targets          map[providers.Provider]config.ProviderConfig // All tasks will be executed against all run configurations of each target provider.
	totalTargetCount int
	validatorFactory *validators.Factory
	tools            []config.ToolConfig
	taskRuntime      taskRuntimeConfig
	evaluationSeed   string // explicit seed override; empty generates a fresh seed per evaluation
	newTaskRuntime   taskRuntimeFactory
	logger           zerolog.Logger
	toolValidator    toolValidator
}

func (r *defaultRunner) assertCanRun(ctx context.Context, tasks []config.Task) error {
	var taskErrors []error
	availableTools := make(map[string]config.ToolConfig, len(r.tools))
	for _, toolCfg := range r.tools {
		availableTools[toolCfg.Name] = toolCfg
	}
	availableServices := make(map[string]config.ServiceConfig, len(r.taskRuntime.services))
	for _, serviceCfg := range r.taskRuntime.services {
		availableServices[serviceCfg.Name] = serviceCfg
	}

	validatedTools := make(map[string]bool)
	validatedValidators := make(map[string]bool)
	validatedServices := make(map[string]bool)
	requiresTaskServices := false

	for _, task := range tasks {
		// Resolve validation rules for this task.
		resolvedValidationRules := task.GetResolvedValidationRules()

		// Check that if judge is enabled the configuration exists.
		if resolvedValidationRules.UseJudge() {
			if err := r.validatorFactory.AssertExists(resolvedValidationRules.Judge); err != nil {
				taskErrors = append(taskErrors, fmt.Errorf("task '%s' requires judge '%s' with variant '%s' that does not exist or is disabled: %w", task.Name, resolvedValidationRules.Judge.GetName(), resolvedValidationRules.Judge.GetVariant(), err))
			}
		}
		if resolvedValidationRules.UseCustomValidator() {
			validatorName := resolvedValidationRules.GetCustomValidatorName()
			if err := r.validatorFactory.AssertCustomValidatorExists(validatorName); err != nil {
				taskErrors = append(taskErrors, fmt.Errorf("task '%s' requires custom validator '%s': %w", task.Name, validatorName, err))
			} else if validatorConfig, ok := r.customValidatorConfig(validatorName); ok {
				if !validatedValidators[validatorName] {
					taskErrors = append(taskErrors, validateBindMountSources(fmt.Sprintf("custom validator '%s'", validatorName), validatorConfig.BindMounts)...)
					if err := r.toolValidator.ValidateImage(ctx, validatorConfig.Image); err != nil {
						taskErrors = append(taskErrors, fmt.Errorf("custom validator '%s' cannot be used: %w", validatorName, err))
					}
					if err := validators.CompileCustomValidatorTemplates(validatorConfig); err != nil {
						taskErrors = append(taskErrors, fmt.Errorf("%w: custom validator '%s': %w", ErrInvalidTaskRuntimeConfig, validatorName, err))
					}
					validatedValidators[validatorName] = true
				}
				consumer := fmt.Sprintf("task '%s' custom validator '%s'", task.Name, validatorName)
				taskErrors = append(taskErrors, r.validateServiceDependencies(ctx, consumer, validatorConfig.Dependencies, availableServices, validatedServices)...)
			}
		}

		// Check that all tools referenced in the task's tool selector exist in tools.
		resolvedToolSelector := task.GetResolvedToolSelector()
		enabledTools, _ := resolvedToolSelector.GetEnabledToolsByName()
		for toolName := range enabledTools {
			toolCfg, exists := availableTools[toolName]
			if !exists {
				taskErrors = append(taskErrors, fmt.Errorf("%w: task '%s' requires tool '%s' that does not exist in tools", ErrToolNotFound, task.Name, toolName))
				continue
			}

			if _, alreadyValidated := validatedTools[toolName]; !alreadyValidated {
				taskErrors = append(taskErrors, validateBindMountSources(fmt.Sprintf("tool '%s'", toolName), toolCfg.BindMounts)...)
				if err := r.toolValidator.ValidateTool(ctx, toolCfg); err != nil {
					taskErrors = append(taskErrors, fmt.Errorf("tool '%s' cannot be used: %w", toolName, err))
				}
				validatedTools[toolName] = true
			}

			consumer := fmt.Sprintf("task '%s' tool '%s'", task.Name, toolName)
			taskErrors = append(taskErrors, r.validateServiceDependencies(ctx, consumer, toolCfg.Dependencies, availableServices, validatedServices)...)
		}

		// Inherited service inputs are defaults; they are validated but only consumed by services the task requires.
		for _, serviceName := range utils.SortedKeys(resolvedToolSelector.ServiceInputs) {
			serviceCfg, exists := availableServices[serviceName]
			if !exists {
				taskErrors = append(taskErrors, fmt.Errorf("%w: task '%s' configures service-inputs for '%s'", ErrServiceNotFound, task.Name, serviceName))
				continue
			}
			inputs := resolvedToolSelector.ServiceInputs[serviceName]
			for _, inputName := range utils.SortedKeys(inputs) {
				if _, declared := serviceCfg.InputEnv[inputName]; !declared {
					taskErrors = append(taskErrors, fmt.Errorf("%w: task '%s' configures undeclared input '%s' for service '%s'", ErrInvalidTaskRuntimeConfig, task.Name, inputName, serviceName))
					continue
				}
				if text, ok := inputs[inputName].(string); ok {
					if _, err := utils.ParseTemplate("service-input", text); err != nil {
						taskErrors = append(taskErrors, fmt.Errorf("%w: task '%s' service-inputs %s.%s: %w", ErrInvalidTaskRuntimeConfig, task.Name, serviceName, inputName, err))
					}
				}
			}
		}

		if len(r.taskServiceNames(task)) > 0 {
			requiresTaskServices = true
		}
	}

	if requiresTaskServices {
		if err := r.toolValidator.ValidateTaskServiceSupport(ctx); err != nil {
			taskErrors = append(taskErrors, fmt.Errorf("task services cannot be used: %w", err))
		}
	}

	if len(taskErrors) > 0 {
		return fmt.Errorf("could not start because:\n%w", errors.Join(taskErrors...))
	}
	return nil
}

// validateServiceDependencies checks that every dependency of consumer names an available service
// with a usable image, existing bind sources, and compilable environment templates.
func (r *defaultRunner) validateServiceDependencies(ctx context.Context, consumer string, dependencies []config.ServiceDependency, availableServices map[string]config.ServiceConfig, validatedServices map[string]bool) (errs []error) {
	for _, dependency := range dependencies {
		serviceCfg, exists := availableServices[dependency.Service]
		if !exists {
			errs = append(errs, fmt.Errorf("%w: %s requires service '%s'", ErrServiceNotFound, consumer, dependency.Service))
			continue
		}
		if !validatedServices[dependency.Service] {
			errs = append(errs, validateBindMountSources(fmt.Sprintf("service '%s'", dependency.Service), serviceCfg.BindMounts)...)
			if err := r.toolValidator.ValidateImage(ctx, serviceCfg.Image); err != nil {
				errs = append(errs, fmt.Errorf("service '%s' cannot be used: %w", dependency.Service, err))
			}
			validatedServices[dependency.Service] = true
		}
		for _, name := range utils.SortedKeys(dependency.Env) {
			if _, err := utils.ParseTemplate("service-dependency-env", dependency.Env[name]); err != nil {
				errs = append(errs, fmt.Errorf("%w: %s dependency on service '%s' has an invalid environment template for %s: %w", ErrInvalidTaskRuntimeConfig, consumer, dependency.Service, name, err))
			}
		}
	}
	return errs
}

func validateBindMountSources(consumer string, mounts []config.BindMountConfig) (errs []error) {
	for _, mount := range mounts {
		if err := mount.ValidateSource(); err != nil {
			errs = append(errs, fmt.Errorf("%s cannot be used: %w", consumer, err))
		}
	}
	return errs
}

func (r *defaultRunner) Start(ctx context.Context, tasks []config.Task) (result AsyncResultSet, err error) {
	var wg sync.WaitGroup
	asyncResult := &asyncResultSet{
		resultSet: &resultSet{
			results: make(Results),
		},
		done: &wg,
	}
	result = asyncResult

	if err := r.assertCanRun(ctx, tasks); err != nil {
		return result, err
	}
	evaluationSeed, err := r.resolveEvaluationSeed()
	if err != nil {
		return result, err
	}

	progress := make(chan float32, asyncEventBufferSize)
	messages := make(chan string, asyncEventBufferSize)
	wg.Add(1)
	runCtx, cancel := context.WithCancel(ctx)

	asyncResult.totalTaskCount = len(tasks) * r.totalTargetCount
	asyncResult.progressEvents = progress
	asyncResult.messageEvents = messages
	asyncResult.cancel = cancel
	asyncResult.done = &wg

	go func() {
		defer wg.Done()
		defer cancel()
		defer close(progress)
		defer close(messages)
		_ = r.run(runCtx, tasks, asyncResult, evaluationSeed)
	}()

	return
}

func (r *defaultRunner) Run(ctx context.Context, tasks []config.Task) (result ResultSet, err error) {
	syncResult := &resultSet{
		results: make(Results),
	}
	result = syncResult

	if err := r.assertCanRun(ctx, tasks); err != nil {
		return result, err
	}
	evaluationSeed, err := r.resolveEvaluationSeed()
	if err != nil {
		return result, err
	}

	return result, r.run(ctx, tasks, syncResult, evaluationSeed)
}

// resolveEvaluationSeed returns the seed shared by all task attempts of one evaluation.
func (r *defaultRunner) resolveEvaluationSeed() (string, error) {
	if r.evaluationSeed != "" {
		return r.evaluationSeed, nil
	}
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("%w: %w", ErrEvaluationSeed, err)
	}
	return hex.EncodeToString(value[:]), nil
}

func (r *defaultRunner) run(ctx context.Context, tasks []config.Task, rs resultCollector, evaluationSeed string) error {
	logger := NewEmittingLogger(r.logger, rs)
	logger.Message(ctx, logging.LevelInfo, "starting %d task%s on %d provider%s...", pluralize(countable(len(tasks)), countable(len(r.targets)))...)
	logger.Message(ctx, logging.LevelInfo, "evaluation seed: %s", evaluationSeed)
	start := time.Now()
	var wg sync.WaitGroup
	for provider, providerConfig := range r.targets {
		wg.Add(1)
		go func(p providers.Provider, c config.ProviderConfig) {
			defer wg.Done()
			r.runTasks(ctx, logger, p, c, tasks, rs, evaluationSeed)
		}(provider, providerConfig)
	}
	wg.Wait()
	if cause := context.Cause(ctx); cause != nil {
		logger.Message(ctx, logging.LevelInfo, "task execution was canceled after %s: %v", time.Since(start), cause)
		return cause
	}
	logger.Message(ctx, logging.LevelInfo, "all tasks in all configurations have finished on all providers in %s.", time.Since(start))
	return nil
}

func (r *defaultRunner) runTasks(ctx context.Context, logger logging.Logger, provider providers.Provider, providerConfig config.ProviderConfig, tasks []config.Task, rs resultCollector, evaluationSeed string) {
	runs := providerConfig.Runs
	logger.Message(ctx, logging.LevelInfo, "%s: starting %d task%s on this provider in %d configuration%s...", pluralize(provider.Name(), countable(len(tasks)), countable(len(runs)))...)
	providerStart := time.Now()

	var sharedLimiter *rate.Limiter
	parallelRunsEnabled := providerConfig.MaxParallelRequestsPerMinute > 0
	if parallelRunsEnabled {
		ratePerSecond := rate.Limit(providerConfig.MaxParallelRequestsPerMinute) / 60
		sharedLimiter = rate.NewLimiter(ratePerSecond, providerConfig.MaxParallelRequestsPerMinute)
		logger.Message(ctx, logging.LevelInfo, "%s: parallel run execution enabled, aggregate rate limited to %d requests/min.", provider.Name(), providerConfig.MaxParallelRequestsPerMinute)
	}

	executeRun := func(run config.RunConfig) {
		if ctx.Err() != nil {
			return
		}

		if run.MaxRequestsPerMinute > 0 {
			logger.Message(ctx, logging.LevelInfo, "%s: %s: request rate limited to %d requests/min.", provider.Name(), run.Name, run.MaxRequestsPerMinute)
		}
		skipTasksWithSchemaResultFormat := run.DisableStructuredOutput
		if skipTasksWithSchemaResultFormat {
			logger.Message(ctx, logging.LevelInfo, "%s: %s: structured output disabled for this configuration.", provider.Name(), run.Name)
		}
		skipTasksWithNativeFiles := run.TextOnly
		if skipTasksWithNativeFiles {
			logger.Message(ctx, logging.LevelInfo, "%s: %s: text-only mode enabled for this configuration.", provider.Name(), run.Name)
		}
		executor := execution.NewExecutor(provider, run, sharedLimiter)

		for _, task := range tasks {
			if ctx.Err() != nil {
				return
			}

			runResult := RunResult{TraceID: ulid.Make().String()}

			// Create prefixed logger for this specific task.
			taskLogger := logger.WithContext(fmt.Sprintf("[%s] %s: %s: %s: ", runResult.TraceID, provider.Name(), run.Name, task.Name))

			taskLogger.Message(ctx, logging.LevelInfo, "starting task...")
			runStart := time.Now()
			if r.runTask(ctx, taskLogger, executor, task, evaluationSeed, skipTasksWithSchemaResultFormat, skipTasksWithNativeFiles, &runResult) {
				taskLogger.Message(ctx, logging.LevelInfo, "task execution was canceled after %s: %v", time.Since(runStart), context.Cause(ctx))
				return
			}
			taskLogger.Message(ctx, logging.LevelInfo, "task has finished in %s.", time.Since(runStart))
			rs.appendResult(runResult)
			rs.emitProgressEvent()
		}
	}

	if parallelRunsEnabled {
		var wg sync.WaitGroup
		for _, run := range runs {
			wg.Add(1)
			go func(rc config.RunConfig) {
				defer wg.Done()
				executeRun(rc)
			}(run)
		}
		wg.Wait()
	} else {
		for _, run := range runs {
			if ctx.Err() != nil {
				break
			}
			executeRun(run)
		}
	}

	if cause := context.Cause(ctx); cause != nil {
		logger.Message(ctx, logging.LevelInfo, "%s: task execution was canceled after %s: %v", provider.Name(), time.Since(providerStart), cause)
		return
	}
	logger.Message(ctx, logging.LevelInfo, "%s: all tasks in all configurations have finished on this provider in %s.", provider.Name(), time.Since(providerStart))
}

func (r *defaultRunner) runTask(ctx context.Context, logger logging.Logger, executor *execution.Executor, task config.Task, evaluationSeed string, skipTasksWithSchemaResultFormat bool, skipTasksWithNativeFiles bool, runResult *RunResult) (interrupted bool) {
	runResult.Task = task.Name
	runResult.Provider = executor.Provider.Name()
	runResult.Run = executor.RunConfig.Name
	runResult.RunConfig = snapshotRunConfig(ctx, logger, executor.RunConfig)
	runResult.Evaluation = EvaluationMetadata{Seed: evaluationSeed}
	runResult.TaskMetadata = TaskMetadata{
		Suite:      task.Suite,
		Category:   task.Category,
		Difficulty: task.Difficulty,
		Tags:       task.Tags,
	}

	// Skip tasks with schema response format when structured output is disabled.
	if skipTasksWithSchemaResultFormat {
		if _, isSchema := task.ResponseResultFormat.AsSchema(); isSchema {
			runResult.Kind = NotSupported
			runResult.Got = "task requires schema response format but disable-structured-output is enabled for this configuration"
			runResult.Details.Error = ErrorDetails{
				Title:     "Incompatible Response Format",
				Message:   "task requires schema response format but disable-structured-output is enabled for this configuration",
				Transient: utils.Ptr(false),
			}
			return
		}
	}

	// Skip tasks that require native file input when text-only mode is enabled.
	if skipTasksWithNativeFiles && task.RequiresNativeFileInput() {
		runResult.Kind = NotSupported
		runResult.Got = "task requires native file input but text-only mode is enabled for this configuration"
		runResult.Details.Error = ErrorDetails{
			Title:     "Feature Disabled",
			Message:   "task requires native file input but text-only mode is enabled for this configuration",
			Transient: utils.Ptr(false),
		}
		return
	}

	// Resolve validation rules for this task.
	resolvedValidationRules := task.GetResolvedValidationRules()

	// Create validator selected for this task.
	validator, err := r.validatorFactory.GetValidator(ctx, resolvedValidationRules)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return true
		}

		runResult.Kind = Error
		runResult.Got = err.Error()
		runResult.Details.Error = ErrorDetails{
			Title:     "Configuration Error",
			Message:   err.Error(),
			Transient: utils.Ptr(false),
		}
		return
	}

	runResult.Want = task.ExpectedResult.Map(func(value interface{}) interface{} {
		return validator.ToCanonical(resolvedValidationRules, value)
	})

	defer func() {
		if p := recover(); p != nil {
			msg := fmt.Sprintf("%v", p)
			runResult.Kind = Error
			runResult.Got = msg
			runResult.Details.Error = ErrorDetails{
				Title:   "Execution Error",
				Message: msg,
			}
		}
	}()

	requiredServices := r.taskServiceNames(task)
	templateData := providertools.ExecutionTemplateData{
		Evaluation: providertools.EvaluationTemplateData{Seed: evaluationSeed},
		Task:       providertools.NameTemplateData{Name: task.Name},
		Provider:   providertools.NameTemplateData{Name: executor.Provider.Name()},
		Run:        providertools.NameTemplateData{Name: executor.RunConfig.Name},
	}

	var taskRuntime execution.ScopedEnvironment
	var attempt execution.Attempt
	if len(requiredServices) > 0 {
		runtimeConfig := providertools.TaskRuntimeConfig{
			Services:         r.taskRuntime.services,
			RequiredServices: requiredServices,
			ServiceInputs:    requiredServiceInputs(task.GetResolvedToolSelector().ServiceInputs, requiredServices),
			TemplateData:     templateData,
		}
		attempt = execution.NewScopedAttempt(logger, func(attemptCtx context.Context) (execution.ScopedEnvironment, error) {
			return r.newTaskRuntime(attemptCtx, logger, runtimeConfig)
		}, func(successfulRuntime execution.ScopedEnvironment) {
			taskRuntime = successfulRuntime
		})
	}

	result, err := executor.Execute(ctx, logger, task, attempt)
	if taskRuntime != nil {
		defer func() {
			if cleanupErr := taskRuntime.Close(ctx); cleanupErr != nil {
				logger.Error(ctx, logging.LevelWarn, cleanupErr, "failed to close task runtime")
			}
		}()
	}
	usage := result.GetUsage()
	toolCalls := result.GetToolCalls()
	logger.Message(ctx, logging.LevelDebug, "token usage: [in:%s, out:%s]", logging.FormatLogInt64(usage.InputTokens), logging.FormatLogInt64(usage.OutputTokens))
	if usage.InputCacheWriteTokens != nil || usage.InputCacheReadTokens != nil {
		logger.Message(ctx, logging.LevelDebug, "cache token usage: [write:%s, read:%s, accounting:%s]", logging.FormatLogInt64(usage.InputCacheWriteTokens), logging.FormatLogInt64(usage.InputCacheReadTokens), usage.InputTokenAccounting)
	}
	logger.Message(ctx, logging.LevelTrace, "prompts:\n%s", logging.FormatLogText(result.GetPrompts()))
	if err != nil { //nolint:gocritic
		if isContextCancellation(ctx, err) {
			return true
		}

		runResult.Kind = Error
		runResult.Got = err.Error()

		switch {
		case errors.Is(err, providers.ErrFeatureNotSupported):
			runResult.Kind = NotSupported
			runResult.Details.Error = ErrorDetails{
				Title:     "Feature Not Supported",
				Message:   err.Error(),
				Usage:     toTokenUsage(usage),
				ToolUsage: toToolUsage(usage),
				ToolCalls: toToolCallSummaries(toolCalls),
				Transient: utils.Ptr(false),
			}
		default:
			var unmarshalErr *providers.ErrUnmarshalResponse
			if errors.As(err, &unmarshalErr) {
				runResult.Details.Error = ErrorDetails{
					Title:           "Response Parsing Error",
					Message:         unmarshalErr.Cause.Error(),
					Usage:           toTokenUsage(usage),
					ToolUsage:       toToolUsage(usage),
					ToolCalls:       toToolCallSummaries(toolCalls),
					ResponseParsing: utils.Ptr(true),
					Transient:       transientFlagFor(err),
				}
			} else {
				runResult.Details.Error = ErrorDetails{
					Title:     "Execution Error",
					Message:   err.Error(),
					Usage:     toTokenUsage(usage),
					ToolUsage: toToolUsage(usage),
					ToolCalls: toToolCallSummaries(toolCalls),
					Transient: transientFlagFor(err),
				}
			}
			populateErrorDetails(&runResult.Details.Error, err)
			logger.Error(ctx, logging.LevelError, err, "task finished with error")
		}
	} else {
		logger.Message(ctx, logging.LevelDebug, "using %s for response evaluation", validator.GetName())

		var validationResult validators.ValidationResult
		if customValidator, ok := validator.(validators.CustomValidator); ok {
			validationResult, err = customValidator.IsCorrectWithEnvironment(ctx, logger, resolvedValidationRules, task.ExpectedResult, result, task.Prompt, task.ResponseResultFormat, taskRuntime, templateData)
		} else {
			validationResult, err = validator.IsCorrect(ctx, logger, resolvedValidationRules, task.ExpectedResult, result, task.Prompt, task.ResponseResultFormat)
		}
		if err != nil { //nolint:gocritic
			if isContextCancellation(ctx, err) {
				return true
			}

			runResult.Kind = Error
			runResult.Got = result.GetFinalAnswerContent()

			var unmarshalErr *providers.ErrUnmarshalResponse
			if errors.As(err, &unmarshalErr) {
				runResult.Details.Error = ErrorDetails{
					Title:           "Validation Response Parsing Error",
					Message:         unmarshalErr.Cause.Error(),
					Usage:           toTokenUsage(validationResult.Usage),
					ToolUsage:       toToolUsage(validationResult.Usage),
					ToolCalls:       toToolCallSummaries(validationResult.ToolCalls),
					ResponseParsing: utils.Ptr(true),
					Transient:       transientFlagFor(err),
					FromValidation:  true, // Usage above is the judge's, not the candidate's.
				}
			} else {
				runResult.Details.Error = ErrorDetails{
					Title:          "Validation Error",
					Message:        err.Error(),
					Usage:          toTokenUsage(validationResult.Usage),
					ToolUsage:      toToolUsage(validationResult.Usage),
					ToolCalls:      toToolCallSummaries(validationResult.ToolCalls),
					Transient:      transientFlagFor(err),
					FromValidation: true, // Usage above is the judge's, not the candidate's.
				}
			}
			populateErrorDetails(&runResult.Details.Error, err)
			// Preserve judge provenance/verdict even when validation itself errored out.
			runResult.Details.Validation = ValidationDetails{
				Method:   validationMethodFor(resolvedValidationRules),
				Semantic: toSemanticValidationDetails(ctx, logger, validationResult.Semantic),
			}
		} else {
			if !validationResult.IsCorrect {
				runResult.Kind = Failure
			} else {
				runResult.Kind = Success
			}

			runResult.Got = validator.ToCanonical(resolvedValidationRules, result.GetFinalAnswerContent())
			runResult.Details.Validation = ValidationDetails{
				Title:       validationResult.Title,
				Explanation: utils.SplitLines(validationResult.Explanation),
				Usage:       toTokenUsage(validationResult.Usage),
				ToolUsage:   toToolUsage(validationResult.Usage),
				ToolCalls:   toToolCallSummaries(validationResult.ToolCalls),
				Semantic:    toSemanticValidationDetails(ctx, logger, validationResult.Semantic),
				Method:      validationMethodFor(resolvedValidationRules),
			}
		}

		runResult.Details.Answer = AnswerDetails{
			Title:          result.Title,
			Explanation:    utils.SplitLines(result.Explanation),
			ActualAnswer:   utils.ToLines(result.GetFinalAnswerContent()),
			ExpectedAnswer: toLines(task.ExpectedResult),
			Usage:          toTokenUsage(usage),
			ToolUsage:      toToolUsage(usage),
			ToolCalls:      toToolCallSummaries(toolCalls),
		}
	}
	runResult.Duration = result.GetDuration()
	return
}

func isContextCancellation(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() == nil {
		return false
	}
	return errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}

func (r *defaultRunner) taskServiceNames(task config.Task) []string {
	availableTools := make(map[string]config.ToolConfig, len(r.tools))
	for _, toolCfg := range r.tools {
		availableTools[toolCfg.Name] = toolCfg
	}

	enabledTools, _ := task.GetResolvedToolSelector().GetEnabledToolsByName()
	serviceSet := make(map[string]struct{})
	for toolName := range enabledTools {
		for _, dependency := range availableTools[toolName].Dependencies {
			serviceSet[dependency.Service] = struct{}{}
		}
	}
	resolvedValidationRules := task.GetResolvedValidationRules()
	if resolvedValidationRules.UseCustomValidator() {
		if validatorConfig, ok := r.customValidatorConfig(resolvedValidationRules.GetCustomValidatorName()); ok {
			for _, dependency := range validatorConfig.Dependencies {
				serviceSet[dependency.Service] = struct{}{}
			}
		}
	}
	return utils.SortedKeys(serviceSet)
}

// requiredServiceInputs keeps the inputs of the services a task attempt starts, dropping
// inherited defaults of services the task does not use.
func requiredServiceInputs(inputs map[string]map[string]interface{}, requiredServices []string) map[string]map[string]interface{} {
	filtered := make(map[string]map[string]interface{}, len(requiredServices))
	for _, serviceName := range requiredServices {
		if serviceInputs, ok := inputs[serviceName]; ok {
			filtered[serviceName] = serviceInputs
		}
	}
	return filtered
}

func (r *defaultRunner) customValidatorConfig(name string) (config.ValidatorConfig, bool) {
	for _, validatorConfig := range r.taskRuntime.customValidators {
		if validatorConfig.Name == name {
			return validatorConfig, true
		}
	}
	return config.ValidatorConfig{}, false
}

// snapshotRunConfig returns an artifact-safe projection of cfg, suitable for persisting in
// results without leaking API keys or other secrets. cfg is always loaded from
// validated YAML, so re-marshaling ModelParams back through YAML is not expected to fail;
// if it somehow does, ModelParameters is left nil and the error is logged rather than
// propagated, since there is no unsafe state to report to the caller.
func snapshotRunConfig(ctx context.Context, logger logging.Logger, cfg config.RunConfig) RunConfigSnapshot {
	snapshot := RunConfigSnapshot{
		Name:                    cfg.Name,
		Model:                   cfg.Model,
		MaxRequestsPerMinute:    cfg.MaxRequestsPerMinute,
		TextOnly:                cfg.TextOnly,
		DisableStructuredOutput: cfg.DisableStructuredOutput,
	}
	if cfg.RetryPolicy != nil {
		snapshot.RetryPolicy = RetryPolicy{
			MaxRetryAttempts:    cfg.RetryPolicy.MaxRetryAttempts,
			InitialDelaySeconds: cfg.RetryPolicy.InitialDelaySeconds,
		}
	}
	if cfg.Pricing.IsSet() {
		// cfg is expected to have gone through config.ProviderConfig.GetRunsResolved, which
		// guarantees Currency is set whenever any price is, defaulting it when necessary.
		snapshot.Pricing = &Pricing{
			Currency:             cfg.Pricing.Currency,
			InputPerMillion:      cfg.Pricing.InputPerMillion,
			OutputPerMillion:     cfg.Pricing.OutputPerMillion,
			CacheReadPerMillion:  cfg.Pricing.CacheReadPerMillion,
			CacheWritePerMillion: cfg.Pricing.CacheWritePerMillion,
			ReasoningPerMillion:  cfg.Pricing.ReasoningPerMillion,
		}
	}
	if cfg.ModelParams == nil {
		return snapshot
	}

	data, err := yaml.Marshal(cfg.ModelParams)
	if err != nil {
		logger.Error(ctx, logging.LevelWarn, err, "%s: failed to marshal model parameters for run config snapshot", cfg.Name)
		return snapshot
	}

	var modelParams map[string]interface{}
	if err := yaml.Unmarshal(data, &modelParams); err != nil {
		logger.Error(ctx, logging.LevelWarn, err, "%s: failed to unmarshal model parameters for run config snapshot", cfg.Name)
		return snapshot
	}

	snapshot.ModelParameters = modelParams
	return snapshot
}

func (r *defaultRunner) Close(ctx context.Context) {
	for provider := range r.targets {
		if err := provider.Close(ctx); err != nil {
			r.logger.Warn().Err(err).Msgf("%s: failed to close provider", provider.Name())
		}
	}
	if err := r.validatorFactory.Close(ctx); err != nil {
		r.logger.Warn().Err(err).Msg("failed to close validator factory")
	}

	if r.toolValidator != nil {
		if err := r.toolValidator.Close(); err != nil {
			r.logger.Warn().Err(err).Msg("failed to close tool validator")
		}
	}
}

// populateErrorDetails injects additional error details into the provided ErrorDetails struct
// based on the error type. The Details field is populated with error-specific information.
func populateErrorDetails(errorDetails *ErrorDetails, err error) {
	var unmarshalErr *providers.ErrUnmarshalResponse
	var apiErr *providers.ErrAPIResponse
	var noActionableContentErr *providers.ErrNoActionableContent

	switch {
	case errors.As(err, &unmarshalErr):
		errorDetails.Details = map[string][]string{
			"Stop Reason":  {string(unmarshalErr.StopReason)},
			"Raw Response": utils.SplitLines(string(unmarshalErr.RawMessage)),
		}
	case errors.As(err, &noActionableContentErr):
		errorDetails.Details = map[string][]string{
			"Stop Reason": {string(noActionableContentErr.StopReason)},
		}
		if noActionableContentErr.StopDetails != nil {
			errorDetails.Details["Stop Details"] = utils.ToLines(noActionableContentErr.StopDetails)
		}
	case errors.As(err, &apiErr) && apiErr.Body != nil:
		errorDetails.Details = map[string][]string{
			"HTTP Response": utils.SplitLines(string(apiErr.Body)),
		}
	}
}

// transientFlagFor returns a pointer to true when err is known to be a transient/retryable
// error, or nil when transience is unknown. This is a best-effort classification based on
// the existing retry signal, not a complete error taxonomy.
func transientFlagFor(err error) *bool {
	if errors.Is(err, providers.ErrRetryable) {
		return utils.Ptr(true)
	}
	return nil
}

type countable int

func pluralize(tokens ...any) []interface{} {
	pluralized := make([]interface{}, 0, 2*len(tokens))
	for _, token := range tokens {
		pluralized = append(pluralized, token)
		if v, ok := any(token).(countable); ok {
			switch v {
			case 1:
				pluralized = append(pluralized, "")
			default:
				pluralized = append(pluralized, "s")
			}
		}
	}

	return pluralized
}

// toSemanticValidationDetails converts a validators.SemanticValidationDetails to its
// artifact-safe runners.SemanticValidationDetails projection, using the same
// snapshotRunConfig logic applied to the primary variant configuration. Returns nil when
// details is nil (validation was not performed by a judge).
func toSemanticValidationDetails(ctx context.Context, logger logging.Logger, details *validators.SemanticValidationDetails) *SemanticValidationDetails {
	if details == nil {
		return nil
	}
	return &SemanticValidationDetails{
		Verdict:       details.Verdict,
		JudgeName:     details.JudgeName,
		Provider:      details.Provider,
		Variant:       details.Variant,
		VariantConfig: snapshotRunConfig(ctx, logger, details.VariantConfig),
	}
}

func toTokenUsage(u providers.Usage) TokenUsage {
	return TokenUsage{
		InputTokens:           u.InputTokens,
		OutputTokens:          u.OutputTokens,
		ReasoningTokens:       u.ReasoningTokens,
		InputCacheWriteTokens: u.InputCacheWriteTokens,
		InputCacheReadTokens:  u.InputCacheReadTokens,
		InputTokenAccounting:  InputTokenAccounting(u.InputTokenAccounting),
		OutputTokenAccounting: OutputTokenAccounting(u.OutputTokenAccounting),
	}
}

func toToolUsage(u providers.Usage) (toolUsage map[string]ToolUsage) {
	toolUsage = make(map[string]ToolUsage, len(u.ToolUsage))
	for name, usage := range u.ToolUsage {
		callCount := usage.CallCount
		duration := time.Duration(usage.TotalDurationNs) // nanosecond is the natural unit of time.Duration
		toolUsage[name] = ToolUsage{
			CallCount:     &callCount,
			TotalDuration: &duration,
		}
	}
	return toolUsage
}

// toToolCallSummaries converts tool-package call summaries into the runners package's own,
// executor-agnostic ToolCallSummary shape (e.g. converting raw nanosecond counts to
// time.Duration), decoupling runners/formatters from any specific tool executor
// implementation. Returns nil for an empty input so a result with no recorded calls omits
// the field entirely, consistent with the rest of this package's optional-field conventions.
func toToolCallSummaries(calls []providertools.ToolCallSummary) []ToolCallSummary {
	if len(calls) == 0 {
		return nil
	}
	result := make([]ToolCallSummary, len(calls))
	for i, c := range calls {
		result[i] = ToolCallSummary{
			Tool:             c.Tool,
			CallID:           c.CallID,
			ConversationTurn: c.ConversationTurn,
			StartedAt:        c.StartedAt,
			CompletedAt:      c.CompletedAt,
			Duration:         nsPtrToDurationPtr(c.DurationNs),
			WallTime:         time.Duration(c.WallTimeNs),
			ExitCode:         c.ExitCode,
			TimedOut:         c.TimedOut,
			Status:           c.Status,
			Stdout:           toToolCallOutput(c.Stdout),
			Stderr:           toToolCallOutput(c.Stderr),
			ErrorMessage:     c.ErrorMessage,
		}
	}
	return result
}

// nsPtrToDurationPtr converts a nilable nanosecond count into a nilable time.Duration,
// preserving the nil (process never ran) vs zero distinction.
func nsPtrToDurationPtr(ns *int64) *time.Duration {
	if ns == nil {
		return nil
	}
	d := time.Duration(*ns)
	return &d
}

// toToolCallOutput converts a tool-package output capture into the public
// runners.ToolCallOutput shape. Returns nil when o is nil (the stream was never captured).
func toToolCallOutput(o *providertools.OutputCapture) *ToolCallOutput {
	if o == nil {
		return nil
	}
	return &ToolCallOutput{
		Bytes:     o.Bytes,
		Preview:   o.Preview,
		Truncated: o.Truncated,
	}
}

// validationMethodFor derives the ValidationMethod from resolved validation rules.
func validationMethodFor(rules config.ValidationRules) ValidationMethod {
	if rules.UseCustomValidator() {
		return ValidationMethodCustom
	}
	if rules.UseJudge() {
		return ValidationMethodSemantic
	}
	if rules.UseSchemaValidation() {
		return ValidationMethodSchema
	}
	return ValidationMethodExact
}
