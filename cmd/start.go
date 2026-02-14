package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	agentctx "github.com/user/t-agent/internal/context"
	"github.com/user/t-agent/internal/discovery"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/logpipe"
	"github.com/user/t-agent/internal/orchestrator"
	"github.com/user/t-agent/internal/registry"
	"github.com/user/t-agent/internal/tmux"
	"github.com/user/t-agent/internal/tui"
)

type startRuntime struct {
	runOrchestrator func(ctx context.Context) error
	runTUI          func(ctx context.Context) error
}

var (
	startSession    string
	startTitle      string
	startTarget     string
	startCWD        string
	startLogDir     string
	startRegistry   string
	startRequestDir string
)

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Launch the orchestrator and TUI dashboard",
	RunE: func(cmd *cobra.Command, args []string) error {
		runtime, err := newStartRuntime()
		if err != nil {
			return err
		}
		return runStart(cmd.Context(), cmd.OutOrStdout(), runtime)
	},
}

func init() {
	startCmd.Flags().StringVarP(&startSession, "session", "s", "", "tmux session name to monitor (empty = all)")
	startCmd.Flags().StringVar(&startTitle, "title", "T-Agent", "dashboard title")
	startCmd.Flags().StringVarP(&startTarget, "target", "t", ".", "tmux target pane/session for spawn operations (default: --session when set, else .)")
	startCmd.Flags().StringVar(&startCWD, "cwd", "", "default working directory for spawned panes")
	startCmd.Flags().StringVar(&startLogDir, "log-dir", "", "directory for raw/clean pane logs")
	startCmd.Flags().StringVar(&startRegistry, "registry", "", "registry file path (default ~/.t-agent/registry.json)")
	startCmd.Flags().StringVar(&startRequestDir, "request-dir", "", "spawn request directory (default ~/.t-agent/requests)")
	rootCmd.AddCommand(startCmd)
}

func newStartRuntime() (startRuntime, error) {
	tmuxClient := tmux.New()
	session := strings.TrimSpace(startSession)
	target := normalizeStartTarget(session, strings.TrimSpace(startTarget))

	discoverySvc, err := discovery.New(tmuxClient, discovery.Config{
		Session: session,
	})
	if err != nil {
		return startRuntime{}, err
	}

	logpipeMgr, err := logpipe.NewManager(tmuxClient, logpipe.Config{
		LogDir: strings.TrimSpace(startLogDir),
	})
	if err != nil {
		return startRuntime{}, err
	}

	registryStore, err := registry.New(registry.Config{
		Path:    strings.TrimSpace(startRegistry),
		Session: session,
	})
	if err != nil {
		return startRuntime{}, err
	}

	dispatcher, err := dispatch.New(tmuxClient, dispatch.Config{
		Target: target,
		CWD:    strings.TrimSpace(startCWD),
	})
	if err != nil {
		return startRuntime{}, err
	}

	requestWatcher, err := dispatch.NewRequestWatcher(dispatcher, dispatch.RequestWatcherConfig{
		RequestDir: strings.TrimSpace(startRequestDir),
	})
	if err != nil {
		return startRuntime{}, err
	}

	orch, err := orchestrator.New(orchestrator.Config{
		Discovery:      discoverySvc,
		Logpipe:        logpipeMgr,
		Registry:       registryStore,
		RequestWatcher: requestWatcher,
	})
	if err != nil {
		return startRuntime{}, err
	}

	sender, err := agentctx.NewSender(tmuxClient, orch, agentctx.Config{})
	if err != nil {
		return startRuntime{}, err
	}
	controller, err := tui.NewRuntimeController(tui.RuntimeControllerConfig{
		PaneOps:    tmuxClient,
		Dispatcher: dispatcher,
		Sender:     sender,
		Source:     orch,
	})
	if err != nil {
		return startRuntime{}, err
	}

	return startRuntime{
		runOrchestrator: orch.Run,
		runTUI: func(ctx context.Context) error {
			return tui.Run(ctx, tui.Config{
				Source:     orch,
				Controller: controller,
				Title:      strings.TrimSpace(startTitle),
			})
		},
	}, nil
}

func runStart(ctx context.Context, out io.Writer, runtime startRuntime) error {
	if runtime.runOrchestrator == nil {
		return fmt.Errorf("start: orchestrator runner is nil")
	}
	if runtime.runTUI == nil {
		return fmt.Errorf("start: tui runner is nil")
	}
	if out == nil {
		out = io.Discard
	}
	if ctx == nil {
		ctx = context.Background()
	}

	fmt.Fprintln(out, "t-agent: orchestrator starting...")

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	orchErrCh := make(chan error, 1)
	tuiErrCh := make(chan error, 1)

	go func() {
		orchErrCh <- runtime.runOrchestrator(runCtx)
	}()
	go func() {
		tuiErrCh <- runtime.runTUI(runCtx)
	}()

	var orchErr error
	var tuiErr error

	select {
	case orchErr = <-orchErrCh:
		cancel()
		tuiErr = <-tuiErrCh
	case tuiErr = <-tuiErrCh:
		cancel()
		orchErr = <-orchErrCh
	}

	if errors.Is(orchErr, context.Canceled) {
		orchErr = nil
	}
	if errors.Is(tuiErr, context.Canceled) {
		tuiErr = nil
	}
	if tuiErr != nil {
		return tuiErr
	}
	return orchErr
}

func normalizeStartTarget(session, target string) string {
	session = strings.TrimSpace(session)
	target = strings.TrimSpace(target)
	if target == "" || target == "." {
		if session != "" {
			return session
		}
		return "."
	}
	if session == "" {
		return target
	}
	if strings.HasPrefix(target, "%") || strings.HasPrefix(target, "@") {
		return target
	}
	targetSession, targetSuffix, hasSuffix := strings.Cut(target, ":")
	targetSession = strings.TrimSpace(targetSession)
	if targetSession == "" || targetSession == session {
		return target
	}
	if normalizeSessionAlias(targetSession) != normalizeSessionAlias(session) {
		return target
	}
	if hasSuffix {
		return session + ":" + targetSuffix
	}
	return session
}

func normalizeSessionAlias(session string) string {
	session = strings.TrimSpace(session)
	for {
		idx := strings.IndexAny(session, "-_")
		if idx <= 0 {
			return session
		}
		prefix := session[:idx]
		if strings.Trim(prefix, "0123456789") != "" {
			return session
		}
		session = session[idx+1:]
	}
}
