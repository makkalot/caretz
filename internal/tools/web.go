package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/lib/llm"
)

const (
	DefaultWebSearchResults = 5
	MaxWebSearchResults     = 20
	DefaultWebFetchBytes    = 20 * 1024
	tavilySearchURL         = "https://api.tavily.com/search"
	tavilyExtractURL        = "https://api.tavily.com/extract"
	braveSearchURL          = "https://api.search.brave.com/res/v1/web/search"
)

type WebSearchToolArguments struct {
	Query          string   `json:"query"`
	MaxResults     int      `json:"max_results"`
	SearchDepth    string   `json:"search_depth"`
	Topic          string   `json:"topic"`
	TimeRange      string   `json:"time_range"`
	IncludeDomains []string `json:"include_domains"`
	ExcludeDomains []string `json:"exclude_domains"`
}

type WebFetchToolArguments struct {
	URL      string `json:"url"`
	Query    string `json:"query"`
	MaxBytes int    `json:"max_bytes"`
	Format   string `json:"format"`
}

type WebSearchProvider interface {
	Search(ctx context.Context, args WebSearchToolArguments) (WebSearchResponse, error)
}

type WebSearchResponse struct {
	Answer  string
	Results []WebSearchResult
}

type WebSearchResult struct {
	Title   string
	URL     string
	Snippet string
	Score   float64
}

func webSearchToolDefinition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "WebSearch",
		Description: "Search the web for current information. Returns compact result titles, URLs, snippets, and optional answer text. Use WebFetch to read a selected page.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Search query",
				},
				"max_results": map[string]any{
					"type":        "integer",
					"description": "Maximum results to return (default: 5, max: 20)",
				},
				"search_depth": map[string]any{
					"type":        "string",
					"description": "Search depth: basic or advanced (default: basic)",
				},
				"topic": map[string]any{
					"type":        "string",
					"description": "Search topic, such as general or news",
				},
				"time_range": map[string]any{
					"type":        "string",
					"description": "Optional recency filter such as day, week, month, or year",
				},
				"include_domains": map[string]any{
					"type":        "array",
					"description": "Domains to include",
					"items":       map[string]any{"type": "string"},
				},
				"exclude_domains": map[string]any{
					"type":        "array",
					"description": "Domains to exclude",
					"items":       map[string]any{"type": "string"},
				},
			},
			"required": []string{"query"},
		},
	}
}

func webFetchToolDefinition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "WebFetch",
		Description: "Fetch and extract readable content from a web URL. Uses Tavily Extract when configured and falls back to direct HTTP for text/HTML pages.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "HTTP or HTTPS URL to fetch",
				},
				"query": map[string]any{
					"type":        "string",
					"description": "Optional extraction hint or question",
				},
				"max_bytes": map[string]any{
					"type":        "integer",
					"description": "Maximum bytes to return (default: 20000, max: 50000)",
				},
				"format": map[string]any{
					"type":        "string",
					"description": "Preferred extracted content format: markdown or text (default: markdown)",
				},
			},
			"required": []string{"url"},
		},
	}
}

func (r *Registry) handleWebSearchToolCall(ctx context.Context, searchTool llm.ToolCall) (llm.Message, error) {
	var args WebSearchToolArguments
	if err := parseToolArgs(searchTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("invalid arguments: %w", err)
	}
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		return llm.Message{}, withUnexpectedArgs(searchTool, &args, fmt.Errorf("query is required"))
	}

	resp, source, notice, err := r.searchWeb(ctx, args)
	if err != nil {
		return llm.Message{}, err
	}
	output := formatWebSearchOutput(args.Query, clampWebSearchResults(args.MaxResults), source, resp) + notice
	return llm.Message{Role: llm.RoleTool, Content: output, ToolCallID: searchTool.ID}, nil
}

// SearchWeb returns structured results through the same provider chain and budget as WebSearch.
func (r *Registry) SearchWeb(ctx context.Context, args WebSearchToolArguments) (WebSearchResponse, error) {
	if !r.IsToolEnabled("WebSearch") {
		return WebSearchResponse{}, fmt.Errorf("WebSearch tool is disabled or not configured")
	}
	resp, _, _, err := r.searchWeb(ctx, args)
	return resp, err
}

func (r *Registry) searchWeb(ctx context.Context, args WebSearchToolArguments) (WebSearchResponse, string, string, error) {
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		return WebSearchResponse{}, "", "", fmt.Errorf("query is required")
	}
	args.MaxResults = clampWebSearchResults(args.MaxResults)
	providers := r.webSearchProviders()
	if len(providers) == 0 {
		return WebSearchResponse{}, "", "", fmt.Errorf("web search provider is not configured")
	}
	notice, err := takeWebSearch(ctx)
	if err != nil {
		return WebSearchResponse{}, "", "", err
	}
	// Try providers in preference order so a quota, rate-limit, or outage
	// error from one (e.g. Brave's 402 USAGE_LIMIT_EXCEEDED) falls through
	// to the next configured provider.
	var failures []string
	for _, p := range providers {
		resp, err := p.provider.Search(ctx, args)
		if err == nil {
			resp.Results = resp.Results[:min(len(resp.Results), args.MaxResults)]
			return resp, p.name, notice, nil
		}
		if ctx.Err() != nil {
			return WebSearchResponse{}, "", "", ctx.Err()
		}
		failures = append(failures, fmt.Sprintf("%s: %v", p.name, err))
	}
	if len(failures) == 1 {
		return WebSearchResponse{}, "", "", fmt.Errorf("web search failed: %s%s", failures[0], notice)
	}
	return WebSearchResponse{}, "", "", fmt.Errorf("all web search providers failed: %s%s", strings.Join(failures, "; "), notice)
}

