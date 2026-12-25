package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	caretz "github.com/makkalot/caretz"
	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/chatgptauth"
	"github.com/makkalot/caretz/internal/clicmd"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/internal/peers"
	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/slashcmd"
	"github.com/makkalot/caretz/internal/subagents"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/internal/uuid"
	"github.com/makkalot/caretz/lib/llm"
	libruntime "github.com/makkalot/caretz/lib/runtime"
)

func runAgentCommand(ctx context.Context, parsed clicmd.ParsedOptions, values agentCommandOptions, stdout, stderr io.Writer, opts Options) int {
	logger := log.New()
	prompt := values.Prompt
	promptFile := values.PromptFile
	flagSessionID := values.SessionID
	flagAdapter := values.Adapter
	baseFlags := values.baseFlagValues
	baseFlags.Incognito = values.Incognito
	baseFlags.Output = values.Output
	baseFlags.Theme = values.Theme
	peerName := strings.TrimSpace(values.peerName)
	mainPeerFromConfig := false
	if peerName != "" && (prompt != "" || promptFile != "" || strings.TrimSpace(flagSessionID) != "" || baseFlags.Incognito || parsed.Changed("adapter") || parsed.Changed("main-peer") || values.Version) {
		output.Errorf(stderr, "caretz peer runs a bot interactively on its own saved session; message it with SendMessage instead")
		return 2
	}
	if values.Version {
		_, _ = fmt.Fprintln(stdout, formatBuildInfo(opts.BuildInfo))
		return 0
	}
	if prompt != "" && promptFile != "" {
		output.Errorf(stderr, "-p and --prompt-file cannot be combined")
		return 2
	}
	if values.StartPeers && (prompt != "" || promptFile != "") {
		_, _ = fmt.Fprintln(stderr, "error: --start-peers starts bots for an interactive session and cannot be combined with -p or --prompt-file")
		return 2
	}
	if promptFile != "" {
		data, err := os.ReadFile(promptFile)
		if err != nil {
			output.Errorf(stderr, "read prompt file %s: %v", promptFile, err)
			return 1
		}
		prompt = string(data)
	}
	adapterSet := parsed.Changed("adapter")
	recordBaseFlagVisits(parsed, &baseFlags)
	if sessionID := strings.TrimSpace(flagSessionID); peerName == "" && sessionID != "" && !adapterSet && isPeerBot(&baseFlags, sessionID) {
		// A bot's history is its peer session, so -s with a bot's name opens
		// the bot rather than an empty root session of the same name.
		if prompt != "" || baseFlags.Incognito || parsed.Changed("main-peer") {
			output.Errorf(stderr, "%s is a peer bot: run it with caretz peer %s and message it with SendMessage, or pass --adapter to open a session that shares its name", sessionID, sessionID)
			return 2
		}
		peerName = sessionID
	}
	if peerName == "" {
		// --start-peers may run the workspace's main bot in place of a root
		// session; a plain caretz always opens a root session.
		selectsSession := prompt != "" || strings.TrimSpace(flagSessionID) != "" || baseFlags.Incognito || adapterSet
		mainPeer := strings.TrimSpace(values.MainPeer)
		if parsed.Changed("main-peer") {
			if mainPeer != peers.RootLabel && selectsSession {
				output.Errorf(stderr, "--main-peer runs a bot interactively on its own saved session and cannot be combined with -p, --prompt-file, -s, --adapter, or --incognito")
				return 2
			}
		} else if values.StartPeers && !selectsSession {
			mainPeer = configuredMainPeer(&baseFlags)
		}
		if mainPeer != "" && mainPeer != peers.RootLabel {
			peerName = mainPeer
			mainPeerFromConfig = !parsed.Changed("main-peer")
		}
	}
	if baseFlags.Debug {
		logger.SetVerbosity(2)
	} else if baseFlags.Verbose {
		logger.SetVerbosity(1)
	}
	if baseFlags.Incognito && strings.TrimSpace(flagSessionID) != "" {
		output.Errorf(stderr, "--incognito and -s cannot be combined")
		return 2
	}
	selectedAdapter, err := selectSessionAdapter(prompt, flagAdapter, adapterSet, flagSessionID)
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 2
	}
	// Before the bot's profile is read, which can come from the project.
	if prompt == "" && isTerminalStream(stdin) && isTerminalWriter(stderr) {
		confirm := terminalTrustConfirm(stdin, stderr)
		declined, err := askWorkspaceTrust(&baseFlags, confirm)
		if err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		if !declined {
			baseFlags.confirmHooks = confirm
		}
	}
	if peerName != "" {
		// A bot's history lives in one stable session per workspace.
		selectedAdapter, flagSessionID = peerAdapter, peerName
		if err := applyPeerProfile(&baseFlags, peerName); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	var confirmSandbox func([]string) (bool, error)
	if isTerminalStream(stdin) && isTerminalWriter(stderr) {
		confirmSandbox = terminalSandboxRestoreConfirm(stdin, stderr)
	}
	restoredSandbox, skippedSandbox, err := restoreSessionProfile(&baseFlags, selectedAdapter, flagSessionID, confirmSandbox)
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}

	rt, code := buildRuntimeFromFlags(ctx, baseFlags, logger, stderr, opts)
	if code != 0 {
		return code
	}
	if code, handled := runBangPrompt(ctx, prompt, rt.ToolRegistry, stdout, stderr); handled {
		return code
	}
	baseFlags.Incognito = rt.Incognito
	baseFlags.PlanMode = rt.PlanMode
	if baseFlags.Incognito && strings.TrimSpace(flagSessionID) != "" {
		output.Errorf(stderr, "incognito mode and -s cannot be combined")
		return 2
	}
	var launch *peerLaunch
	if peerName != "" {
		if rt.Incognito {
			_, _ = fmt.Fprintln(stderr, "error: peer bots keep durable sessions and cannot run incognito")
			return 2
		}
		launch, err = preparePeerLaunch(rt, peerName)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			if mainPeerFromConfig {
				_, _ = fmt.Fprintf(stderr, "peers.main in config runs %s here; pass --main-peer root for a root session\n", peerName)
			}
			return 1
		}
		launch.flags = parsed.FlagArgs(sessionSelectionFlags...)
		launch.explicitModel = baseFlags.Changed["model"] || baseFlags.Changed["reasoning"]
		defer func() { _ = launch.lock.Release() }()
	}
	var botStarter *botStart
	if values.StartPeers {
		if botStarter, err = prepareBotStart(rt, parsed.FlagArgs(sessionSelectionFlags...)); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 2
		}
	}
	cwd := rt.CWD
	sessionsDir := rt.SessionsDir
	agentsDirs := rt.AgentsDirs
	fileConfig := rt.FileConfig
	runtimeConfig := rt.Settings
	projectConfigPath := rt.ProjectConfigPath

	sessionID := flagSessionID
	if sessionID == "" {
		sessionID = uuid.NewV4().String()[:8]
	}

	adapterType := selectedAdapter
	sessionRuntimeFile := sessionRuntimePath(sessionsDir, adapterType, sessionID)
	restoredSession := false
	droppedModel := ""
	if !baseFlags.Incognito && strings.TrimSpace(baseFlags.Model) == "" && strings.TrimSpace(os.Getenv("OPENAI_API_MODEL")) == "" {
		state, found, err := loadSessionRuntime(sessionRuntimeFile)
		if err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		if found && launch != nil {
			if runtimeConfig, droppedModel, err = restorePeerSession(fileConfig, rt.ModelPolicy, runtimeConfig, state, nil); err != nil {
				output.Errorf(stderr, "%v", err)
				return 1
			}
			if droppedModel == "" {
				applyExplicitSessionRuntimeOverrides(&runtimeConfig, rt.Settings, baseFlags, os.Getenv)
				restoredSession = true
			}
			rt.Settings = runtimeConfig
		} else if found {
			restored, err := restoreRestrictedSession(fileConfig, rt.ModelPolicy, runtimeConfig, state, nil)
			if err != nil {
				output.Errorf(stderr, "%v", err)
				return 1
			}
			applyExplicitSessionRuntimeOverrides(&restored, runtimeConfig, baseFlags, os.Getenv)
			runtimeConfig = restored
			rt.Settings = restored
			restoredSession = true
		}
	}

	if launch != nil {
		if runtimeConfig, err = launch.modelSettings(fileConfig, runtimeConfig); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		rt.Settings = runtimeConfig
	}

	requestedRef := runtimeConfig.ActiveModelRef
	if requestedRef == "" {
		requestedRef = runtimeConfig.Model
	}
	ruleFile := rt.HomeConfigPath
	if rt.ConfigRootSupplied {
		var err error
		if ruleFile, err = config.ModelRulesFile(rt.HomeConfigPath, projectConfigPath); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
	}
	// consentSummary replaces the rule and switch notices when the user just
	// answered the cloud prompt, so the outcome is shown once, briefly.
	var consentSummary string
	if needsCloudConsent(fileConfig, rt.ModelPolicy, requestedRef, runtimeConfig.BaseURL) {
		if isTerminalStream(stdin) && isTerminalWriter(stderr) {
			var err error
			consentSummary, err = confirmCloudWorkspace(terminalCloudChooser(stdin, stderr), fileConfig, &rt.ModelPolicy, requestedRef, runtimeConfig.BaseURL, ruleFile)
			if err != nil {
				output.Errorf(stderr, "%v", err)
				return 1
			}
		} else {
			_, _ = fmt.Fprintln(stderr, cloudWorkspaceWarning(cwd, requestedRef, runtimeConfig.BaseURL))
		}
	}

	var notice string
	var policyErr error
	runtimeConfig, notice, policyErr = enforceModelSettings(fileConfig, rt.ModelPolicy, runtimeConfig, nil)
	if policyErr == nil {
		policyErr = checkModelEndpoint(fileConfig, rt.ModelPolicy, runtimeConfig, rt.EndpointOverride, rt.EndpointOverrideSource)
	}
	if policyErr != nil {
		output.Errorf(stderr, "%v", policyErr)
		return 1
	}
	if consentSummary != "" {
		notice = consentSummary
		rt.ModelRuleAnswered = true
	}
	if droppedModel != "" {
		rt.ModelNotices = append(rt.ModelNotices, droppedModelNotice(droppedModel, runtimeConfig))
	}
	if notice != "" {
		rt.ModelNotices = append(rt.ModelNotices, notice)
	}
	rt.Settings = runtimeConfig
	if notice := hostedModelRuleNotice(fileConfig, rt.ModelPolicy, runtimeConfig.ActiveModelRef, runtimeConfig.BaseURL); notice != "" {
		rt.ModelNotices = append(rt.ModelNotices, notice)
	}
	// The built-in TUI shows the rule in its banner and replays recorded
	// switches, so only prompt mode and external runners print them here.
	// Quiet one-shot runs leave them out; they are still recorded in the session.
	builtinTUI := prompt == "" && opts.InteractiveRunner == nil
	quietPrompt := prompt != "" && logger.Verbosity() == 0
	if !builtinTUI && !quietPrompt {
		rt.printModelNotices(stderr)
	}
	// Restored sandbox flags widen what commands may do, so even quiet runs
	// say so. The built-in TUI lists them in its startup sections instead.
	if len(restoredSandbox) > 0 {
		if builtinTUI {
			rt.StartupResources.RestoredSandbox = restoredSandbox
		} else {
			_, _ = fmt.Fprintln(stderr, sandboxRestoreNotice(restoredSandbox))
		}
	}
	if notice := sandboxSkippedNotice(skippedSandbox); notice != "" {
		_, _ = fmt.Fprintln(stderr, notice)
	}
	logger.Info("%s", modelSummary(runtimeConfig, modelSource(rt.ExplicitModelSource, restoredSession, runtimeConfig)))
	logger.Info("session %s adapter=%s workspace=%s", sessionID, adapterType, cwd)
	if prompt == "" && adapterSet && adapterType != "tui" {
		logger.Debug("Debug-attaching TUI to %s session %s; current directory is the tool workspace", adapterType, sessionID)
	}

	if !baseFlags.Incognito {
		repairAdapter, sessionRef := "", sessionID
		if launch != nil {
			repairAdapter, sessionRef = peerAdapter, sessionID+" --adapter "+peerAdapter
		}
		if err := requireSessionRepairCheck(sessionsDir, sessionID, repairAdapter); err != nil {
			var repairRequired *sessionRepairRequired
			if errors.As(err, &repairRequired) {
				_, _ = fmt.Fprintf(stderr, "Cannot safely reopen session %s yet.\n\n", sessionID)
				if repairRequired.Reason == "incomplete_tail_detected" {
					_, _ = fmt.Fprintln(stderr, "caretz found that the saved conversation ends inside an unfinished assistant/tool turn.")
				} else {
					_, _ = fmt.Fprintln(stderr, "caretz found an assistant/tool turn that did not finish before a later message was recorded.")
				}
				_, _ = fmt.Fprintln(stderr, "Continuing without repair would force caretz to hide part of the saved conversation to make the model history valid.")
				_, _ = fmt.Fprintln(stderr)
				if len(repairRequired.PendingToolCallIDs) > 0 {
					_, _ = fmt.Fprintf(stderr, "Pending tool call(s): %s\n", strings.Join(repairRequired.PendingToolCallIDs, ", "))
				} else {
					_, _ = fmt.Fprintln(stderr, "All recorded tool calls have results, but the assistant never wrote a final response.")
				}
				_, _ = fmt.Fprintln(stderr)
				_, _ = fmt.Fprintf(stderr, "Inspect details:  caretz session inspect %s\n", sessionRef)
				_, _ = fmt.Fprintf(stderr, "Repair safely:   caretz session repair %s\n", sessionRef)
				_, _ = fmt.Fprintln(stderr)
				_, _ = fmt.Fprintln(stderr, "Repair backs up context.jsonpl, injects synthetic recovery messages at the broken turn, and rewrites the context log.")
				return 1
			}
			if !isSessionNotFound(err) {
				output.Errorf(stderr, "failed to inspect session repair state: %v", err)
				return 1
			}
		}
	}

	workspaceDir := ""
	if launch != nil {
		workspaceDir = launch.workDir
	}
	publicSession, err := rt.Client.NewSession(sessionID, caretz.SessionOptions{
		Adapter:           adapterType,
		WorkspaceDir:      workspaceDir,
		PermissionTimeout: rt.PermissionTimeout,
		Model: &caretz.ModelOptions{
			APIKey:           runtimeConfig.APIKey,
			BaseURL:          runtimeConfig.BaseURL,
			Model:            runtimeConfig.Model,
			Protocol:         runtimeConfig.Protocol,
			ReasoningEffort:  runtimeConfig.ReasoningEffort,
			Params:           runtimeConfig.Params,
			ReasoningReplay:  runtimeConfig.ReasoningReplay,
			ContextWindow:    runtimeConfig.ContextWindow,
			ReservedTokens:   runtimeConfig.ReservedTokens,
			KeepRecentTokens: runtimeConfig.KeepRecentTokens,
			SummaryTokens:    runtimeConfig.SummaryTokens,
			Timeout:          runtimeConfig.LLMTimeout,
			MaxAttempts:      runtimeConfig.LLMMaxAttempts,
		},
	})
	if err != nil {
		output.Errorf(stderr, "failed to create agent session: %v", err)
		return 1
	}
	session := publicSession.AgentSession()
	for _, notice := range rt.ModelNotices {
		if err := recordModelNotice(session, notice); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
	}
	// The workspace's policy is rt.ModelPolicy, which also holds rules added
	// during this run; other directories use the configured rules.
	policyFor := func(workspace string) (config.ModelPolicy, error) {
		if workspace == cwd {
			return rt.ModelPolicy, nil
		}
		return fileConfig.PolicyForWorkspace(workspace)
	}
	session.SetSubagentModelResolver(subagentModelResolver{fileConfig: fileConfig, policyFor: policyFor, llmTimeout: runtimeConfig.LLMTimeout, llmMaxAttempts: runtimeConfig.LLMMaxAttempts, logger: logger})
	session.SetLoopGuard(rt.LoopGuard)
	session.SetHooks(rt.Hooks, rt.CWD)
	if peerName != "" {
		session.SetHookAgentType(peerName)
	}
	if launch != nil {
		session.AddAgentHooks(launch.def.Path, launch.def.Hooks)
	}
	if err := session.ValidateLoopGuard(ctx); err != nil {
		output.Errorf(stderr, "loop guard judge: %v", err)
		return 1
	}
	if err := validateScheduleModels(ctx, session, rt.FileConfig.Operational().Schedules); err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	if launch != nil {
		if err := launch.configureSession(session); err != nil {
			output.Errorf(stderr, "failed to configure bot %s: %v", peerName, err)
			return 1
		}
	}
	if !baseFlags.Incognito {
		// Read before saving over it: a resumed session warns about deny
		// rules it had that the current settings dropped.
		if saved, found, err := loadSessionRuntime(sessionRuntimeFile); err == nil && found {
			if warning := droppedDenyRulesWarning(saved.DenyRules, rt.Hooks.DenyRules()); warning != "" {
				output.Warnf(stderr, "%s", warning)
			}
		}
		state := sessionRuntimeStateFromSettings(runtimeConfig, fileConfig.Profile)
		state.DenyRules = rt.Hooks.DenyRules()
		if state.Sandbox, err = sessionSandboxGrantsFromFlags(baseFlags); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		if err := saveSessionRuntime(sessionRuntimeFile, state); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
	}

	// List every model: switching to one the rule blocks asks to override it.
	currentModelChoices := func() []config.ModelChoice {
		return fileConfig.ModelChoices()
	}
	modelChoices := currentModelChoices()
	currentModelRef := runtimeConfig.ActiveModelRef
	modelSwitcher := func(ctx context.Context, session *agent.AgentSession, ref, reasoningEffort string) (slashcmd.ModelSwitchResult, error) {
		warn := func(message string) { _, _ = fmt.Fprintln(stderr, message) }
		targetURL := modelSwitchBaseURL(fileConfig, ref)
		if err := confirmModelOverride(ctx, session, fileConfig, &rt.ModelPolicy, ruleFile, ref, targetURL, warn); err != nil {
			return slashcmd.ModelSwitchResult{}, err
		}
		if err := confirmCloudModelSwitch(ctx, session, fileConfig, &rt.ModelPolicy, ruleFile, cwd, ref, targetURL, warn); err != nil {
			return slashcmd.ModelSwitchResult{}, err
		}
		resolved, ok, err := fileConfig.ResolveModelRef(ref)
		if err != nil {
			return slashcmd.ModelSwitchResult{}, fmt.Errorf("failed to resolve model %q: %w", ref, err)
		}
		if !ok {
			return slashcmd.ModelSwitchResult{}, fmt.Errorf("unknown configured model %q", ref)
		}
		settings, err := runtimeSettingsForModelSwitch(resolved)
		if err != nil {
			return slashcmd.ModelSwitchResult{}, err
		}
		if strings.TrimSpace(reasoningEffort) != "" {
			settings.ReasoningEffort = strings.TrimSpace(reasoningEffort)
		}
		provider := chatgptauth.NewProvider(settings.APIKey, settings.BaseURL, settings.Model, llm.OpenAIProviderOptions{
			RequestTimeout:        runtimeConfig.LLMTimeout,
			DisableRequestTimeout: runtimeConfig.LLMTimeout == 0,
			MaxAttempts:           runtimeConfig.LLMMaxAttempts,
			ReasoningEffort:       settings.ReasoningEffort,
			Params:                settings.Params,
			ReasoningReplay:       settings.ReasoningReplay,
			Protocol:              settings.Protocol,
			Logf:                  logger.Info,
		})
		if err := session.SwitchModel(provider, settings.ContextWindow, settings.ReservedTokens, settings.KeepRecentTokens, settings.SummaryTokens); err != nil {
			return slashcmd.ModelSwitchResult{}, err
		}
		if err := recordModelNotice(session, fmt.Sprintf("model switched from %s to %s", currentModelRef, ref)); err != nil {
			return slashcmd.ModelSwitchResult{}, err
		}
		currentModelRef = ref
		if !baseFlags.Incognito {
			state := sessionRuntimeState{ModelRef: ref, Model: settings.Model, ReasoningEffort: settings.ReasoningEffort, Profile: fileConfig.Profile, DenyRules: rt.Hooks.DenyRules()}
			path := sessionRuntimePath(session.BaseDir(), session.AdapterType(), session.ChannelID())
			if err := saveSessionRuntime(path, state); err != nil {
				return slashcmd.ModelSwitchResult{}, err
			}
		}
		if err := config.SaveProjectActiveModel(projectConfigPath, ref); err != nil {
			return slashcmd.ModelSwitchResult{}, fmt.Errorf("failed to save active model %q: %w", ref, err)
		}
		return slashcmd.ModelSwitchResult{Ref: ref, Model: settings.Model, ReasoningEffort: settings.ReasoningEffort, Params: paramNames(settings.Params)}, nil
	}
	if !rt.ModelRuleAnswered {
		rt.StartupResources.ModelRule = modelRuleSummary(rt.ModelPolicy)
	}
	if rt.ModelPolicy.Rule != nil {
		rt.StartupResources.ModelRulePath = rt.ModelPolicy.Rule.Path
	}
	modelsCommand := slashcmd.ModelsCommand{
		ChoicesFunc: currentModelChoices,
		RulesReport: func() string {
			// Re-read config so rules saved during the session are listed.
			current, err := config.LoadProfileWithTrust(rt.HomeConfigPath, projectConfigPath, fileConfig.Profile, rt.ConfigRootSupplied)
			if err != nil {
				return fmt.Sprintf("error: reading model rules: %v", err)
			}
			return modelRulesReport(current.ModelRules, rt.ModelPolicy.Rule, cwd)
		},
		AllowModel: func(_ context.Context, session *agent.AgentSession, ref string) (string, error) {
			rule, message, err := allowModelCommand(fileConfig, &rt.ModelPolicy, ruleFile, ref)
			if err != nil || rule == nil {
				return message, err
			}
			if fileConfig, err = fileConfig.WithModelRule(*rule); err != nil {
				return "", err
			}
			return message, recordModelNotice(session, message)
		},
		CurrentRef: func(session *agent.AgentSession) string {
			if currentModelRef != "" {
				return currentModelRef
			}
			return session.Model()
		},
		Switcher: modelSwitcher,
	}
	logger.Debug("Preparing command registry")
	slashCommandRegistry, err := newSlashCommandRegistry(cwd, agentsDirs, rt.Profile.Agents, rt.FileConfig.Profile, modelsCommand)
	if err != nil {
		panic(fmt.Sprintf("failed to create command registry: %v", err))
	}
	if err := registerCustomSlashCommands(slashCommandRegistry, opts.SlashCommands); err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	for _, factory := range opts.SessionIntegrations {
		if err := session.InstallIntegration(factory); err != nil {
			output.Errorf(stderr, "failed to install session integration: %v", err)
			return 1
		}
	}
	memoryBot := ""
	if launch != nil {
		memoryBot = launch.def.Name
	}
	// A one-shot run ends after one turn, so only a review when it closes
	// ever sees it; an interactive session closes without waiting.
	rt.MemoryReviewOnClose = prompt != ""
	if err := rt.installMemory(session, botMemoryScope(rt.CWD, memoryBot)); err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	if defs, err := peerDefinitions(agentsDirs, rt.Profile.Agents)(); err == nil && len(defs) > 0 {
		if err := slashCommandRegistry.Register(peersCommand{configRoot: rt.ConfigRoot, workspace: cwd, self: peerName, list: peerDefinitions(agentsDirs, rt.Profile.Agents)}); err != nil {
			panic(fmt.Sprintf("failed to register /peers: %v", err))
		}
	}

	if prompt == "" {
		var interactiveErr error
		if opts.InteractiveRunner != nil {
			interactiveErr = opts.InteractiveRunner(libruntime.InteractiveParams{
				ModelRule:            rt.ModelPolicy.Description(),
				ModelNotices:         append([]string(nil), rt.ModelNotices...),
				Session:              session,
				Logger:               logger,
				Model:                runtimeConfig.Model,
				ModelRef:             runtimeConfig.ActiveModelRef,
				Profile:              rt.FileConfig.Profile,
				ReasoningEffort:      runtimeConfig.ReasoningEffort,
				Root:                 cwd,
				AgentsDirs:           agentsDirs,
				SlashCommandRegistry: publicSlashCommandRegistry{inner: slashCommandRegistry},
				ModelChoices:         publicModelChoices(modelChoices),
			})
		} else {
			var peerOptions tuiPeerOptions
			if launch != nil {
				peerOptions = tuiPeerOptions{
					Integration:   func(string) sessiontools.Factory { return launch.integration(rt, logger) },
					Required:      true,
					ResumeCommand: launch.resumeCommand(),
					DisplayName:   launch.def.Name,
				}
				if botStarter != nil {
					peerOptions.OnStart = func() { startPeerBots(rt, botStarter, logger) }
				}
			} else {
				peerOptions = rootPeerOptions(rt, logger, stderr, botStarter)
			}
			interactiveErr = startTUI(session, logger, runtimeConfig.Model, runtimeConfig.ActiveModelRef, rt.FileConfig.Profile, cwd, agentsDirs, slashCommandRegistry, modelChoices, rt.PlanMode, runtimeConfig.OutputMode, !rt.Incognito, rt.ConfigRoot, rt.ConfigRootSupplied, rt.StartupResources, scheduleDefaults(rt.FileConfig.Operational().Schedules), tuiHooks{permissionPrompts: opts.PermissionPrompts, messageRenderers: opts.MessageRenderers}, peerOptions)
		}
		if interactiveErr != nil {
			output.Errorf(stderr, "%v", interactiveErr)
			return 1
		}
		return 0
	}

	// Close the session before exiting, as the TUI does, so its integrations
	// finish their work, such as reviewing the turn for memory.
	defer func() {
		if err := session.Close(); err != nil {
			logger.Warn("close session: %v", err)
		}
	}()

	// One-shot mode prints only the answer, like other harnesses' -p; -v adds
	// the interactive activity rendering on stderr alongside the logs.
	if logger.Verbosity() > 0 {
		cliOutput := output.NewCLIOutput(runtimeConfig.OutputMode)
		cliOutput.SetMessageRenderers(opts.MessageRenderers)
		if err := cliOutput.RegisterHandlers(session); err != nil {
			panic(fmt.Sprintf("failed to register cli output handlers: %v", err))
		}
	} else if err := output.NewPromptOutput(stdout, stderr).RegisterHandlers(session); err != nil {
		panic(fmt.Sprintf("failed to register prompt output handlers: %v", err))
	}

	if result, handled, err := slashCommandRegistry.Execute(context.Background(), session, prompt); handled {
		if err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		if result.Message != "" && !result.MessagePublished {
			_, _ = fmt.Fprintln(stdout, result.Message)
		}
		if result.ExitCode != 0 {
			return result.ExitCode
		}
		return waitForBackgroundSubagents(ctx, session)
	}

	_, err = session.Call(context.Background(), prompt)
	if agent.IsHookStop(err) {
		// The turn ended as the hook asked; the hooks status already showed
		// the reason, in -p output too.
		return waitForBackgroundSubagents(ctx, session)
	}
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	return waitForBackgroundSubagents(ctx, session)
}

