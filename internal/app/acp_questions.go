package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

// An ACP client answers AskUser questions with caretz/resolve_permission and
// follows them through caretz/permission_requested and
// caretz/permission_resolved updates, the pendingPermissions of a session
// setup result, and the AskUser tool call's _meta. The protocol calls a
// question one kind of permission request; it is the only kind ACP raises.

// acpPermissionKindQuestion is the wire kind of an AskUser request.
const acpPermissionKindQuestion = "question"

// acpErrPermissionNotPending is the JSON-RPC code for resolving a request
// that is unknown or already resolved.
const acpErrPermissionNotPending = -32010

// acpCaretzMeta is the caretz part of a request's _meta.
type acpCaretzMeta struct {
	Caretz struct {
		// PermissionKinds are the request kinds the client can show.
		PermissionKinds []string `json:"permissionKinds"`
	} `json:"caretz"`
}

type acpWireQuestion struct {
	Header      string          `json:"header"`
	Question    string          `json:"question"`
	MultiSelect bool            `json:"multiSelect"`
	Options     []acpWireOption `json:"options"`
}

type acpWireOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type acpWireAnswer struct {
	Selected []string `json:"selected"`
	Other    string   `json:"other,omitempty"`
}

// acpPendingQuestion is a question waiting for an answer.
type acpPendingQuestion struct {
	request     eventing.PermissionRequest
	questions   []eventing.Question
	turnID      string
	requestedAt time.Time
}

// acpAskedQuestion is a finished question, kept until the AskUser tool
// result that reports it.
type acpAskedQuestion struct {
	requestID string
	outcome   string
	questions []eventing.Question
	answers   []eventing.QuestionAnswer
}

type acpResolvePermissionParams struct {
	SessionID string           `json:"sessionId"`
	RequestID string           `json:"requestId"`
	Decision  string           `json:"decision"`
	Answers   *[]acpWireAnswer `json:"answers"`
}

// permissionKinds are the request kinds this server raises, for initialize.
// A peer bot's server raises them too: a user prompting the bot can answer,
// and turns a peer message or schedule starts never ask (see
// questionsOffered).
func (s *acpServer) permissionKinds() []string {
	if s.disableAskUser {
		return []string{}
	}
	return []string{acpPermissionKindQuestion}
}

// questionsOffered reports whether a prompt's turn may ask AskUser
// questions: the server allows them and the prompt declared it shows them.
// Only session/prompt turns can ask; nobody waits on any other turn.
func (s *acpServer) questionsOffered(meta acpCaretzMeta) bool {
	return slices.Contains(s.permissionKinds(), acpPermissionKindQuestion) &&
		slices.Contains(meta.Caretz.PermissionKinds, acpPermissionKindQuestion)
}

// registerQuestionEvents announces the session's AskUser questions as they
// are asked and resolved.
func (s *acpServer) registerQuestionEvents(session *acpSession) error {
	if err := session.session.OnAuditEvent(eventing.PermissionRequested, func(e *types.Event) error {
		request, err := eventing.DecodePermissionRequest(e)
		if err != nil || request.Capability != eventing.PermissionCapabilityQuestion {
			return nil
		}
		questions, err := eventing.DecodeQuestions(request)
		if err != nil {
			return nil
		}
		pending := &acpPendingQuestion{request: request, questions: questions, requestedAt: e.OccurredOn}
		session.mu.Lock()
		if session.turn != nil {
			pending.turnID = session.turn.id
		}
		if session.pendingQuestions == nil {
			session.pendingQuestions = map[string]*acpPendingQuestion{}
		}
		session.pendingQuestions[request.RequestID] = pending
		session.mu.Unlock()
		update := pending.fields()
		update["sessionUpdate"] = "caretz/permission_requested"
		s.notify("session/update", map[string]any{"sessionId": session.id, "update": update})
		return nil
	}); err != nil {
		return err
	}
	return session.session.OnAuditEvent(eventing.PermissionResolved, func(e *types.Event) error {
		resolution, err := eventing.DecodePermissionResolution(e)
		if err != nil {
			return nil
		}
		session.mu.Lock()
		pending := session.pendingQuestions[resolution.RequestID]
		delete(session.pendingQuestions, resolution.RequestID)
		session.mu.Unlock()
		if pending == nil {
			return nil
		}
		asked := newACPAskedQuestion(pending.request.RequestID, pending.questions, resolution)
		session.mu.Lock()
		if session.askedQuestions == nil {
			session.askedQuestions = map[string]acpAskedQuestion{}
		}
		session.askedQuestions[pending.request.ToolCallID] = asked
		session.mu.Unlock()
		update := map[string]any{
			"sessionUpdate": "caretz/permission_resolved",
			"requestId":     pending.request.RequestID,
			"kind":          acpPermissionKindQuestion,
			"toolCallId":    pending.request.ToolCallID,
			"outcome":       asked.outcome,
		}
		if asked.outcome == "answered" && asked.answers != nil {
			update["answers"] = acpWireAnswers(asked.answers)
		}
		s.notify("session/update", map[string]any{"sessionId": session.id, "update": update})
		return nil
	})
}

