//go:build e2e

package tools

import "os"

// The e2e harness builds caretz with -tags e2e and sets these variables so
// the web tools can talk to local fake providers.
// Release builds don't compile this file.
func init() {
	if u := os.Getenv("CARETZ_E2E_BRAVE_SEARCH_URL"); u != "" {
		braveSearchEndpoint = u
	}
	if u := os.Getenv("CARETZ_E2E_TAVILY_SEARCH_URL"); u != "" {
		tavilySearchEndpoint = u
	}
	if u := os.Getenv("CARETZ_E2E_TAVILY_EXTRACT_URL"); u != "" {
		tavilyExtractEndpoint = u
	}
}