func (r *Registry) handleWebFetchToolCall(ctx context.Context, fetchTool llm.ToolCall) (llm.Message, error) {
	var args WebFetchToolArguments
	if err := parseToolArgs(fetchTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("invalid arguments: %w", err)
	}
	args.URL = strings.TrimSpace(args.URL)
	if args.URL == "" {
		return llm.Message{}, withUnexpectedArgs(fetchTool, &args, fmt.Errorf("url is required"))
	}
	content, source, truncated, err := r.fetchWeb(ctx, args)
	if err != nil {
		return llm.Message{}, err
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "[WebFetch: %s, source=%s]\n", args.URL, source)
	b.WriteString(content)
	if truncated {
		_, _ = fmt.Fprintf(&b, "\n[Output truncated at %d bytes]", clampWebFetchBytes(args.MaxBytes))
	}
	return llm.Message{Role: llm.RoleTool, Content: b.String(), ToolCallID: fetchTool.ID}, nil
}

// FetchWeb returns page text through the WebFetch provider chain.
func (r *Registry) FetchWeb(ctx context.Context, args WebFetchToolArguments) (string, error) {
	if !r.IsToolEnabled("WebFetch") {
		return "", fmt.Errorf("WebFetch tool is disabled")
	}
	// Search results are untrusted, even when passed to a hosted extractor.
	args.URL = strings.TrimSpace(args.URL)
	if _, err := parsePublicWebURL(args.URL); err != nil {
		return "", err
	}
	content, _, _, err := r.fetchWeb(ctx, args)
	return content, err
}

func (r *Registry) fetchWeb(ctx context.Context, args WebFetchToolArguments) (string, string, bool, error) {
	maxBytes := clampWebFetchBytes(args.MaxBytes)
	format := args.Format
	if format == "" {
		format = "markdown"
	}

	var content, source string
	var err error
	if strings.TrimSpace(r.TavilyAPIKey) != "" {
		content, source, err = r.fetchViaTavilyExtract(ctx, args.URL, args.Query, format)
	}
	if err != nil || strings.TrimSpace(content) == "" {
		if ctx.Err() != nil {
			return "", "", false, ctx.Err()
		}
	}
	if strings.TrimSpace(content) == "" {
		fallbackContent, fallbackErr := r.fetchDirectHTTP(ctx, args.URL, maxBytes)
		if fallbackErr != nil {
			if err != nil {
				return "", "", false, fmt.Errorf("tavily extract failed: %v; http fallback failed: %w", err, fallbackErr)
			}
			return "", "", false, fallbackErr
		}
		content = fallbackContent
		source = "direct-http"
	}

	content, truncated := truncateWebContent(content, maxBytes)
	return content, source, truncated, nil
}

type namedWebSearchProvider struct {
	name     string
	provider WebSearchProvider
}

// webSearchProviders returns every configured search provider in preference
// order: Brave first, then Tavily.
func (r *Registry) webSearchProviders() []namedWebSearchProvider {
	if r == nil {
		return nil
	}
	var providers []namedWebSearchProvider
	if strings.TrimSpace(r.BraveSearchAPIKey) != "" {
		providers = append(providers, namedWebSearchProvider{"brave", braveSearchProvider{apiKey: r.BraveSearchAPIKey, client: r.httpClient()}})
	}
	if strings.TrimSpace(r.TavilyAPIKey) != "" {
		providers = append(providers, namedWebSearchProvider{"tavily", tavilySearchProvider{apiKey: r.TavilyAPIKey, client: r.httpClient()}})
	}
	return providers
}

func clampWebSearchResults(n int) int {
	if n <= 0 {
		return DefaultWebSearchResults
	}
	if n > MaxWebSearchResults {
		return MaxWebSearchResults
	}
	return n
}

func clampWebFetchBytes(n int) int {
	if n <= 0 {
		return DefaultWebFetchBytes
	}
	if n > MaxToolOutputBytes {
		return MaxToolOutputBytes
	}
	return n
}

func formatWebSearchOutput(query string, maxResults int, source string, resp WebSearchResponse) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "[WebSearch: %s, max_results=%d, source=%s]\n", query, maxResults, source)
	if strings.TrimSpace(resp.Answer) != "" {
		_, _ = fmt.Fprintf(&b, "Answer: %s\n\n", strings.TrimSpace(resp.Answer))
	}
	if len(resp.Results) == 0 {
		b.WriteString("No results found.")
		return b.String()
	}
	for i, result := range resp.Results {
		_, _ = fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(result.Title))
		_, _ = fmt.Fprintf(&b, "   URL: %s\n", strings.TrimSpace(result.URL))
		if result.Score > 0 {
			_, _ = fmt.Fprintf(&b, "   Score: %.3f\n", result.Score)
		}
		if snippet := strings.TrimSpace(result.Snippet); snippet != "" {
			_, _ = fmt.Fprintf(&b, "   Snippet: %s\n", TruncateLine(snippet, MaxGrepLineChars))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func truncateWebContent(content string, maxBytes int) (string, bool) {
	if len(content) <= maxBytes {
		return content, false
	}
	cutoff := maxBytes
	for cutoff > 0 && content[cutoff-1] != '\n' && content[cutoff-1] != ' ' {
		cutoff--
	}
	if cutoff == 0 {
		cutoff = maxBytes
	}
	return strings.TrimSpace(content[:cutoff]), true
}