// waitForBackgroundSubagents keeps a process with no prompt to return to alive
// until its background subagents have reported, because exiting would kill
// them. It returns the exit code.
func waitForBackgroundSubagents(ctx context.Context, session *agent.AgentSession) int {
	if count := session.BackgroundSubagentsRunning(); count > 0 {
		output.Notef(stderr, "waiting for %d background subagent(s) to finish", count)
	}
	if err := session.WaitForBackgroundSubagents(ctx); err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	return 0
}

// restoreSessionProfile applies the profile and sandbox flags saved with the
// session. runtime.json usually lives in the workspace, where a cloned repo
// can plant one, so the saved sandbox flags are applied only when confirm
// approves them; a nil confirm means nobody can be asked. A profile brings its
// own sandbox settings, so in an untrusted project it needs approval too. It
// returns the flags it restored and the ones it skipped, as arguments.
func restoreSessionProfile(flags *baseFlagValues, adapterType, sessionID string, confirm func(saved []string) (bool, error)) (restored, skipped []string, err error) {
	if flags == nil || strings.TrimSpace(sessionID) == "" || flags.Incognito {
		return nil, nil, nil
	}
	_, configRoot, err := flagRoots(flags)
	if err != nil {
		return nil, nil, err
	}
	state, found, err := loadSessionRuntime(sessionRuntimePath(filepath.Join(configRoot, "sessions"), adapterType, sessionID))
	if err != nil || !found {
		return nil, nil, err
	}
	restoresProfile := state.Profile != "" && !flags.Changed["profile"] && strings.TrimSpace(os.Getenv("CARETZ_PROFILE")) == ""
	var asked []string
	if restoresProfile {
		trusted, err := savedProfileTrusted(flags, state.Profile)
		if err != nil {
			return nil, nil, err
		}
		if !trusted {
			asked = []string{"--profile=" + state.Profile}
		}
	}
	// Preview on scratch flags, so nothing changes until the user agrees.
	saved := slices.Concat(asked, applySessionSandboxGrants(&baseFlagValues{Changed: maps.Clone(flags.Changed)}, state.Sandbox))
	approved := false
	if len(saved) > 0 && confirm != nil {
		if approved, err = confirm(saved); err != nil {
			return nil, nil, err
		}
	}
	if approved {
		restored = slices.Concat(asked, applySessionSandboxGrants(flags, state.Sandbox))
	} else {
		skipped = saved
	}
	flags.resumeModel = state.ModelRef
	if flags.resumeModel == "" {
		flags.resumeModel = state.Model
	}
	if restoresProfile && (approved || len(asked) == 0) {
		flags.Profile = state.Profile
		flags.Changed["profile"] = true
	}
	return restored, skipped, nil
}

