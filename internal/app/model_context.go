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

type modelContextDiscovery struct {
	cachePath string
	disabled  bool
}

func (s *runtimeSettings) discoverContext(ctx context.Context, cfg config.Config, discovery modelContextDiscovery) {
	s.contextCachePath = ""
	if discovery.disabled || !cfg.IsLocalModel(s.ActiveModelRef, s.BaseURL) {
		return
	}
	cachePath := discovery.cachePath
	s.contextCachePath = cachePath
	if s.contextSource != "fallback" && s.contextSource != "server" {
		return
	}
	// A restored ad hoc session may have changed the model ID. Resolve the
	// window against the final endpoint and model, including on a cache miss.
	s.ContextWindow = fallbackContextWindow
	s.contextSource = "fallback"
	now := time.Now()
	var cache config.ModelCache
	if cachePath != "" {
		cache, _ = config.LoadModelCache(cachePath)
	}
	window, fresh := cache.ModelContext(s.BaseURL, s.Model, now)
	if !fresh {
		if ctx == nil {
			ctx = context.Background()
		}
		probeCtx, cancel := context.WithTimeout(ctx, modelContextProbeTimeout)
		_, windows, _ := llm.DiscoverOpenAIModels(probeCtx, s.APIKey, s.BaseURL)
		cancel()
		window = windows[s.Model]
		if cachePath != "" && ctx.Err() == nil {
			_ = config.UpdateModelCache(cachePath, func(cache *config.ModelCache) {
				windows[s.Model] = window
				for model, size := range windows {
					cache.SetModelContext(s.BaseURL, model, size, now)
				}
			})
		}
	}
	if window > 0 {
		s.ContextWindow = window
		s.contextSource = "server"
	}
	s.deriveContextBudgets()
}

func (s runtimeSettings) contextOverflowHandler() func(int) {
	if s.contextCachePath == "" {
		return nil
	}
	return func(window int) {
		now := time.Now()
		_ = config.UpdateModelCache(s.contextCachePath, func(cache *config.ModelCache) {
			if window > 0 {
				cache.SetModelContext(s.BaseURL, s.Model, window, now)
			} else {
				cache.ForgetModelContext(s.BaseURL, s.Model, now)
			}
		})
	}
}
