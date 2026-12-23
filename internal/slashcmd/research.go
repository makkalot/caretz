package slashcmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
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
	return "/research [--yes] QUESTION"
}

func (c ResearchCommand) Run(ctx context.Context, session *agent.AgentSession, args string) (Result, error) {
	controller, err := sessionFlowController(session)
	if err != nil {
		return Result{}, err
	}
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return Result{}, fmt.Errorf("usage: %s", c.Usage())
	}
	question := strings.TrimSpace(args)
	yes := fields[0] == "--yes"
	if yes || fields[0] == "--" {
		question = strings.TrimSpace(strings.TrimPrefix(question, fields[0]))
	} else if strings.HasPrefix(fields[0], "--") {
		return Result{}, fmt.Errorf("unknown research option %q. Use /flow:answer or /flow:resume for existing runs", fields[0])
	}
	if question == "" {
		return Result{}, fmt.Errorf("a research question is required")
	}
	message, err := controller.start(ctx, research.Name, question, yes)
	return Result{Message: message}, err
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
