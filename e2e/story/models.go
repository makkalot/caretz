package story

import (
	"fmt"
	"slices"
)

// ModelServerPlaceholder stands for the fake model server's base URL (ending
// in /v1) in Config and flags, so a provider can point at it while the
// .feature file shows no random port.
const ModelServerPlaceholder = "$MODEL_SERVER"

// ServerReportsContextWindow makes the fake model server look like a local
// llama.cpp server running with an n-token context window, reported as n_ctx
// at /props, and lets caretz ask for it: the harness otherwise passes
// -no-model-discovery on every run.
func (g *Given) ServerReportsContextWindow(n int) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("my local model server reports a %d-token context window", n), nil)
	g.s.LLM.ReportContextWindow(n)
	g.s.Env.EnableModelDiscovery()
	return g
}

// ServerReportsNoContextWindow lets caretz ask the fake model server for its
// context window, which it does not report, so caretz falls back to its
// default until it learns the window another way.
func (g *Given) ServerReportsNoContextWindow() *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, "my local model server does not report its context window", nil)
	g.s.Env.EnableModelDiscovery()
	return g
}

// ExceedsContextWindow is the model server rejecting a request for exceeding
// its n-token context window, with the error llama.cpp sends. Use it as the
// only part of its reply.
func ExceedsContextWindow(n int) Part {
	return Part{
		overflow: n,
		speaker:  "my local model server",
		verb:     fmt.Sprintf("rejects the next request for exceeding its %d-token context window", n),
	}
}

// ServerRestartsWith changes the context window the fake model server reports
// between runs, as restarting llama.cpp with a different -c does.
func (w *When) ServerRestartsWith(n int) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, fmt.Sprintf("my local model server restarts with a %d-token context window", n), nil)
	w.s.LLM.ReportContextWindow(n)
	return w
}

// ConfigCommand runs a caretz command that reads only the config, such as
// `models --refresh`, with the scenario's config root after args.
func (w *When) ConfigCommand(args ...string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, "I run `caretz "+shellJoin(args)+"`", nil)
	w.s.Res = w.s.Env.RunConfigCommand(w.s.expandAll(args)...)
	return w
}

// AskedServerForContextWindow fails unless caretz asked the model server for
// its context window at /props in any run of the scenario.
func (th *Then) AskedServerForContextWindow() *Then {
	th.s.t.Helper()
	th.s.record(phaseThen, "caretz asked my server for its context window", nil)
	if probes := th.s.LLM.Probes(); !slices.Contains(probes, "/props") {
		th.s.t.Fatalf("caretz never asked /props for the context window; metadata requests: %v\n%s", probes, th.s.Res.Dump())
	}
	return th
}

// DidNotAskServerForContextWindow fails if caretz sent the model server any
// model metadata request in any run of the scenario.
func (th *Then) DidNotAskServerForContextWindow() *Then {
	th.s.t.Helper()
	th.s.record(phaseThen, "caretz did not ask my server for its context window", nil)
	if probes := th.s.LLM.Probes(); len(probes) > 0 {
		th.s.t.Fatalf("caretz sent model metadata requests: %v\n%s", probes, th.s.Res.Dump())
	}
	return th
}
