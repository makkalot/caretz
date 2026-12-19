package tools

// Provider endpoints the web tools call. Release builds always use the real
// provider URLs; only the e2e build (web_endpoints_e2e.go) repoints them at
// local fakes, so no setting can send a search API key to another host.
var (
	braveSearchEndpoint   = braveSearchURL
	tavilySearchEndpoint  = tavilySearchURL
	tavilyExtractEndpoint = tavilyExtractURL
)
