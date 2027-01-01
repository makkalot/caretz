package config

import (
	"fmt"
	"strings"
	"time"
)

type IdleCompactionSettings struct {
	IdleCompaction          *bool   `json:"idleCompaction,omitempty"`
	IdleCompactionAfter     *string `json:"idleCompactionAfter,omitempty"`
	IdleCompactionMinTokens *int    `json:"idleCompactionMinTokens,omitempty"`
}

func (s IdleCompactionSettings) With(override IdleCompactionSettings) IdleCompactionSettings {
	if override.IdleCompaction != nil {
		s.IdleCompaction = override.IdleCompaction
	}
	if override.IdleCompactionAfter != nil {
		s.IdleCompactionAfter = override.IdleCompactionAfter
	}
	if override.IdleCompactionMinTokens != nil {
		s.IdleCompactionMinTokens = override.IdleCompactionMinTokens
	}
	return s
}

func (s IdleCompactionSettings) Validate() error {
	if s.IdleCompactionAfter != nil {
		if duration, err := time.ParseDuration(*s.IdleCompactionAfter); err != nil || duration <= 0 {
			return fmt.Errorf("idleCompactionAfter must be a positive duration")
		}
	}
	if s.IdleCompactionMinTokens != nil && *s.IdleCompactionMinTokens <= 0 {
		return fmt.Errorf("idleCompactionMinTokens must be positive")
	}
	return nil
}

func (c Config) IdleSettingsFor(ref string) IdleCompactionSettings {
	provider, model, _ := strings.Cut(ref, "/")
	_, entry, found, err := findProviderModel(c.Provider[provider], model)
	if !found || err != nil {
		return c.IdleCompactionSettings
	}
	return c.IdleCompactionSettings.With(entry.Limit.IdleCompactionSettings)
}
