//go:build e2e

package e2e

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var repetitionGuard = story.NewFeature("Recovering from repetition in a reply",
	"As a developer\n"+
		"I want caretz to cut looping replies\n"+
		"So that the assistant can finish the current step")

const (
	repeatedReasoning = "I should inspect the same configuration again. "
	repeatedAnswer    = "The configuration still needs to be checked. "
	recoveryNote      = "[caretz] Your last reply was cut off because it kept repeating itself. Don't restart the analysis. Pick the next step and do it now."
)

func TestRepetitionFixedByNote(t *testing.T) {
	s := repetitionGuard.Scenario(t, "a temporary note gets the assistant back on track")
	s.Given().
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.Writes("result.txt", "done")).
		Model(story.Replies("The result is ready"))
	s.When().Ask("write the result")
	s.Then().Succeeds().RequestCount(3).
		Stdout(story.Contains("The result is ready")).
		Stderr(story.Contains("[loop-guard] repetition detected (reasoning), retrying with a recovery note")).
		File("result.txt", story.Contains("done")).
		RecordedEvent("LoopGuard.Repetition").
		That("the retry appends the note to the last message and preserves the earlier messages", checkRepetitionRetry(1, 2)).
		That("the next step carries neither the note nor the cut reply", checkCleanStep(3)).
		ContextHistory(story.Not(story.Contains(repeatedReasoning))).
		ContextHistory(story.Not(story.Contains(recoveryNote)))
}

func TestRepetitionFixedWithThinkingOff(t *testing.T) {
	s := repetitionGuard.Scenario(t, "caretz turns thinking off for one retry")
	s.Given().Config(`{
  "provider": {
    "local": {
      "options": {"baseURL": "http://localhost:8000/v1"},
      "models": {
        "assistant": {
          "model": "fake-assistant",
          "thinkingOffSupported": true,
          "params": {"chat_template_kwargs": {"enable_thinking": true, "custom": "keep"}}
        }
      }
    }
  }
}`).
		Model(story.Writes("result.txt", "first edit")).
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.Writes("result.txt", "second edit")).
		Model(story.Replies("Both edits are complete"))
	s.When().Ask("write the result", "--model", "local/assistant")
	s.Then().Succeeds().RequestCount(5).
		Stderr(story.Contains("[loop-guard] repetition detected (reasoning), retrying with thinking off")).
		File("result.txt", story.Contains("second edit")).
		That("both retries reuse the earlier messages and append one note to the tool result", checkRepetitionRetry(2, 3)).
		That("the thinking-off retry also carries the temporary note", checkRepetitionRetry(2, 4)).
		That("only the second retry turns thinking off and preserves other template options", func(s *story.Story) error {
			for i, req := range s.LLM.Requests() {
				want := "true"
				if i == 3 {
					want = "false"
				}
				if kwargs := req.ChatTemplateKwargs; string(kwargs["enable_thinking"]) != want || string(kwargs["custom"]) != `"keep"` {
					return fmt.Errorf("request %d has template options %s", i+1, req.Raw)
				}
			}
			return nil
		}).
		That("the next step carries neither the note nor the cut reply", checkCleanStep(5))
}

func TestRepetitionEndsTurnAndKeepsCompletedWork(t *testing.T) {
	s := repetitionGuard.Scenario(t, "a third loop ends the turn and keeps completed work")
	s.Given().
		Model(story.Writes("result.txt", "completed edit")).
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.RepeatsReasoning(repeatedReasoning, 40))
	s.When().Ask("write the result", "--model", "Qwen-test")
	s.Then().ExitCode(1).RequestCount(4).
		File("result.txt", story.Contains("completed edit")).
		Stderr(story.Contains("[loop-guard] repetition detected (reasoning), ending the turn")).
		RecordedEvent("LoopGuard.Repetition").
		ContextHistory(story.Not(story.Contains(recoveryNote))).
		ContextHistory(story.Not(story.Contains(repeatedReasoning)))
}

func TestRepetitionDisabledInConfig(t *testing.T) {
	s := repetitionGuard.Scenario(t, "a local model can finish a repeating reply when the guard is off")
	s.Given().Config(`{
  "profiles": {
    "general": {
      "loopGuard": {"repetition": {"mode": "off"}}
    }
  }
}`).Model(story.RepeatsAnswer(repeatedAnswer, 60), story.Replies("End of the original reply"))
	s.When().Ask("check the configuration")
	s.Then().Succeeds().RequestCount(1).
		Stdout(story.Contains(strings.Repeat(repeatedAnswer, 2))).
		Stdout(story.Contains("End of the original reply")).
		Stderr(story.Not(story.Contains("[loop-guard]")))
}

