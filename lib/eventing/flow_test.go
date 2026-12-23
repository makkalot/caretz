package eventing_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	session "github.com/makkalot/caretz/internal/context"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/eventstore"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

func TestFlowEventRoundTrip(t *testing.T) {
	defaultAnswer := "yes"
	for _, kind := range eventing.FlowEventTypes {
		t.Run(kind, func(t *testing.T) {
			want := eventing.FlowEvent{
				Type: kind, RunID: "run", Revision: 17, Name: "research", AutoApprove: true,
				Status: eventing.FlowWaiting, Key: "round/step", Error: "error", ChildSessionID: "child",
				Input:    &eventing.FlowValue{Inline: json.RawMessage(`{"query":"hello"}`)},
				Output:   &eventing.FlowValue{Blob: &eventing.FlowBlob{Hash: "hash", Name: "flow-hash.json"}},
				Usage:    &llm.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
				Question: &eventing.FlowQuestion{Prompt: "Continue?", Default: &defaultAnswer, Options: []string{"yes", "no"}, Metadata: map[string]string{"scope": "test"}},
				Answer:   &eventing.FlowAnswer{Text: "yes", UsedDefault: true},
			}
			event, err := eventing.NewFlowEvent(want)
			if err != nil {
				t.Fatal(err)
			}
			line, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			var restored types.Event
			if err := json.Unmarshal(line, &restored); err != nil {
				t.Fatal(err)
			}
			got, err := eventing.DecodeFlowEvent(&restored)
			if err != nil || !reflect.DeepEqual(got, want) || restored.Originator.ID != want.RunID {
				t.Fatalf("decoded = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestFlowRevisionPreventsSessionStoreDeduplication(t *testing.T) {
	store, err := session.NewEventSessionStore("test", "run", "", eventstore.NewInMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, revision := range []uint64{1, 1, 2} {
		event, err := eventing.NewFlowEvent(eventing.FlowEvent{
			Type: eventing.FlowRunResumed, RunID: "run", Revision: revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		event.OccurredOn = at
		if err := store.Append(event); err != nil {
			t.Fatal(err)
		}
	}
	events, err := store.GetAllEvents("run")
	if err != nil || len(events) != 2 {
		t.Fatalf("store kept %d events, want 2: %v", len(events), err)
	}
	for i, event := range events {
		payload, err := eventing.DecodeFlowEvent(event)
		if err != nil || payload.Revision != uint64(i+1) {
			t.Fatalf("event %d revision = %d, %v", i, payload.Revision, err)
		}
	}
}
