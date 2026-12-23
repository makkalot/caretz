package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	session "github.com/makkalot/caretz/internal/context"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/eventstore"
	"github.com/makkalot/caretz/lib/types"
)

func TestVerifiedFacts(t *testing.T) {
	got := verifiedFacts([]fact{
		{Claim: "Supported", Quote: `"Sea   level" − rose`, URL: "invented URL"},
		{Claim: "Invented", Quote: "Sea level fell"},
		{Claim: "Whitespace", Quote: "  \t "},
	}, "The page says ‘Sea\nlevel’ — rose.", "https://source.example")
	if len(got) != 1 || got[0].Claim != "Supported" || got[0].URL != "https://source.example" {
		t.Fatalf("verified facts = %+v", got)
	}
}

func TestCitationValidationAndSources(t *testing.T) {
	for _, report := range []string{"No sources.", "Unknown [7].", "[0]", "[1] and [-1]", "[1, 2]", "[1](https://other.example)", "[999999999999999999999999999]", "[1] [^9]", "[1] [ 9]", "[1] 【9】", "[1] https://invented.example"} {
		if _, err := citationNumbers(report, 2); err == nil {
			t.Errorf("accepted %q", report)
		}
	}
	numbers, err := citationNumbers("[2] and [1] and [2]", 2)
	if err != nil || !slices.Equal(numbers, []int{1, 2}) {
		t.Fatalf("citations = %v, %v", numbers, err)
	}
	report, err := formatReport("Answer [2].", researchResults{
		Facts:    []fact{{URL: "https://unused.example"}, {Quote: "verified", URL: "https://used.example"}},
		Failures: []questionFailure{{"what failed", "no pages"}},
	})
	if err != nil || !strings.Contains(report, "[2] <https://used.example>") || !strings.Contains(report, "what failed: no pages") || strings.Contains(report, "unused.example") {
		t.Fatalf("report = %s, %v", report, err)
	}
}

type testEvents struct{ *session.EventSessionStore }

func (s testEvents) Events(_ context.Context, id string) ([]*types.Event, error) {
	return s.GetAllEvents(id)
}

func (s testEvents) Append(_ context.Context, event *types.Event) error {
	return s.EventSessionStore.Append(event)
}

type scriptedAgent func(flow.AgentRequest) (any, error)

func (f scriptedAgent) RunAgent(_ context.Context, req flow.AgentRequest) (flow.AgentResult, error) {
	if req.Role.AllowedTools == nil || len(req.Role.AllowedTools) != 0 {
		return flow.AgentResult{}, fmt.Errorf("research agent %s has tools: %v", req.Key, req.Role.AllowedTools)
	}
	value, err := f(req)
	if err != nil {
		return flow.AgentResult{}, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return flow.AgentResult{}, err
	}
	target := req.NewOutput()
	if err := json.Unmarshal(data, target); err != nil {
		return flow.AgentResult{}, err
	}
	if req.ValidateOutput != nil {
		if err := req.ValidateOutput(target); err != nil {
			return flow.AgentResult{}, err
		}
	}
	return flow.AgentResult{Output: data}, nil
}

type fakeWeb struct {
	mu       sync.Mutex
	searches []string
	fetches  []string
	search   func(string) ([]string, error)
}

func (*fakeWeb) WithSearchBudget(ctx context.Context, _ int) (context.Context, error) {
	return ctx, nil
}

func (w *fakeWeb) Search(_ context.Context, question string, limit int) ([]string, error) {
	if limit != maxPages {
		return nil, fmt.Errorf("asked for %d pages, want %d", limit, maxPages)
	}
	w.mu.Lock()
	w.searches = append(w.searches, question)
	w.mu.Unlock()
	if w.search != nil {
		return w.search(question)
	}
	return []string{"https://source.example"}, nil
}

func (w *fakeWeb) Fetch(_ context.Context, address string) (Page, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fetches = append(w.fetches, address)
	return Page{URL: address, Text: "The water rose."}, nil
}

