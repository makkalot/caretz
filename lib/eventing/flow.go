package eventing

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

const (
	FlowRunStarted       = "Flow.RunStarted"
	FlowRunResumed       = "Flow.RunResumed"
	FlowRunEnded         = "Flow.RunEnded"
	FlowStepStarted      = "Flow.StepStarted"
	FlowStepCompleted    = "Flow.StepCompleted"
	FlowStepFailed       = "Flow.StepFailed"
	FlowStepReset        = "Flow.StepReset"
	FlowQuestionAsked    = "Flow.QuestionAsked"
	FlowQuestionAnswered = "Flow.QuestionAnswered"
)

var FlowEventTypes = []string{
	FlowRunStarted, FlowRunResumed, FlowRunEnded,
	FlowStepStarted, FlowStepCompleted, FlowStepFailed, FlowStepReset,
	FlowQuestionAsked, FlowQuestionAnswered,
}

func IsFlowEvent(eventType string) bool {
	return slices.Contains(FlowEventTypes, eventType)
}

type FlowStatus string

const (
	FlowRunning     FlowStatus = "running"
	FlowDone        FlowStatus = "done"
	FlowFailed      FlowStatus = "failed"
	FlowWaiting     FlowStatus = "waiting"
	FlowCancelled   FlowStatus = "cancelled"
	FlowInterrupted FlowStatus = "interrupted"
)

type FlowBlob struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
}

// FlowValue holds a JSON value inline or refers to it by content hash.
type FlowValue struct {
	// Inline is opaque JSON text. Session stores may re-encode the envelope.
	Inline string    `json:"inline,omitempty"`
	Blob   *FlowBlob `json:"blob,omitempty"`
}

type FlowQuestion struct {
	Prompt   string            `json:"prompt"`
	Default  *string           `json:"default,omitempty"`
	Options  []string          `json:"options,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

type FlowAnswer struct {
	Text        string `json:"text"`
	UsedDefault bool   `json:"used_default,omitempty"`
}

// FlowEvent is one fact in a run's log. Revision changes on each append so
// consecutive facts with otherwise identical payloads survive store deduplication.
type FlowEvent struct {
	Type           string        `json:"-"`
	RunID          string        `json:"run_id"`
	Revision       uint64        `json:"revision"`
	Name           string        `json:"name,omitempty"`
	AutoApprove    bool          `json:"auto_approve,omitempty"`
	Status         FlowStatus    `json:"status,omitempty"`
	Key            string        `json:"key,omitempty"`
	Input          *FlowValue    `json:"input,omitempty"`
	Output         *FlowValue    `json:"output,omitempty"`
	Error          string        `json:"error,omitempty"`
	Usage          *llm.Usage    `json:"usage,omitempty"`
	ChildSessionID string        `json:"child_session_id,omitempty"`
	Question       *FlowQuestion `json:"question,omitempty"`
	Answer         *FlowAnswer   `json:"answer,omitempty"`
}

func NewFlowEvent(payload FlowEvent) (*types.Event, error) {
	if !IsFlowEvent(payload.Type) {
		return nil, fmt.Errorf("unknown flow event type %q", payload.Type)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode flow event: %w", err)
	}
	return types.NewEvent(types.NewOriginator(payload.RunID, 0), payload.Type, string(data)), nil
}

func DecodeFlowEvent(event *types.Event) (FlowEvent, error) {
	var payload FlowEvent
	if event == nil || !IsFlowEvent(event.EventType) {
		return payload, fmt.Errorf("expected a flow event")
	}
	if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
		return payload, fmt.Errorf("decode %s: %w", event.EventType, err)
	}
	payload.Type = event.EventType
	return payload, nil
}
