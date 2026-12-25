package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// A workspace config comes with the repository, so anyone can write it. It
// applies whole once the user trusts what it says, and not at all until then,
// with two exceptions. Caretz itself saves activeModel there, and it can only
// name a model the user configured. Deny and ask rules only restrict caretz.
// LoadProfileWithTrust returns the config without the project's settings and
// lists them in ProjectSettings and ProjectPolicies; ApplyTrust decides.

// ApplyTrust returns the config to use once it is known whether the user
// trusts the workspace config's settings.
func (c Config) ApplyTrust(trusted bool) (Config, error) {
	if c.withProject == nil {
		return c, nil
	}
	if trusted {
		return *c.withProject, nil
	}
	return c, c.withoutProjectErr
}

// withholdProject returns c, which includes the workspace config project,
// without the settings that need trust. resolve builds a config from the
// user's own layers and the workspace config it is given.
func (c Config) withholdProject(home, project Config, homePath, projectPath string, resolve func(Config) Config) Config {
	// Always rebuild from the user's own layers: c has the project merged in,
	// and a merge can change what no listed setting shows.
	settings := projectSettings(project)
	names := slices.Sorted(maps.Keys(project.Profiles))
	policies := policySources(project, projectPath, false, names)
	own := resolve(Config{ActiveModel: project.ActiveModel})
	own.ProjectSettings, own.ProjectPolicies = settings, policies
	// The project's sources stay in for their deny and ask rules, also those of
	// the profile the project picks. Hooks and allow rules in them wait for
	// trust in hooks.Build.
	applied := profileNames(own.Profile)
	for _, name := range profileNames(c.Profile) {
		if !slices.Contains(applied, name) {
			applied = append(applied, name)
		}
	}
	own.PolicySources = append(policySources(home, homePath, true, profileNames(own.Profile)), policySources(project, projectPath, false, applied)...)
	own.withProject = &c
	if err := validate(own); err != nil {
		own.withoutProjectErr = fmt.Errorf("%w; %s isn't trusted, so what it defines doesn't apply (run caretz once with --trust-workspace to trust it)", err, projectPath)
	}
	return own
}

// projectSettings lists what a workspace config sets, as "name: value", apart
// from activeModel and the hooks and permissions, which are policy sources. It
// reads the decoded config, so nothing that applies can be missing.
func projectSettings(project Config) []string {
	settings := describeSettings("profile", reflect.ValueOf(project.Profile))
	for _, name := range slices.Sorted(maps.Keys(project.Profiles)) {
		profile := project.Profiles[name]
		profile.Hooks, profile.Permissions, profile.DisableAllHooks = nil, nil, nil
		settings = append(settings, describeSettings("profiles."+name, reflect.ValueOf(profile))...)
	}
	return settings
}

// describeSettings lists the fields set in v, one line each. An explicit false,
// empty list or empty block is set; a missing one isn't. An empty block counts
// because it replaces the user's own block when the configs merge.
func describeSettings(name string, v reflect.Value) []string {
	if v.IsZero() {
		return nil
	}
	if v.Kind() == reflect.Pointer && v.Elem().Kind() == reflect.Struct {
		if settings := describeSettings(name, v.Elem()); len(settings) > 0 {
			return settings
		}
		return []string{name + ": {}"}
	}
	if duration, ok := v.Interface().(Duration); ok {
		return []string{name + ": " + duration.String()}
	}
	if v.Kind() != reflect.Struct {
		data, err := json.Marshal(v.Interface())
		if err != nil {
			data = fmt.Appendf(nil, "%v", v.Interface())
		}
		return []string{name + ": " + string(data)}
	}
	var settings []string
	for i := range v.NumField() {
		field := v.Type().Field(i)
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || key == "-" {
			continue
		}
		if key == "" {
			key = field.Name
		}
		settings = append(settings, describeSettings(name+"."+key, v.Field(i))...)
	}
	return settings
}

// policySources lists the hooks and permissions blocks that cfg, read from
// path, has in the profiles names.
func policySources(cfg Config, path string, trusted bool, names []string) []PolicySource {
	var sources []PolicySource
	for _, name := range names {
		profile, ok := cfg.Profiles[name]
		if !ok || (profile.Hooks == nil && profile.Permissions == nil && profile.DisableAllHooks == nil) {
			continue
		}
		sources = append(sources, PolicySource{
			Path: path, Profile: name, Trusted: trusted,
			Hooks: profile.Hooks, Permissions: profile.Permissions, DisableAllHooks: profile.DisableAllHooks,
		})
	}
	return sources
}

// profileNames are the profiles whose settings apply when selected is chosen,
// in merge order.
func profileNames(selected string) []string {
	if selected == "general" {
		return []string{"general"}
	}
	return []string{"general", selected}
}

// layeredProfile merges the built-in profile with the ones each layer defines,
// later layers over earlier ones.
func layeredProfile(selected string, layers ...Config) Profile {
	profile := builtinGeneralProfile()
	if selected != "general" {
		profile = mergeProfile(profile, builtinProfile(selected))
	}
	for _, layer := range layers {
		for _, name := range profileNames(selected) {
			profile = mergeProfile(profile, layer.Profiles[name])
		}
	}
	return profile
}

// checkSpelling refuses a key that differs from one of names only in upper and
// lower case. JSON decoding takes it for that name, so it would get past the
// checks on what a workspace config may set.
func checkSpelling(path, where string, raw map[string]json.RawMessage, names ...string) error {
	for key := range raw {
		for _, name := range names {
			if key != name && strings.EqualFold(key, name) {
				return fmt.Errorf("config %s: write %s%s instead of %s%s", path, where, name, where, key)
			}
		}
	}
	return nil
}