func openResearch(t *testing.T, web Web, agent scriptedAgent) (*flow.Run, testEvents, *os.Root) {
	t.Helper()
	reg := &flow.Registry{}
	if err := reg.Register(Definition(web)); err != nil {
		t.Fatal(err)
	}
	store, err := session.NewEventSessionStore("test", "run", "", eventstore.NewInMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	events := testEvents{store}
	return flow.NewRun("run", reg, events, flow.DirectoryBlobs{Root: root}, agent), events, root
}

func TestResearchLimitsAndSearchResultProvenance(t *testing.T) {
	pages := []string{"file:///private", "https://source.example/one", "https://source.example/one",
		"https://source.example/two", "https://source.example/three", "https://source.example/four"}
	web := &fakeWeb{search: func(question string) ([]string, error) {
		if question == "q2" {
			return nil, fmt.Errorf("search unavailable")
		}
		return pages, nil
	}}
	run, _, root := openResearch(t, web, func(req flow.AgentRequest) (any, error) {
		switch req.Role.Prompt {
		case plannerPrompt:
			return questions{[]string{"q1", "Q1", "q2", "q3", "q4", "q5", "q6"}}, nil
		case extractorPrompt:
			var page extractInput
			if err := json.Unmarshal(req.Input, &page); err != nil {
				return nil, err
			}
			if page.Page != "The water rose." {
				return nil, fmt.Errorf("extractor did not get exactly one page: %q", page.Page)
			}
			return pageFacts{[]fact{{Claim: "Water rose", Quote: "water rose", URL: "https://invented.example"}}}, nil
		case gapPrompt:
			return questions{[]string{"Q1", "g1", "g2", "g3", "g4", "g5", "g6"}}, nil
		case writerPrompt:
			return draftReport{"Water rose [1]."}, nil
		default:
			return nil, fmt.Errorf("unexpected role %q", req.Key)
		}
	})
	got, err := run.Start(t.Context(), Name, "What happened?", true)
	if err != nil {
		t.Fatal(err)
	}
	var report string
	if err := json.Unmarshal(got, &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report, "q2:") || !strings.Contains(report, "search unavailable") || !strings.Contains(report, pages[1]) || strings.Contains(report, "invented.example") {
		t.Fatalf("report = %s", report)
	}
	data, err := root.ReadFile("report.md")
	if err != nil || string(data) != report {
		t.Fatalf("saved report = %q, %v", data, err)
	}
	want := []string{"g1", "g2", "g3", "g4", "g5", "q1", "q2", "q3", "q4", "q5"}
	slices.Sort(web.searches)
	if !slices.Equal(web.searches, want) || len(web.fetches) != 27 {
		t.Fatalf("searches = %v, fetches = %d", web.searches, len(web.fetches))
	}
	for _, address := range web.fetches {
		if !slices.Contains(pages[1:5], address) {
			t.Errorf("unexpected fetch: %s", address)
		}
	}
}

func TestResearchApprovals(t *testing.T) {
	for _, answer := range []string{"go", "yes", "approve", "stop", "use a narrower question", "--yes"} {
		t.Run(answer, func(t *testing.T) {
			web := &fakeWeb{}
			run, store, _ := openResearch(t, web, func(req flow.AgentRequest) (any, error) {
				switch req.Role.Prompt {
				case plannerPrompt:
					if req.Key == "draft-2/plan" {
						var revised draftInput
						if err := json.Unmarshal(req.Input, &revised); err != nil {
							return nil, err
						}
						if revised.Feedback != answer || !slices.Equal(revised.Previous, []string{"draft"}) {
							return nil, fmt.Errorf("revision input = %+v", revised)
						}
						return questions{[]string{"revised"}}, nil
					}
					return questions{[]string{"draft"}}, nil
				case extractorPrompt:
					return pageFacts{[]fact{{Claim: "Rise", Quote: "water rose"}}}, nil
				case gapPrompt:
					return questions{[]string{}}, nil
				case writerPrompt:
					return draftReport{"Rise [1]."}, nil
				default:
					return nil, fmt.Errorf("unexpected role %s", req.Key)
				}
			})
			auto := answer == "--yes"
			got, err := run.Start(t.Context(), Name, "Question", auto)
			if !auto {
				if !errors.Is(err, flow.ErrWaiting) || len(web.searches) != 0 {
					t.Fatalf("start = %s, %v with %v searches", got, err, web.searches)
				}
				if err := run.Answer(t.Context(), "draft-1/approval", answer); err != nil {
					t.Fatal(err)
				}
				got, err = run.Resume(t.Context())
			}
			if answer == "use a narrower question" {
				if !errors.Is(err, flow.ErrWaiting) || len(web.searches) != 0 {
					t.Fatalf("revision = %s, %v with %v searches", got, err, web.searches)
				}
				if err := run.Answer(t.Context(), "draft-2/approval", "go"); err != nil {
					t.Fatal(err)
				}
				got, err = run.Resume(t.Context())
				if !slices.Equal(web.searches, []string{"revised"}) {
					t.Fatalf("searched %v, want the approved revision", web.searches)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if answer == "stop" {
				if !strings.Contains(string(got), "stopped") || len(web.searches) != 0 {
					t.Fatalf("stop = %s, searches = %v", got, web.searches)
				}
				return
			}
			if !strings.Contains(string(got), "Rise [1]") {
				t.Fatalf("report = %s", got)
			}
			if auto {
				events, err := store.Events(t.Context(), "run")
				if err != nil {
					t.Fatal(err)
				}
				for _, event := range events {
					if event.EventType == eventing.FlowQuestionAnswered {
						e, err := eventing.DecodeFlowEvent(event)
						if err == nil && e.Answer != nil && e.Answer.UsedDefault && e.Answer.Text == "go" {
							return
						}
					}
				}
				t.Fatal("--yes did not persist the default answer")
			}
		})
	}
}

func TestResearchFailsWhenAllQuotesAreInvented(t *testing.T) {
	run, _, _ := openResearch(t, &fakeWeb{}, func(req flow.AgentRequest) (any, error) {
		switch req.Role.Prompt {
		case plannerPrompt:
			return questions{[]string{"query"}}, nil
		case extractorPrompt:
			return pageFacts{[]fact{{Claim: "Invented", Quote: "water fell"}}}, nil
		case gapPrompt:
			return questions{[]string{}}, nil
		default:
			return nil, fmt.Errorf("unexpected writer call")
		}
	})
	if _, err := run.Start(t.Context(), Name, "question", true); err == nil || !strings.Contains(err.Error(), "research collected no verified facts") {
		t.Fatalf("run error = %v", err)
	}
}

func TestResearchReplayIgnoresVolatileFailureDetails(t *testing.T) {
	attempts, gapCalls, writerCalls := 0, 0, 0
	web := &fakeWeb{search: func(question string) ([]string, error) {
		if question == "unstable" {
			attempts++
			return nil, fmt.Errorf("dial port %d: connection refused\n[%d web searches left this turn]", 1234+attempts, attempts)
		}
		return []string{"https://source.example"}, nil
	}}
	run, _, _ := openResearch(t, web, func(req flow.AgentRequest) (any, error) {
		switch req.Role.Prompt {
		case plannerPrompt:
			return questions{[]string{"stable", "unstable"}}, nil
		case extractorPrompt:
			return pageFacts{[]fact{{Claim: "Rise", Quote: "water rose"}}}, nil
		case gapPrompt:
			gapCalls++
		case writerPrompt:
			writerCalls++
		default:
			return nil, fmt.Errorf("unexpected role %s", req.Key)
		}
		if !strings.Contains(string(req.Input), `"failed_questions":["unstable"]`) ||
			strings.Contains(string(req.Input), "connection refused") {
			return nil, fmt.Errorf("unexpected model input: %s", req.Input)
		}
		if req.Role.Prompt == gapPrompt {
			return questions{[]string{}}, nil
		}
		return draftReport{"Rise [1]."}, nil
	})
	first, err := run.Start(t.Context(), Name, "question", true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := run.Resume(t.Context())
	if err != nil || string(first) != string(second) || attempts != 2 || gapCalls != 1 || writerCalls != 1 {
		t.Fatalf("resume = %s, %v; search attempts %d, gap calls %d, writer calls %d", second, err, attempts, gapCalls, writerCalls)
	}
}

func TestResearchReportsWithFactsWhenGapCheckFails(t *testing.T) {
	run, _, _ := openResearch(t, &fakeWeb{}, func(req flow.AgentRequest) (any, error) {
		switch req.Role.Prompt {
		case plannerPrompt:
			return questions{[]string{"find evidence"}}, nil
		case extractorPrompt:
			return pageFacts{[]fact{{Claim: "Rise", Quote: "water rose"}}}, nil
		case gapPrompt:
			return map[string][]string{"results": {}}, nil
		case writerPrompt:
			return draftReport{"Rise [1]."}, nil
		default:
			return nil, fmt.Errorf("unexpected role %s", req.Key)
		}
	})
	out, err := run.Start(t.Context(), Name, "question", true)
	if err != nil || !strings.Contains(string(out), "gap check failed") || !strings.Contains(string(out), "Rise [1]") {
		t.Fatalf("report = %s, %v", out, err)
	}
}
