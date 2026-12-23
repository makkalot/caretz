package flow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/makkalot/caretz/lib/eventing"
)

func TestBlobRoundTripAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	input := strings.Repeat("x", inlineLimit+1)
	output := strings.ToUpper(input)
	calls := 0
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Do(s, "large", input, func(_ context.Context, in string) (string, error) {
			calls++
			return strings.ToUpper(in), nil
		})
	})
	store := &memoryEvents{}
	blobs := DirectoryBlobs{Root: root}
	run := NewRun("blob", registry, store, blobs, nil)
	want, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := run.Start(t.Context(), "research", nil, false); err != nil || string(got) != string(want) {
		t.Fatalf("start: %d bytes, %v", len(got), err)
	}
	step := readState(t, store, "blob").Steps["large"]
	for _, value := range []struct {
		name string
		data []byte
	}{
		{step.Input.Blob.Name, []byte(`"` + input + `"`)},
		{step.Output.Blob.Name, want},
	} {
		data, err := root.ReadFile(value.name)
		if err != nil || string(data) != string(value.data) {
			t.Fatalf("blob %s: %d bytes, %v", value.name, len(data), err)
		}
	}
	if len(step.Input.Inline) != 0 || len(step.Output.Inline) != 0 {
		t.Fatal("large values were also stored inline")
	}
	resume := func(wantCalls int) {
		t.Helper()
		if got, err := run.Resume(t.Context()); err != nil || string(got) != string(want) || calls != wantCalls {
			t.Fatalf("resume: %d bytes, %v, %d calls want %d", len(got), err, calls, wantCalls)
		}
	}
	resume(1)
	names := []string{step.Input.Blob.Name, step.Output.Blob.Name}
	for i, name := range names {
		if err := root.Remove(name); err != nil {
			t.Fatal(err)
		}
		resume(2 + 2*i)
		if err := root.WriteFile(name, []byte(`"tampered"`), 0600); err != nil {
			t.Fatal(err)
		}
		resume(3 + 2*i)
	}
	resume(5)
}

type cancelBlobRead struct {
	BlobStore
	cancel context.CancelFunc
}

func (b cancelBlobRead) Read(ctx context.Context, _ string) ([]byte, error) {
	b.cancel()
	return nil, ctx.Err()
}

func TestCancelledBlobReadPreservesCompletedStep(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	calls := 0
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Do(s, "large", "input", func(_ context.Context, _ string) (string, error) {
			calls++
			return strings.Repeat("x", inlineLimit+1), nil
		})
	})
	const id = "cancel-read"
	blobs := DirectoryBlobs{Root: root}
	store := &memoryEvents{}
	run := NewRun(id, registry, store, blobs, nil)
	if _, err := run.Start(t.Context(), "research", nil, false); err != nil {
		t.Fatal(err)
	}
	before := readState(t, store, id).Steps["large"]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run = NewRun(id, registry, store, cancelBlobRead{BlobStore: blobs, cancel: cancel}, nil)
	if _, err := run.Resume(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("resume: %v", err)
	}
	after := readState(t, store, id)
	step := after.Steps["large"]
	if after.Status != eventing.FlowCancelled || step.Status != eventing.FlowDone || step.Revision != before.Revision || calls != 1 {
		t.Fatalf("cancel changed saved step: status %s, step %+v, calls %d", after.Status, step, calls)
	}
}
