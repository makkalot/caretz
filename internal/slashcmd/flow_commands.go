package slashcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
)

func FlowCommands() []Command {
	return []Command{
		flowCommand{"flow", "/flow [RUN]", "List flows or inspect a run"},
		flowCommand{"flow:step", "/flow:step RUN KEY", "Inspect a flow step"},
		flowCommand{"flow:answer", "/flow:answer [RUN] TEXT", "Answer a flow's pending question"},
		flowCommand{"flow:resume", "/flow:resume [RUN]", "Continue a stopped flow"},
		flowCommand{"flow:retry", "/flow:retry RUN KEY", "Reset a flow step and continue"},
		flowCommand{"flow:restart", "/flow:restart [RUN]", "Start a new run with the original input"},
		flowCommand{"flow:cancel", "/flow:cancel [RUN]", "Cancel a running flow"},
	}
}

type flowCommand struct{ name, usage, description string }

func (c flowCommand) Name() string        { return c.name }
func (c flowCommand) Usage() string       { return c.usage }
func (c flowCommand) Description() string { return c.description }
func (flowCommand) Aliases() []string     { return nil }

func (c flowCommand) Run(ctx context.Context, session *agent.AgentSession, args string) (Result, error) {
	controller, err := sessionFlowController(session)
	if err != nil {
		return Result{}, err
	}
	fields := strings.Fields(args)
	action := flowAction{action: strings.TrimPrefix(c.name, "flow:")}
	switch action.action {
	case "answer":
		action.run, action.answer, err = flowAnswerArgs(controller, args)
	case "step", "retry":
		if len(fields) < 2 {
			return Result{}, fmt.Errorf("usage: %s", c.Usage())
		}
		action.run = fields[0]
		action.key = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(args), action.run))
	default:
		if len(fields) > 1 {
			return Result{}, fmt.Errorf("usage: %s", c.Usage())
		}
		if len(fields) == 1 {
			action.run = fields[0]
		}
	}
	if err != nil {
		return Result{}, err
	}
	var message string
	switch action.action {
	case "flow":
		message, err = controller.status(action.run)
	case "step":
		message, err = controller.step(ctx, action.run, action.key)
	default:
		state, stateErr := controller.state(action.run)
		if stateErr != nil {
			return Result{}, stateErr
		}
		message, err = controller.apply(ctx, state, action, false)
	}
	return Result{Message: message}, err
}

func flowAnswerArgs(c flowController, args string) (string, *string, error) {
	args = strings.TrimSpace(args)
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return "", nil, fmt.Errorf("usage: /flow:answer [RUN] TEXT")
	}
	first := fields[0]
	if first == "--" {
		answer := strings.TrimSpace(strings.TrimPrefix(args, first))
		if answer == "" {
			return "", nil, fmt.Errorf("an answer is required")
		}
		return "", &answer, nil
	}
	id, err := c.resolve(first)
	if errors.Is(err, errFlowNotFound) {
		return "", &args, nil
	}
	if err != nil {
		return "", nil, err
	}
	answer := strings.TrimSpace(strings.TrimPrefix(args, first))
	if answer == "" {
		return "", nil, fmt.Errorf("an answer is required after run %s", first)
	}
	return id, &answer, nil
}