// savedProfileTrusted reports whether the profile saved with a session applies
// without asking: the user trusts the project or keeps sessions in a config
// root of their own, or it is the profile they get anyway.
func savedProfileTrusted(flags *baseFlagValues, profile string) (bool, error) {
	if flags.ConfigRootFlags.ConfigRootSet || strings.TrimSpace(os.Getenv("CARETZ_CONFIG_ROOT")) != "" {
		return true, nil
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return false, err
	}
	if home, err := config.Load(homeConfigPath, ""); err == nil && home.Profile == profile {
		return true, nil
	}
	cwd, _, err := flagRoots(flags)
	if err != nil {
		return false, err
	}
	trust, err := workspaceTrustByFlags(flags, cwd)
	return trust.folder, err
}

// applyPeerProfile selects the bot definition's profile unless --profile was
// given. It runs before the runtime is built, because the profile shapes it.
func applyPeerProfile(flags *baseFlagValues, name string) error {
	if flags.Changed["profile"] {
		return nil
	}
	agentsDirs, err := loadableAgentDirs(flags)
	if err != nil {
		return err
	}
	def, err := subagents.LoadFromDirs(agentsDirs, name)
	if err != nil || !def.IsPeer() || def.Profile == "" {
		// preparePeerLaunch reports a missing or non-peer definition.
		return nil
	}
	flags.Profile = def.Profile
	flags.Changed["profile"] = true
	return nil
}