// fields are a pending question's wire fields, shared by
// caretz/permission_requested and pendingPermissions.
func (p *acpPendingQuestion) fields() map[string]any {
	fields := map[string]any{
		"requestId":   p.request.RequestID,
		"kind":        acpPermissionKindQuestion,
		"toolCallId":  p.request.ToolCallID,
		"requestedAt": p.requestedAt.UTC().Format(time.RFC3339),
		"questions":   acpWireQuestions(p.questions),
	}
	if p.turnID != "" {
		fields["turnId"] = p.turnID
	}
	return fields
}

// pendingPermissions lists the session's waiting questions, oldest first,
// for a session setup result.
func (s *acpSession) pendingPermissions() []any {
	s.mu.Lock()
	pending := make([]*acpPendingQuestion, 0, len(s.pendingQuestions))
	for _, question := range s.pendingQuestions {
		pending = append(pending, question)
	}
	s.mu.Unlock()
	sort.Slice(pending, func(i, j int) bool {
		if !pending[i].requestedAt.Equal(pending[j].requestedAt) {
			return pending[i].requestedAt.Before(pending[j].requestedAt)
		}
		return pending[i].request.RequestID < pending[j].request.RequestID
	})
	result := make([]any, 0, len(pending))
	for _, question := range pending {
		result = append(result, question.fields())
	}
	return result
}

// takeAskedQuestion returns, and forgets, the finished question an AskUser
// tool call asked.
func (s *acpSession) takeAskedQuestion(toolCallID string) (acpAskedQuestion, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked, ok := s.askedQuestions[toolCallID]
	delete(s.askedQuestions, toolCallID)
	return asked, ok
}

func newACPAskedQuestion(requestID string, questions []eventing.Question, resolution eventing.PermissionResolution) acpAskedQuestion {
	asked := acpAskedQuestion{requestID: requestID, outcome: acpQuestionOutcome(resolution), questions: questions}
	if asked.outcome == "answered" {
		if answers, err := eventing.DecodeQuestionAnswers(resolution); err == nil {
			asked.answers = answers
		}
	}
	return asked
}

// acpQuestionOutcome is the wire outcome of a question's resolution. A
// question never expires, so session recovery's expired means cancelled.
func acpQuestionOutcome(resolution eventing.PermissionResolution) string {
	switch resolution.Decision {
	case eventing.PermissionDecisionAllow, eventing.PermissionDecisionAllowSession:
		return "answered"
	case eventing.PermissionDecisionDeny:
		return "dismissed"
	default:
		return "cancelled"
	}
}

// meta is the _meta.caretz.question of the AskUser tool result that
// reports a.
func (a acpAskedQuestion) meta() map[string]any {
	meta := map[string]any{
		"requestId": a.requestID,
		"outcome":   a.outcome,
		"questions": acpWireQuestions(a.questions),
	}
	if a.outcome == "answered" && a.answers != nil {
		meta["answers"] = acpWireAnswers(a.answers)
	}
	return meta
}

// acpAskUserCallMeta is the _meta.caretz.question of an AskUser tool call,
// or nil for another tool or arguments that hold no questions.
func acpAskUserCallMeta(call llm.ToolCall) map[string]any {
	if call.Name != tools.AskUserToolName {
		return nil
	}
	var args tools.AskUserToolArguments
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || len(args.Questions) == 0 {
		return nil
	}
	for i := range args.Questions {
		args.Questions[i].Header = strings.TrimSpace(args.Questions[i].Header)
		for j := range args.Questions[i].Options {
			args.Questions[i].Options[j].Label = strings.TrimSpace(args.Questions[i].Options[j].Label)
		}
	}
	return map[string]any{"questions": acpWireQuestions(args.Questions)}
}

// withQuestionMeta adds question to a session/update's _meta.caretz.
func withQuestionMeta(params map[string]any, question map[string]any) map[string]any {
	if question == nil {
		return params
	}
	if update, ok := params["update"].(map[string]any); ok {
		update["_meta"] = map[string]any{"caretz": map[string]any{"question": question}}
	}
	return params
}

