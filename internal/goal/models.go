package goal

import "strings"

// RoleModel picks the model one role runs on. Empty means the session's
// current model.
type RoleModel struct {
	Model     string `json:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
}

func (r RoleModel) Label() string {
	if r.Model == "" {
		return "session model"
	}
	if r.Reasoning != "" {
		return r.Model + " (" + r.Reasoning + ")"
	}
	return r.Model
}

// Models assigns a model to each role, so planning and verification can use
// a strong model while workers use a cheaper or local one, or the reverse.
// Verifier covers the reviewer, prover and judge; Reviewer, Prover and Judge
// override it for one of them.
type Models struct {
	Planner  RoleModel `json:"planner,omitempty"`
	Worker   RoleModel `json:"worker,omitempty"`
	Verifier RoleModel `json:"verifier,omitempty"`
	Reviewer RoleModel `json:"reviewer,omitempty"`
	Prover   RoleModel `json:"prover,omitempty"`
	Judge    RoleModel `json:"judge,omitempty"`
}

// pickRole returns base with what override sets: a model replaces both
// fields, a reasoning value alone keeps base's model.
func pickRole(base, override RoleModel) RoleModel {
	if override.Model != "" {
		base.Model, base.Reasoning = override.Model, override.Reasoning
	} else if override.Reasoning != "" {
		base.Reasoning = override.Reasoning
	}
	return base
}

// Override returns m with every role o sets replaced.
func (m Models) Override(o Models) Models {
	return Models{
		Planner: pickRole(m.Planner, o.Planner), Worker: pickRole(m.Worker, o.Worker), Verifier: pickRole(m.Verifier, o.Verifier),
		Reviewer: pickRole(m.Reviewer, o.Reviewer), Prover: pickRole(m.Prover, o.Prover), Judge: pickRole(m.Judge, o.Judge),
	}
}

// ReviewerModel, ProverModel and JudgeModel are the models those roles run
// on: the verifier's, with what the role's own setting overrides.
func (m Models) ReviewerModel() RoleModel { return pickRole(m.Verifier, m.Reviewer) }
func (m Models) ProverModel() RoleModel   { return pickRole(m.Verifier, m.Prover) }
func (m Models) JudgeModel() RoleModel    { return pickRole(m.Verifier, m.Judge) }

func (m Models) Empty() bool { return m == Models{} }

// verifierRoles are the roles grouped under the verifier, each with its own
// setting and the model it resolves to.
func (m Models) verifierRoles() []struct {
	name     string
	own, use RoleModel
} {
	return []struct {
		name     string
		own, use RoleModel
	}{
		{"reviewer", m.Reviewer, m.ReviewerModel()},
		{"prover", m.Prover, m.ProverModel()},
		{"judge", m.Judge, m.JudgeModel()},
	}
}

// Line renders the assignment, e.g. "planner opus (high) · worker qwen".
// A reviewer, prover or judge appears only when it overrides the verifier.
func (m Models) Line() string {
	parts := []string{"planner " + m.Planner.Label(), "worker " + m.Worker.Label(), "verifier " + m.Verifier.Label()}
	for _, role := range m.verifierRoles() {
		if role.own != (RoleModel{}) {
			parts = append(parts, role.name+" "+role.use.Label())
		}
	}
	return strings.Join(parts, " · ")
}

// Roles lists each role with the model it runs on, for validation. A
// reviewer, prover or judge is listed only when it overrides the verifier.
func (m Models) Roles() map[string]RoleModel {
	roles := map[string]RoleModel{"planner": m.Planner, "worker": m.Worker, "verifier": m.Verifier}
	for _, role := range m.verifierRoles() {
		if role.own != (RoleModel{}) {
			roles[role.name] = role.use
		}
	}
	return roles
}
