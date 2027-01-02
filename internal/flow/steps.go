package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

// Steps carries the current key path. Flow code uses Scope and Each to extend it.
type Steps struct {
	*execution
	path string
}

func (s *Steps) reserve(key string) (string, error) {
	if err := s.ctx.Err(); err != nil {
		return "", err
	}
	if key == "" {
		return "", fmt.Errorf("empty flow key")
	}
	// Escape path segments so a literal slash cannot alias a nested key.
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	if s.path != "" {
		key = s.path + "/" + key
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting {
		return "", ErrWaiting
	}
	if _, ok := s.keys[key]; ok {
		return "", fmt.Errorf("duplicate flow key %q", key)
	}
	s.keys[key] = struct{}{}
	return key, nil
}

func Scope(s *Steps, key string) (*Steps, error) {
	path, err := s.reserve(key)
	if err != nil {
		return nil, err
	}
	return &Steps{execution: s.execution, path: path}, nil
}

type Role struct {
	Prompt string `json:"prompt"`
	Model  string `json:"model,omitempty"`
	// AllowedTools is the tool allowlist. A nil or empty list allows no tools.
	AllowedTools []string `json:"allowed_tools"`
}

type AgentRequest struct {
	RunID string
	Key   string
	Role  Role
	Input json.RawMessage
	// NewOutput returns a fresh pointer to the expected output type.
	NewOutput func() any
	// ValidateOutput validates a decoded pointer from NewOutput.
	ValidateOutput func(any) error
}

type AgentResult struct {
	Output         json.RawMessage
	Usage          llm.Usage
	ChildSessionID string
}

// AgentRunner starts a fresh child session for every request. On failure it
// can still report usage and the child session ID.
type AgentRunner interface {
	RunAgent(context.Context, AgentRequest) (AgentResult, error)
}

func Agent[In, Out any](s *Steps, key string, role Role, input In, validate func(Out) error) (Out, error) {
	if len(role.AllowedTools) == 0 {
		role.AllowedTools = []string{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		var zero Out
		return zero, fmt.Errorf("encode agent input: %w", err)
	}
	identity := struct {
		Role  Role            `json:"role"`
		Input json.RawMessage `json:"input"`
	}{role, data}
	return step(s, key, identity, validate, func(ctx context.Context, path string) (AgentResult, error) {
		if s.run.agents == nil {
			return AgentResult{}, fmt.Errorf("flow has no agent runner")
		}
		req := AgentRequest{RunID: s.run.id, Key: path, Role: role, Input: data, NewOutput: func() any { return new(Out) }}
		if validate != nil {
			req.ValidateOutput = func(v any) error {
				out, ok := v.(*Out)
				if !ok || out == nil {
					return fmt.Errorf("unexpected step output target %T", v)
				}
				return validate(*out)
			}
		}
		return s.run.agents.RunAgent(ctx, req)
	})
}

// StepAttempts counts recorded starts of steps with this final key segment.
// Call before issuing work when restoring a budget shared across executions.
func (s *Steps) StepAttempts(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for path, attempts := range s.state.attempts {
		if path == key || strings.HasSuffix(path, "/"+key) {
			count += attempts
		}
	}
	return count
}

func Do[In, Out any](s *Steps, key string, input In, work func(context.Context, In) (Out, error)) (Out, error) {
	return step[Out](s, key, input, nil, func(ctx context.Context, _ string) (AgentResult, error) {
		result, err := work(ctx, input)
		if err != nil {
			return AgentResult{}, err
		}
		data, err := json.Marshal(result)
		if err != nil {
			return AgentResult{}, fmt.Errorf("encode step output: %w", err)
		}
		return AgentResult{Output: data}, nil
	})
}

func step[Out any](s *Steps, key string, input any, validate func(Out) error, work func(context.Context, string) (AgentResult, error)) (Out, error) {
	var zero Out
	path, err := s.reserve(key)
	if err != nil {
		return zero, err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return zero, fmt.Errorf("encode step %q input: %w", path, err)
	}
	result, reused, err := savedStep(s, path, data, validate)
	if err != nil {
		return zero, err
	}
	if err := s.ctx.Err(); err != nil {
		return zero, err
	}
	if reused {
		return result, nil
	}
	value, err := saveValue(s.ctx, s.run.blobs, data)
	if err != nil {
		return zero, fmt.Errorf("save step %q input: %w", path, err)
	}
	event := eventing.FlowEvent{Type: eventing.FlowStepStarted, Key: path, Input: value}
	if err := s.emit(event); err != nil {
		return zero, err
	}
	var attempt AgentResult
	err = s.ctx.Err()
	if err == nil {
		attempt, err = work(s.ctx, path)
	}
	if err == nil && len(attempt.Output) == 0 {
		err = fmt.Errorf("empty step output")
	}
	event.Type, event.ChildSessionID = eventing.FlowStepCompleted, attempt.ChildSessionID
	if attempt.Usage != (llm.Usage{}) {
		event.Usage = &attempt.Usage
	}
	var output json.RawMessage
	if err == nil {
		output, err = json.Marshal(attempt.Output)
	}
	if err == nil {
		result, err = decodeResult(output, validate)
	}
	if err == nil {
		event.Output, err = saveValue(s.ctx, s.run.blobs, output)
	}
	if err != nil {
		event.Type, event.Error = eventing.FlowStepFailed, err.Error()
	}
	if saveErr := s.emit(event); saveErr != nil {
		return zero, saveErr
	}
	if err != nil {
		return zero, fmt.Errorf("step %q: %w", path, err)
	}
	return result, nil
}

func savedStep[Out any](s *Steps, path string, input json.RawMessage, validate func(Out) error) (Out, bool, error) {
	var zero Out
	s.mu.Lock()
	old := s.state.Steps[path]
	s.mu.Unlock()
	if old.Status != eventing.FlowDone {
		return zero, false, nil
	}
	previousInput, err := ReadValue(s.ctx, s.run.blobs, old.Input)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return zero, false, err
	}
	if err != nil || !bytes.Equal(previousInput, input) {
		return zero, false, nil
	}
	output, err := ReadValue(s.ctx, s.run.blobs, old.Output)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return zero, false, err
	}
	if err != nil {
		return zero, false, nil
	}
	result, err := decodeResult(output, validate)
	return result, err == nil, nil
}

