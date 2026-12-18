package app

import (
	"context"
	"time"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/lib/llm"
)

const (
	modelContextProbeTimeout = 500 * time.Millisecond
	fallbackContextWindow    = 200000
)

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
	// back, such as a failed probe or an unreadable cache.
	logf func(string, ...any)
}

// discoverContext resolves the context window of a local model ref that has
// no configured window: from the model cache while fresh, otherwise by
// probing the server. It then re-derives the default token budgets.
func (s *runtimeSettings) discoverContext(ctx context.Context, cfg config.Config, ref string, discovery modelContextDiscovery) {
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
	now := time.Now()
	window, fresh := s.cachedContextWindow(discovery.cachePath, now)
	if !fresh {
		var windows map[string]int
		window, windows = s.probeContextWindow(ctx)
		if ctx.Err() == nil {
			s.cacheContextWindows(discovery.cachePath, windows, window, now)
		}
	}
	s.applyContextWindow(window)
}

// logContext reports a discovery problem at debug level, so a "(fallback)"
// window can be explained with -vv.
func (s runtimeSettings) logContext(format string, args ...any) {
	if s.contextLogf != nil {
		s.contextLogf(format, args...)
	}
}

// cachedContextWindow returns the cached window for the model and whether
// the cache entry is still fresh.
func (s runtimeSettings) cachedContextWindow(cachePath string, now time.Time) (int, bool) {
	if cachePath == "" {
		return 0, false
	}
	cache, err := config.LoadModelCache(cachePath)
	if err != nil {
		s.logContext("Context window discovery: ignoring model cache: %v", err)
	}
	return cache.ModelContext(s.BaseURL, s.Model, now)
}

// probeContextWindow asks the server for its models' context windows. It
// returns the model's window (zero if unreported) and every window seen.
func (s runtimeSettings) probeContextWindow(ctx context.Context) (int, map[string]int) {
	probeCtx, cancel := context.WithTimeout(ctx, modelContextProbeTimeout)
	defer cancel()
	_, windows, err := llm.DiscoverOpenAIModels(probeCtx, s.APIKey, s.BaseURL, llm.OpenAIProviderOptions{})
	if err != nil {
		s.logContext("Context window discovery: probing %s failed: %v", s.BaseURL, err)
	} else if windows[s.Model] <= 0 {
		s.logContext("Context window discovery: %s reported no context window for %s", s.BaseURL, s.Model)
	}
	return windows[s.Model], windows
}

// cacheContextWindows records the probed windows, including a zero for the
// model itself so an unreported window is not probed again until it expires.
func (s runtimeSettings) cacheContextWindows(cachePath string, windows map[string]int, window int, now time.Time) {
	if cachePath == "" {
		return
	}
	err := config.UpdateModelCache(cachePath, func(cache *config.ModelCache) {
		windows[s.Model] = window
		for model, size := range windows {
			cache.SetModelContext(s.BaseURL, model, size, now)
		}
	})
	if err != nil {
		s.logContext("Context window discovery: caching probed windows failed: %v", err)
	}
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