// acpQuestionHistory maps each AskUser tool call in a session's audit events
// to the question it asked and how it ended.
func acpQuestionHistory(audit []*types.Event) map[string]acpAskedQuestion {
	requests := map[string]eventing.PermissionRequest{}
	history := map[string]acpAskedQuestion{}
	for _, event := range audit {
		switch event.EventType {
		case eventing.PermissionRequested:
			request, err := eventing.DecodePermissionRequest(event)
			if err == nil && request.Capability == eventing.PermissionCapabilityQuestion {
				requests[request.RequestID] = request
			}
		case eventing.PermissionResolved:
			resolution, err := eventing.DecodePermissionResolution(event)
			if err != nil {
				continue
			}
			request, ok := requests[resolution.RequestID]
			if !ok {
				continue
			}
			questions, err := eventing.DecodeQuestions(request)
			if err != nil {
				continue
			}
			history[request.ToolCallID] = newACPAskedQuestion(request.RequestID, questions, resolution)
		}
	}
	return history
}

func acpWireQuestions(questions []eventing.Question) []acpWireQuestion {
	wire := make([]acpWireQuestion, 0, len(questions))
	for _, q := range questions {
		options := make([]acpWireOption, 0, len(q.Options))
		for _, option := range q.Options {
			options = append(options, acpWireOption(option))
		}
		wire = append(wire, acpWireQuestion{Header: q.Header, Question: q.Question, MultiSelect: q.MultiSelect, Options: options})
	}
	return wire
}

func acpWireAnswers(answers []eventing.QuestionAnswer) []acpWireAnswer {
	wire := make([]acpWireAnswer, 0, len(answers))
	for _, answer := range answers {
		selected := answer.Selected
		if selected == nil {
			selected = []string{}
		}
		wire = append(wire, acpWireAnswer{Selected: selected, Other: answer.Other})
	}
	return wire
}

// handleResolvePermission answers or dismisses a pending AskUser question.
func (s *acpServer) handleResolvePermission(params json.RawMessage) (any, *acpError) {
	var p acpResolvePermissionParams
	if err := decodeParams(params, &p); err != nil {
		return nil, invalidParams(err)
	}
	if err := validateACPSessionID(p.SessionID); err != nil {
		return nil, invalidParams(err)
	}
	session := s.getSession(p.SessionID)
	if session == nil {
		return nil, invalidParams(fmt.Errorf("unknown sessionId: %s", p.SessionID))
	}
	if strings.TrimSpace(p.RequestID) == "" {
		return nil, invalidParams(fmt.Errorf("requestId is required"))
	}
	request, ok := pendingPermission(session, p.RequestID)
	if !ok {
		return nil, &acpError{Code: acpErrPermissionNotPending, Message: "permission request is not pending"}
	}
	if request.Capability != eventing.PermissionCapabilityQuestion {
		return nil, invalidParams(fmt.Errorf("only question requests can be resolved over ACP"))
	}
	resolution := eventing.PermissionResolution{RequestID: p.RequestID, Resolver: "acp"}
	switch p.Decision {
	case eventing.PermissionDecisionDeny:
		if p.Answers != nil {
			return nil, invalidParams(fmt.Errorf("deny takes no answers"))
		}
		resolution.Decision = eventing.PermissionDecisionDeny
	case eventing.PermissionDecisionAllow:
		if p.Answers == nil {
			return nil, invalidParams(fmt.Errorf("allow requires answers"))
		}
		questions, err := eventing.DecodeQuestions(request)
		if err != nil {
			return nil, internalError(err)
		}
		answers := make([]eventing.QuestionAnswer, 0, len(*p.Answers))
		for _, answer := range *p.Answers {
			answers = append(answers, eventing.QuestionAnswer{Selected: answer.Selected, Other: strings.TrimSpace(answer.Other)})
		}
		if err := eventing.ValidateQuestionAnswers(questions, answers); err != nil {
			return nil, invalidParams(err)
		}
		resolution.Decision = eventing.PermissionDecisionAllow
		resolution.Metadata = eventing.QuestionAnswersMetadata(answers)
	default:
		return nil, invalidParams(fmt.Errorf("decision must be allow or deny"))
	}
	if err := session.session.ResolvePermission(resolution); err != nil {
		// Another client, or the turn ending, may have resolved it first.
		if _, stillPending := pendingPermission(session, p.RequestID); !stillPending {
			return nil, &acpError{Code: acpErrPermissionNotPending, Message: "permission request is not pending"}
		}
		return nil, internalError(err)
	}
	return map[string]any{}, nil
}

func pendingPermission(session *acpSession, requestID string) (eventing.PermissionRequest, bool) {
	for _, request := range session.session.PendingPermissions() {
		if request.RequestID == requestID {
			return request, true
		}
	}
	return eventing.PermissionRequest{}, false
}
