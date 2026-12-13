package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/lib/memory"
)

var ctx = context.Background()

func newStore(t *testing.T) (*Store, memory.Scope) {
	t.Helper()
	store := New(Options{
		Root:       t.TempDir(),
		PerProject: true,
		Now:        func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC) },
	})
	return store, memory.Scope{Project: "caretz-1a2b3c4d"}
}

func readProject(t *testing.T, store *Store, scope memory.Scope) string {
	t.Helper()
	_, path := store.Paths(scope)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func apply(t *testing.T, store *Store, scope memory.Scope, ops ...memory.Op) {
	t.Helper()
	if err := store.Apply(ctx, scope, ops); err != nil {
		t.Fatal(err)
	}
}

func TestAddCreatesFileWithTitleAndDate(t *testing.T) {
	store, scope := newStore(t)
	apply(t, store, scope, memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Run make test before saying a change is done."})

	want := "# Project memory\n\n- Run make test before saying a change is done. (2026-12-03)\n"
	if got := readProject(t, store, scope); got != want {
		t.Fatalf("memory.md =\n%s\nwant\n%s", got, want)
	}
	recall, err := store.Recall(ctx, scope)
	if err != nil || recall.Project != strings.TrimSpace(want) || recall.User != "" {
		t.Fatalf("recall = %+v, %v", recall, err)
	}
}

func TestAddToSections(t *testing.T) {
	store, scope := newStore(t)
	apply(t, store, scope,
		memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Section: "Build and test", Text: "Use make test."},
		memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Section: "Decisions", Text: "Memory lives outside the repo."},
		memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Section: "## build and TEST", Text: "Sandbox tests need Docker on macOS."},
	)
	want := "# Project memory\n\n" +
		"## Build and test\n\n- Use make test. (2026-12-03)\n- Sandbox tests need Docker on macOS. (2026-12-03)\n\n" +
		"## Decisions\n\n- Memory lives outside the repo. (2026-12-03)\n"
	if got := readProject(t, store, scope); got != want {
		t.Fatalf("memory.md =\n%s\nwant\n%s", got, want)
	}
}

func TestReplaceAndRemoveKeepHandWrittenText(t *testing.T) {
	store, scope := newStore(t)
	_, path := store.Paths(scope)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "# Project memory\n\nNotes I wrote myself.\n\n- Tests run with go test. (2026-01-01)\n- Old staging host is s1.\n  It moves in March. (2026-01-02)\n- Keep this one.\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	apply(t, store, scope,
		memory.Op{Action: memory.ActionReplace, Target: memory.TargetProject, Match: "go test", Text: "Tests run with make test."},
		memory.Op{Action: memory.ActionRemove, Target: memory.TargetProject, Match: "moves in March"},
	)
	want := "# Project memory\n\nNotes I wrote myself.\n\n- Tests run with make test. (2026-12-03)\n- Keep this one.\n"
	if got := readProject(t, store, scope); got != want {
		t.Fatalf("memory.md =\n%s\nwant\n%s", got, want)
	}
}