func decodeResult[Out any](output json.RawMessage, validate func(Out) error) (Out, error) {
	var result Out
	if err := json.Unmarshal(output, &result); err != nil {
		return result, fmt.Errorf("decode step output: %w", err)
	}
	if validate != nil {
		if err := validate(result); err != nil {
			return result, fmt.Errorf("validate step output: %w", err)
		}
	}
	return result, nil
}

type ItemResult[Out any] struct {
	Value Out
	Err   error
}

// Each runs up to three item functions concurrently by default. Item functions
// are orchestration: use Do or Agent for work that should be saved and replayed.
// The optional limit applies to this Each invocation.
func Each[Item, Out any](s *Steps, key string, items []Item, id func(Item) string, work func(context.Context, *Steps, Item) (Out, error), limit ...int) ([]ItemResult[Out], error) {
	group, err := Scope(s, key)
	if err != nil {
		return nil, err
	}
	parallel := 3
	if len(limit) > 0 {
		if len(limit) != 1 || limit[0] < 1 {
			return nil, fmt.Errorf("Each requires one positive concurrency limit")
		}
		parallel = limit[0]
	}
	s.eachDepth.Add(1)
	defer s.eachDepth.Add(-1)
	scopes := make([]*Steps, len(items))
	for i, item := range items {
		scopes[i], err = Scope(group, id(item))
		if err != nil {
			return nil, err
		}
	}
	results := make([]ItemResult[Out], len(items))
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(parallel, len(items)) {
		workers.Go(func() {
			for s.ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= len(items) {
					return
				}
				results[i].Value, results[i].Err = work(s.ctx, scopes[i], items[i])
			}
		})
	}
	workers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return nil, s.saveErr
	}
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// Human may accept an equivalent earlier prompt when replaying a saved question.
func Human(s *Steps, key string, question eventing.FlowQuestion, earlierPrompt ...string) (string, error) {
	if s.eachDepth.Load() > 0 {
		return "", fmt.Errorf("Human cannot be called inside Each")
	}
	path, err := s.reserve(key)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	previous, auto := s.state.questions[path], s.state.AutoApprove
	pending := s.state.Pending != nil && s.state.Pending.Key == path
	s.mu.Unlock()
	currentJSON, err := json.Marshal(question)
	if err != nil {
		return "", fmt.Errorf("encode question %q: %w", path, err)
	}
	previousJSON, err := json.Marshal(previous.Question)
	if err != nil {
		return "", fmt.Errorf("encode saved question %q: %w", path, err)
	}
	same := bytes.Equal(previousJSON, currentJSON)
	for _, prompt := range earlierPrompt {
		if !same && previous.Question != nil && previous.Question.Prompt == prompt {
			earlier := question
			earlier.Prompt = prompt
			oldJSON, err := json.Marshal(earlier)
			if err != nil {
				return "", fmt.Errorf("encode earlier question %q: %w", path, err)
			}
			same = bytes.Equal(previousJSON, oldJSON)
		}
	}
	if same && previous.Answer != nil {
		return previous.Answer.Text, nil
	}
	if !same || !pending {
		if err := s.emit(eventing.FlowEvent{Type: eventing.FlowQuestionAsked, Key: path, Question: &question}); err != nil {
			return "", err
		}
	}
	if auto && question.Default != nil {
		answer := eventing.FlowAnswer{Text: *question.Default, UsedDefault: true}
		err := s.emit(eventing.FlowEvent{Type: eventing.FlowQuestionAnswered, Key: path, Answer: &answer})
		return answer.Text, err
	}
	s.mu.Lock()
	s.waiting = true
	s.mu.Unlock()
	return "", ErrWaiting
}
