package slashcmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/research"
	"github.com/makkalot/caretz/internal/tools"
)

type ResearchCommand struct{}

func (ResearchCommand) Name() string      { return research.Name }
func (ResearchCommand) Aliases() []string { return nil }
func (ResearchCommand) Description() string {
	return "Research a question and report with checked quotes"
}
func (ResearchCommand) Usage() string {
	return "/research [--yes] QUESTION | /research --answer RUN ANSWER | /research --resume RUN"
}

func (c ResearchCommand) Run(ctx context.Context, session *agent.AgentSession, args string) (Result, error) {
	if session == nil {
		return Result{}, fmt.Errorf("agent session is required")
	}
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return Result{}, fmt.Errorf("usage: %s", c.Usage())
	}
	reg := &flow.Registry{}
	if err := reg.Register(research.Definition(researchWeb{session})); err != nil {
		return Result{}, err
	}
	var id string
	var err error
	switch fields[0] {
	case "--answer":
		if len(fields) < 3 {
			return Result{}, fmt.Errorf("usage: /research --answer RUN ANSWER")
		}
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(args), fields[0]))
		answer := strings.TrimSpace(strings.TrimPrefix(rest, fields[1]))
		id, err = session.AnswerBackgroundFlow(ctx, reg, fields[1], "", answer, 0)
	case "--resume":
		if len(fields) != 2 {
			return Result{}, fmt.Errorf("usage: /research --resume RUN")
		}
		id, err = session.ResumeBackgroundFlow(ctx, reg, fields[1], 0)
	default:
		question := strings.TrimSpace(args)
		yes := fields[0] == "--yes"
		if yes || fields[0] == "--" {
			question = strings.TrimSpace(strings.TrimPrefix(question, fields[0]))
		} else if strings.HasPrefix(fields[0], "--") {
			return Result{}, fmt.Errorf("unknown research option %q", fields[0])
		}
		if question == "" {
			return Result{}, fmt.Errorf("a research question is required")
		}
		for _, tool := range []string{"WebSearch", "WebFetch"} {
			if !session.BackgroundWebToolEnabled(tool) {
				return Result{}, fmt.Errorf("/research requires %s to be enabled and configured", tool)
			}
		}
		id, err = session.StartBackgroundFlow(ctx, reg, research.Name, question, agent.FlowOptions{AutoApprove: yes})
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Message: "Research run " + id + " queued."}, nil
}

type researchWeb struct{ session *agent.AgentSession }

func (w researchWeb) WithSearchBudget(ctx context.Context, used int) (context.Context, error) {
	return w.session.WithBackgroundWebSearchBudget(ctx, used)
}

func (w researchWeb) Search(ctx context.Context, query string, limit int) ([]string, error) {
	result, err := w.session.SearchBackgroundWeb(ctx, tools.WebSearchToolArguments{Query: query, MaxResults: limit})
	if err != nil {
		return nil, err
	}
	urls := make([]string, 0, len(result.Results))
	for _, page := range result.Results {
		urls = append(urls, page.URL)
	}
	return urls, nil
}

func (w researchWeb) Fetch(ctx context.Context, address string) (research.Page, error) {
	url, text, err := w.session.FetchBackgroundWeb(ctx, tools.WebFetchToolArguments{URL: address, MaxBytes: tools.MaxToolOutputBytes})
	return research.Page{URL: url, Text: text}, err
}