// flagRoots resolves the workspace and config root the flags select, the
// same way buildRuntimeFromFlags does.
func flagRoots(flags *baseFlagValues) (cwd, configRoot string, err error) {
	cwd, err = os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("get working directory: %w", err)
	}
	if strings.TrimSpace(flags.Workspace) != "" {
		cwd, err = resolveRootDir(flags.Workspace)
		if err != nil {
			return "", "", fmt.Errorf("invalid --workspace %q: %w", flags.Workspace, err)
		}
	}
	configRoot, err = resolveConfigRoot(cwd, flags.ConfigRoot, flags.ConfigRootFlags, os.Getenv)
	if err != nil {
		return "", "", err
	}
	return cwd, configRoot, nil
}

func runBangPrompt(ctx context.Context, prompt string, registry *tools.Registry, stdout, stderr io.Writer) (int, bool) {
	if !strings.HasPrefix(prompt, "!") {
		return 0, false
	}
	command := strings.TrimSpace(strings.TrimPrefix(prompt, "!"))
	if command == "" {
		output.Errorf(stderr, "! requires a command")
		return 2, true
	}
	if registry == nil || !registry.IsToolEnabled("Bash") {
		output.Errorf(stderr, "Bash tool is disabled")
		return 1, true
	}
	result, err := registry.RunInteractiveCommand(ctx, command)
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 1, true
	}
	_, _ = io.WriteString(stdout, result.Stdout)
	_, _ = io.WriteString(stderr, result.Stderr)
	// With --ask-sandbox-off, a refused command can rerun on the host once
	// the user approves, as the model's Bash commands can. Without anyone to
	// ask, the sandboxed result stands.
	if request := registry.InteractiveSandboxOff(result); request != nil {
		allowed, err := tools.RequestPermission(ctx, llm.ToolCall{Name: "Bash"}, request)
		if err != nil && !errors.Is(err, tools.ErrPermissionApprovalUnavailable) {
			output.Errorf(stderr, "%v", err)
			return 1, true
		}
		if allowed {
			if result, err = registry.RunApprovedInteractiveCommand(ctx, command); err != nil {
				output.Errorf(stderr, "%v", err)
				return 1, true
			}
			if !result.Displayed {
				_, _ = io.WriteString(stdout, result.Stdout)
				_, _ = io.WriteString(stderr, result.Stderr)
			}
		}
	}
	if result.TimedOut {
		output.Errorf(stderr, "command timed out")
		return 124, true
	}
	return result.ExitCode, true
}