func TestRejectedChangesWriteNothing(t *testing.T) {
	store, scope := newStore(t)
	apply(t, store, scope,
		memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Use make test."},
		memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Use make lint."},
	)
	before := readProject(t, store, scope)

	cases := map[string]memory.Op{
		"no match":       {Action: memory.ActionRemove, Target: memory.TargetProject, Match: "docker"},
		"several match":  {Action: memory.ActionRemove, Target: memory.TargetProject, Match: "Use make"},
		"empty match":    {Action: memory.ActionReplace, Target: memory.TargetProject, Text: "x"},
		"duplicate":      {Action: memory.ActionAdd, Target: memory.TargetProject, Text: "use  make test. (2025-01-01)"},
		"empty text":     {Action: memory.ActionAdd, Target: memory.TargetProject, Text: "  "},
		"unknown target": {Action: memory.ActionAdd, Target: "team", Text: "x"},
		"unknown action": {Action: "append", Target: memory.TargetProject, Text: "x"},
	}
	for name, op := range cases {
		// The first op is valid; the bad one after it must undo it too.
		err := store.Apply(ctx, scope, []memory.Op{{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Fine entry."}, op})
		if !errors.Is(err, memory.ErrRejected) {
			t.Fatalf("%s: err = %v, want ErrRejected", name, err)
		}
		if got := readProject(t, store, scope); got != before {
			t.Fatalf("%s: memory changed:\n%s", name, got)
		}
	}
}

func TestLimit(t *testing.T) {
	store := New(Options{Root: t.TempDir(), UserLimit: 60})
	scope := memory.Scope{}
	long := memory.Op{Action: memory.ActionAdd, Target: memory.TargetUser, Text: strings.Repeat("word ", 20)}
	err := store.Apply(ctx, scope, []memory.Op{long})
	if !errors.Is(err, memory.ErrRejected) || !strings.Contains(err.Error(), "over its limit of 60") {
		t.Fatalf("err = %v", err)
	}

	// A file already over the limit by hand may still shrink.
	user, _ := store.Paths(scope)
	if err := os.MkdirAll(filepath.Dir(user), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(user, []byte("# User\n\n- "+strings.Repeat("a", 80)+"\n- short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	apply(t, store, scope, memory.Op{Action: memory.ActionRemove, Target: memory.TargetUser, Match: "short"})
}

func TestScopesAreSeparate(t *testing.T) {
	root := t.TempDir()
	store := New(Options{Root: root, PerProject: true})
	project := memory.Scope{Project: "p-1"}
	bot := memory.Scope{Project: "p-1", Owner: memory.Bot("reviewer")}
	if dir, _ := store.Dir(bot); dir != filepath.Join(root, "projects", "p-1", "peers", "reviewer") {
		t.Fatalf("bot dir = %q", dir)
	}
	channel := memory.Scope{Project: "p-1", Owner: memory.Channel("telegram--10042")}
	if dir, _ := store.Dir(channel); dir != filepath.Join(root, "projects", "p-1", "channels", "telegram--10042") {
		t.Fatalf("channel dir = %q", dir)
	}
	apply(t, store, bot, memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Approved the loader."})
	apply(t, store, channel, memory.Op{Action: memory.ActionAdd, Target: memory.TargetUser, Text: "Prefers replies in German."})
	for _, other := range []memory.Scope{project, bot} {
		recall, err := store.Recall(ctx, other)
		if err != nil || recall.User != "" {
			t.Fatalf("%+v user recall = %+v, %v; a channel's memory must stay its own", other, recall, err)
		}
	}
	for _, other := range []memory.Scope{project, channel} {
		recall, err := store.Recall(ctx, other)
		if err != nil || recall.Project != "" {
			t.Fatalf("%+v project recall = %+v, %v; a bot's memory must stay its own", other, recall, err)
		}
	}

	for _, bad := range []memory.Scope{
		{Project: ""}, {Project: "../x"},
		{Project: "p", Owner: memory.Bot("../../x")}, {Project: "p", Owner: memory.Bot("a/b")},
		{Project: "p", Owner: memory.Channel("..")}, {Project: "p", Owner: memory.Channel(`a\b`)},
		{Project: "p", Owner: memory.Owner{Kind: "../x", Name: "y"}}, {Project: "p", Owner: memory.Owner{Kind: memory.OwnerBot}},
	} {
		if _, err := store.Dir(bad); err == nil {
			t.Fatalf("Dir(%+v) should be refused", bad)
		}
	}
}

// A config root belongs to one deployment and keeps a single project set,
// but its bots and channels still keep their own.
func TestSingleSetKeepsOwnersApart(t *testing.T) {
	root := t.TempDir()
	single := New(Options{Root: root})
	if dir, _ := single.Dir(memory.Scope{Project: "anything"}); dir != root {
		t.Fatalf("single-set dir = %q", dir)
	}
	chatA := memory.Scope{Project: "anything", Owner: memory.Channel("telegram-1")}
	chatB := memory.Scope{Project: "anything", Owner: memory.Channel("telegram-2")}
	if dir, _ := single.Dir(chatA); dir != filepath.Join(root, "channels", "telegram-1") {
		t.Fatalf("channel dir = %q", dir)
	}
	apply(t, single, chatA, memory.Op{Action: memory.ActionAdd, Target: memory.TargetProject, Text: "Plans a trip to Lisbon."})
	for _, other := range []memory.Scope{{Project: "anything"}, chatB} {
		recall, err := single.Recall(ctx, other)
		if err != nil || recall.Project != "" {
			t.Fatalf("%+v recall = %+v, %v; one chat's memory leaked", other, recall, err)
		}
	}
}

func TestConcurrentWritersKeepEveryEntry(t *testing.T) {
	store, scope := newStore(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			text := "Entry number " + strings.Repeat("x", i+1)
			if err := store.Apply(ctx, scope, []memory.Op{{Action: memory.ActionAdd, Target: memory.TargetProject, Text: text}}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if got := strings.Count(readProject(t, store, scope), "\n- "); got != 20 {
		t.Fatalf("%d entries survived, want 20", got)
	}
}
