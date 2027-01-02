package flow

import (
	"fmt"
	"strings"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/types"
)

type State struct {
	ID, Name          string
	Revision          uint64
	AutoApprove       bool
	Status            eventing.FlowStatus
	Input, Output     *eventing.FlowValue
	Error             string
	Steps             map[string]StepState
	Pending           *eventing.FlowEvent
	TotalTokens       int64
	Active, Completed int

	questions map[string]eventing.FlowEvent
	attempts  map[string]int
}

type StepState struct {
	Status eventing.FlowStatus
	eventing.FlowEvent
}

// Replay derives state from a session log. Set live only when its execution
// is known to be active. A persisted log alone cannot prove that.
func Replay(runID string, events []*types.Event, live bool) (State, error) {
	s := State{
		ID: runID, Steps: make(map[string]StepState),
		questions: make(map[string]eventing.FlowEvent),
		attempts:  make(map[string]int),
	}
	for _, envelope := range events {
		if !eventing.IsFlowEvent(envelope.EventType) {
			continue
		}
		event, err := eventing.DecodeFlowEvent(envelope)
		if err != nil {
			return State{}, err
		}
		if event.RunID != runID {
			continue
		}
		if event.Revision != s.Revision+1 || (s.Revision == 0) != (event.Type == eventing.FlowRunStarted) {
			return State{}, fmt.Errorf("invalid flow %q revision %d at %s", runID, event.Revision, event.Type)
		}
		s.apply(event)
	}
	if s.Status == eventing.FlowRunning && !live {
		s.Status = eventing.FlowInterrupted
	}
	for key, step := range s.Steps {
		switch step.Status {
		case eventing.FlowRunning:
			if s.Status == eventing.FlowRunning {
				s.Active++
			} else {
				step.Status = eventing.FlowInterrupted
				s.Steps[key] = step
			}
		case eventing.FlowDone:
			s.Completed++
		}
	}
	return s, nil
}

func (s *State) apply(e eventing.FlowEvent) {
	s.Revision = e.Revision
	switch e.Type {
	case eventing.FlowRunStarted:
		s.Name, s.Input, s.AutoApprove = e.Name, e.Input, e.AutoApprove
		s.Status = eventing.FlowRunning
	case eventing.FlowRunResumed:
		s.Status, s.Output, s.Error = eventing.FlowRunning, nil, ""
		for key, step := range s.Steps {
			if step.Status == eventing.FlowRunning {
				step.Status = eventing.FlowInterrupted
				s.Steps[key] = step
			}
		}
	case eventing.FlowRunEnded:
		s.Status, s.Output, s.Error = e.Status, e.Output, e.Error
		if e.Status == eventing.FlowDone {
			s.Pending = nil
		}
	case eventing.FlowStepStarted:
		s.attempts[e.Key]++
		s.Steps[e.Key] = StepState{Status: eventing.FlowRunning, FlowEvent: e}
	case eventing.FlowStepCompleted, eventing.FlowStepFailed:
		status := eventing.FlowDone
		if e.Type == eventing.FlowStepFailed {
			status = eventing.FlowFailed
		}
		s.Steps[e.Key] = StepState{Status: status, FlowEvent: e}
		if e.Usage != nil {
			s.TotalTokens += e.Usage.TotalTokens
		}
	case eventing.FlowStepReset:
		delete(s.Steps, e.Key)
		delete(s.questions, e.Key)
		if s.Pending != nil && s.Pending.Key == e.Key {
			s.Pending = nil
		}
	case eventing.FlowQuestionAsked:
		s.questions[e.Key] = e
		s.Pending = &e
	case eventing.FlowQuestionAnswered:
		question := s.questions[e.Key]
		question.Answer = e.Answer
		s.questions[e.Key] = question
		if s.Pending != nil && s.Pending.Key == e.Key {
			s.Pending = nil
		}
	}
}

// HasStep reports whether key identifies a recorded step or Human question.
func (s State) HasStep(key string) bool {
	_, step := s.Steps[key]
	_, question := s.questions[key]
	return step || question
}

func (s State) Progress() string {
	id := s.ID
	if len(id) > 4 {
		id = id[:4]
	}
	tokens := fmt.Sprint(s.TotalTokens)
	if s.TotalTokens >= 1000 {
		tokens = strings.TrimSuffix(fmt.Sprintf("%.1f", float64(s.TotalTokens)/1000), ".0") + "k"
	}
	return fmt.Sprintf("%s %s · %s · %d/%d steps, %d running · %s tokens",
		s.Name, id, s.Status, s.Completed, len(s.Steps), s.Active, tokens)
}