func TestRepetitionEndsOnSecondLoopWithoutThinkingSwitch(t *testing.T) {
	s := repetitionGuard.Scenario(t, "a second loop ends the turn when thinking cannot be turned off")
	s.Given().Config(`{
  "provider": {
    "local": {
      "options": {"baseURL": "http://localhost:8000/v1"},
      "models": {
        "assistant": {"model": "Qwen-test", "thinkingOffSupported": false}
      }
    }
  }
}`).
		Model(story.Writes("result.txt", "completed edit")).
		Model(story.RepeatsReasoning(repeatedReasoning, 40)).
		Model(story.RepeatsReasoning(repeatedReasoning, 40))
	s.When().Ask("write the result", "--model", "local/assistant")
	s.Then().ExitCode(1).RequestCount(3).
		Stderr(story.Contains("[loop-guard] repetition detected (reasoning), retrying with a recovery note")).
		Stderr(story.Contains("[loop-guard] repetition detected (reasoning), ending the turn")).
		Stderr(story.Not(story.Contains("retrying with thinking off"))).
		File("result.txt", story.Contains("completed edit")).
		That("the only retry appends the note to the last message", checkRepetitionRetry(2, 3)).
		ContextHistory(story.Not(story.Contains(repeatedReasoning))).
		ContextHistory(story.Not(story.Contains(recoveryNote)))
}

func TestRepetitionInAnswerText(t *testing.T) {
	s := repetitionGuard.Scenario(t, "caretz cuts repetition in the visible answer")
	s.Given().
		Model(story.RepeatsAnswer(repeatedAnswer, 60)).
		Model(story.Replies("The configuration is valid"))
	s.When().Ask("check the configuration")
	s.Then().Succeeds().RequestCount(2).
		Stdout(story.Equals("The configuration is valid\n")).
		Stderr(story.Contains("[loop-guard] repetition detected (answer), retrying with a recovery note")).
		ContextHistory(story.Not(story.Contains(repeatedAnswer))).
		ContextHistory(story.Not(story.Contains(recoveryNote)))
}

func TestRepetitionEnabledForHostedModelWithCustomAnswerThreshold(t *testing.T) {
	s := repetitionGuard.Scenario(t, "a hosted model's short repeating answer is cut at the configured threshold")
	s.Given().Config(`{
  "provider": {
    "hosted": {
      "local": false,
      "options": {"baseURL": "$MODEL_URL"},
      "models": {"assistant": {}}
    }
  },
  "profiles": {
    "general": {
      "loopGuard": {
        "repetition": {"mode": "on", "answer": {"repeats": 3, "characters": 100}}
      }
    }
  }
}`).
		Model(story.RepeatsAnswer(repeatedAnswer, 3)).
		Model(story.Replies("The configuration is valid"))
	s.When().Ask("check the configuration", "--model", "hosted/assistant")
	s.Then().Succeeds().RequestCount(2).
		Stdout(story.Equals("The configuration is valid\n")).
		Stderr(story.Contains("[loop-guard] repetition detected (answer), retrying with a recovery note")).
		That("the retry appends the note to the last message", checkRepetitionRetry(1, 2)).
		ContextHistory(story.Not(story.Contains(repeatedAnswer))).
		ContextHistory(story.Not(story.Contains(recoveryNote)))
}

func TestRepetitionReportedByProvider(t *testing.T) {
	s := repetitionGuard.Scenario(t, "caretz retries when the provider reports a repetition stop")
	const partial = "I started checking the configuration."
	s.Given().
		Model(story.Replies(partial), story.StopsWithReason("Repetition limit reached")).
		Model(story.Replies("The configuration is valid"))
	s.When().Ask("check the configuration")
	s.Then().Succeeds().RequestCount(2).
		Stdout(story.Equals("The configuration is valid\n")).
		Stderr(story.Contains("[loop-guard] repetition detected (answer), retrying with a recovery note")).
		ContextHistory(story.Not(story.Contains(partial))).
		ContextHistory(story.Not(story.Contains(recoveryNote)))
}

func checkRepetitionRetry(original, retry int) func(*story.Story) error {
	return func(s *story.Story) error {
		requests := s.LLM.Requests()
		base, actual := requests[original-1], requests[retry-1]
		if len(base.Messages) != len(actual.Messages) || !reflect.DeepEqual(base.Tools, actual.Tools) {
			return fmt.Errorf("retry changed message count or offered tools")
		}
		base.Messages = slices.Clone(base.Messages)
		base.Messages[len(base.Messages)-1].Content += "\n\n" + recoveryNote
		if !reflect.DeepEqual(base.Messages, actual.Messages) {
			return fmt.Errorf("retry changed messages beyond appending the note to the last message")
		}
		return nil
	}
}

func checkCleanStep(n int) func(*story.Story) error {
	return func(s *story.Story) error {
		request := s.LLM.Requests()[n-1]
		if strings.Contains(string(request.Raw), recoveryNote) || strings.Contains(string(request.Raw), repeatedReasoning) ||
			string(request.ChatTemplateKwargs["enable_thinking"]) == "false" {
			return fmt.Errorf("request %d carries repetition recovery state", n)
		}
		return nil
	}
}
