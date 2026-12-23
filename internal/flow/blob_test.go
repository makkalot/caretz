package flow

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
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
