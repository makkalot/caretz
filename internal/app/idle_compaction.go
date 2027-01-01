package app

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/config"
)

func idleCompactionOverrides(flags baseFlagValues, getenv func(string) string) (config.IdleCompactionSettings, error) {
	var settings config.IdleCompactionSettings
	if flags.Changed["no-idle-compaction"] || flags.NoIdleCompaction {
		enabled := !flags.NoIdleCompaction
		settings.IdleCompaction = &enabled
	} else if value := getenv("CARETZ_IDLE_COMPACTION"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return settings, fmt.Errorf("CARETZ_IDLE_COMPACTION must be a boolean")
		}
		settings.IdleCompaction = &enabled
	}
	if flags.Changed["idle-compaction-after"] {
		settings.IdleCompactionAfter = &flags.IdleCompactionAfter
	} else if value := getenv("CARETZ_IDLE_COMPACTION_AFTER"); value != "" {
		settings.IdleCompactionAfter = &value
	}
	if flags.Changed["idle-compaction-min-tokens"] {
		settings.IdleCompactionMinTokens = &flags.IdleCompactionMinTokens
	} else if value := getenv("CARETZ_IDLE_COMPACTION_MIN_TOKENS"); value != "" {
		tokens, err := strconv.Atoi(value)
		if err != nil {
			return settings, fmt.Errorf("CARETZ_IDLE_COMPACTION_MIN_TOKENS must be a positive integer")
		}
		settings.IdleCompactionMinTokens = &tokens
	}
	return settings, settings.Validate()
}

func idleCompactionPolicy(cfg config.Config, settings runtimeSettings, overrides config.IdleCompactionSettings, warn func(string)) agent.IdleCompactionPolicy {
	options := cfg.IdleSettingsFor(settings.ActiveModelRef).With(overrides)
	if options.IdleCompaction != nil && !*options.IdleCompaction {
		return agent.IdleCompactionPolicy{}
	}
	endpoint, _ := url.Parse(strings.TrimSpace(settings.BaseURL))
	host := ""
	if endpoint != nil {
		host = strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
	}
	direct := host == "api.openai.com"
	anthropic := strings.Contains(strings.ToLower(settings.Model), "claude-") || strings.HasPrefix(strings.ToLower(settings.Model), "anthropic/") ||
		host == "api.anthropic.com"
	policy := agent.IdleCompactionPolicy{After: 30 * time.Minute, MinTokens: 100000, DisableTools: direct}
	switch {
	case anthropic:
		if requestTTL(settings.Params["cache_control"]) != time.Hour {
			return agent.IdleCompactionPolicy{}
		}
		policy.TTL = time.Hour
	case cfg.IsLocalModel(settings.ActiveModelRef, settings.BaseURL):
		// Local caches have no time-based expiry.
	default:
		policy.TTL = requestTTL(settings.Params["prompt_cache_options"])
		if policy.TTL == 0 {
			policy.TTL = requestTTL(settings.Params["cache_control"])
		}
		if policy.TTL == 0 && direct && openAIHasDefaultTTL(settings.Model) {
			policy.TTL = 30 * time.Minute
		}
	}
	if policy.TTL > 0 {
		policy.After = policy.TTL * 9 / 10
	}
	if options.IdleCompactionAfter != nil {
		policy.After, _ = time.ParseDuration(*options.IdleCompactionAfter)
		if policy.TTL > 0 && policy.After >= policy.TTL && warn != nil {
			warn("idleCompactionAfter is at or beyond the provider cache expiry. Idle compaction will skip expired requests.")
		}
	}
	if options.IdleCompactionMinTokens != nil {
		policy.MinTokens = *options.IdleCompactionMinTokens
	}
	return policy
}

func requestTTL(raw json.RawMessage) time.Duration {
	var options struct {
		TTL string `json:"ttl"`
	}
	if json.Unmarshal(raw, &options) != nil {
		return 0
	}
	ttl, _ := time.ParseDuration(options.TTL)
	return max(0, ttl)
}

func openAIHasDefaultTTL(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if !strings.HasPrefix(model, "gpt-") {
		return false
	}
	version, _, _ := strings.Cut(strings.TrimPrefix(model, "gpt-"), "-")
	majorText, minorText, _ := strings.Cut(version, ".")
	minorText, _, _ = strings.Cut(minorText, ".")
	major, _ := strconv.Atoi(majorText)
	minor, _ := strconv.Atoi(minorText)
	return major > 5 || (major == 5 && minor >= 6)
}
