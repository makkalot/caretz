package app

import (
	"time"

	"github.com/makkalot/caretz/internal/config"
)

const fallbackContextWindow = 200000

// contextSource names where a session's context window came from. It is
// shown next to the window in model summaries and /models.
type contextSource string

const (
	// contextSourceConfig is a window set by limit.context, a flag, or the
	// environment. Discovery never replaces it.
	contextSourceConfig contextSource = "config"
	// contextSourceServer is a window reported by a local server's metadata.
	contextSourceServer contextSource = "server"
	// contextSourceFallback is the default used when nothing reported one.
	contextSourceFallback contextSource = "fallback"
)

type modelContextDiscovery struct {
	cachePath string
	disabled  bool
	// logf, when set, receives debug messages explaining why discovery fell
	// back, such as an unreadable cache.
	logf func(string, ...any)
}

// loadContextWindow resolves the cached window for a local model and re-derives
// its default token budgets.
func (s *runtimeSettings) loadContextWindow(cfg config.Config, ref string, discovery modelContextDiscovery) {
	s.contextCachePath = ""
	s.contextLogf = discovery.logf
	if discovery.disabled || !cfg.IsLocalModel(ref, s.BaseURL) {
		return
	}
	s.contextCachePath = discovery.cachePath
	if s.contextSource != contextSourceFallback && s.contextSource != contextSourceServer {
		return
	}
	// A restored ad hoc session may have changed the model ID. Resolve the
	// window against the final endpoint and model, including on a cache miss.
	s.applyContextWindow(s.cachedContextWindow(discovery.cachePath))
}

// logContext reports a discovery problem at debug level, so a "(fallback)"
// window can be explained with -vv.
func (s runtimeSettings) logContext(format string, args ...any) {
	if s.contextLogf != nil {
		s.contextLogf(format, args...)
	}
}

func (s runtimeSettings) cachedContextWindow(cachePath string) int {
	if cachePath == "" {
		return 0
	}
	cache, err := config.LoadModelCache(cachePath)
	if err != nil {
		s.logContext("Context window discovery: ignoring model cache: %v", err)
	}
	return cache.ModelContext(s.BaseURL, s.Model)
}

// applyContextWindow sets a server-reported window, or the fallback when the
// server reported none, and re-derives the default budgets from it.
func (s *runtimeSettings) applyContextWindow(window int) {
	s.ContextWindow = fallbackContextWindow
	s.contextSource = contextSourceFallback
	if window > 0 {
		s.ContextWindow = window
		s.contextSource = contextSourceServer
	}
	s.deriveContextBudgets()
}

func (s runtimeSettings) contextOverflowHandler() func(int) {
	if s.contextCachePath == "" {
		return nil
	}
	return func(window int) {
		now := time.Now()
		err := config.UpdateModelCache(s.contextCachePath, func(cache *config.ModelCache) {
			if window > 0 {
				cache.SetModelContext(s.BaseURL, s.Model, window, now)
			} else {
				cache.ForgetModelContext(s.BaseURL, s.Model, now)
			}
		})
		if err != nil {
			s.logContext("Context window discovery: recording the overflow limit failed: %v", err)
		}
	}
}
