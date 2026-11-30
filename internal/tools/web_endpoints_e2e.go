//go:build e2e

package tools

import "os"

// The e2e harness builds caretz with -tags e2e and sets these variables so
// WebSearch talks to a local fake provider instead of the real network.
// Release builds don't compile this file.
func init() {
	if u := os.Getenv("CARETZ_E2E_BRAVE_SEARCH_URL"); u != "" {
		braveSearchEndpoint = u
	}
	if u := os.Getenv("CARETZ_E2E_TAVILY_SEARCH_URL"); u != "" {
		tavilySearchEndpoint = u
	}
}
