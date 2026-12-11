package acpharness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/causely-oss/background-agents/causely-background-agent/internal/policy"

	acp "github.com/coder/acp-go-sdk"
	harnessruntime "github.com/kagent-dev/kagent/go/harness/runtime"
)

// runner drives one ACP agent process: one ACP session per Actor, which is
// kagent's model anyway (one Session, one Actor, one investigation).
type runner struct {
	logger  *slog.Logger
	backend Backend
	layout  Layout
	// env is the complete environment for the agent process. It is built
	// once at startup (PrepareProcessEnvironment plus the backend's own) so
	// bootstrap-only secrets such as KAGENT_TOKEN never reach the agent
	// or the commands it runs.
	env []string
	// turnLimit bounds one A2A turn (one investigation, or one sweep) given
	// its prompt. Zero means no limit. It is the main spend bound.
	turnLimit func(prompt string) time.Duration
	// model is the configured model, for attributing token usage.
	model Model
	// usage converts the agent's session-cumulative token counts into
	// per-turn counts for the turn span.
	usage usageMeter

	mu         sync.Mutex
	process    *exec.Cmd
	input      io.WriteCloser
	connection *acp.ClientSideConnection
	client     *acpClient
	sessionID  string
}

func newRunner(logger *slog.Logger, backend Backend, layout Layout, env []string, turnLimit func(string) time.Duration) *runner {
	if turnLimit == nil {
		turnLimit = func(string) time.Duration { return 0 }
	}
	return &runner{logger: logger, backend: backend, layout: layout, env: env, turnLimit: turnLimit}
}

func (r *runner) Check(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ensureConnected(ctx, "")
}

func (r *runner) Run(ctx context.Context, turn harnessruntime.Turn, sink harnessruntime.EventSink) (harnessruntime.Outcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensureConnected(ctx, turn.ContinuationID); err != nil {
		return harnessruntime.Outcome{}, err
	}
	if turn.ContinuationID == "" {
		if err := sink.SessionStarted(harnessruntime.SessionStarted{ContinuationID: r.sessionID}); err != nil {
			return harnessruntime.Outcome{}, err
		}
	}

	r.client.setSink(sink)
	defer r.client.setSink(nil)
	response, err := r.prompt(ctx, turn.Prompt)
	r.client.finishTurn(err)
	reportTurnUsage(ctx, sink, r.model, r.usage.turn(response.Usage))
	return harnessruntime.Outcome{}, err
}

func (r *runner) prompt(ctx context.Context, prompt string) (acp.PromptResponse, error) {
	promptCtx := ctx
	limit := r.turnLimit(prompt)
	if limit > 0 {
		var cancel context.CancelFunc
		promptCtx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	// On context expiry the ACP SDK sends session/cancel, so the agent stops
	// calling the model instead of running on unobserved.
	response, err := r.connection.Prompt(promptCtx, acp.PromptRequest{
		SessionId: acp.SessionId(r.sessionID),
		Prompt:    []acp.ContentBlock{acp.TextBlock(prompt)},
	})
	if err != nil {
		if ctx.Err() == nil && errors.Is(promptCtx.Err(), context.DeadlineExceeded) {
			return response, fmt.Errorf("%s turn exceeded %s (%s / %s) and was cancelled: %w", r.backend.Name(), limit, policy.EnvMaxTurnDuration, policy.EnvMaxSweepDuration, context.DeadlineExceeded)
		}
		return response, fmt.Errorf("prompt %s session %s: %w", r.backend.Name(), r.sessionID, err)
	}
	return response, nil
}

func (r *runner) ensureConnected(ctx context.Context, continuationID string) error {
	name := r.backend.Name()
	if r.connection != nil {
		select {
		case <-r.connection.Done():
			r.stopProcess()
		default:
			if continuationID == "" || continuationID == r.sessionID {
				return nil
			}
			return fmt.Errorf("%s runtime is bound to session %s, not %s", name, r.sessionID, continuationID)
		}
	}
	command := r.backend.Command()
	if len(command) == 0 {
		return fmt.Errorf("%s command is required", name)
	}

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = r.layout.Workspace
	cmd.Env = append(append([]string(nil), r.env...), "HOME="+r.layout.DataDir)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open %s stdin: %w", name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("open %s stdout: %w", name, err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("start %s ACP process: %w", name, err)
	}

	client := newACPClient(r.backend)
	client.steps.model = r.model
	connection := acp.NewClientSideConnection(client, stdin, stdout)
	connection.SetLogger(r.logger)
	if _, err := connection.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{},
	}); err != nil {
		stopCommand(cmd, stdin)
		return fmt.Errorf("initialize %s ACP connection: %w", name, err)
	}

	if continuationID == "" {
		session, err := connection.NewSession(ctx, acp.NewSessionRequest{Cwd: r.layout.Workspace, McpServers: []acp.McpServer{}})
		if err != nil {
			stopCommand(cmd, stdin)
			return fmt.Errorf("create %s ACP session: %w", name, err)
		}
		r.sessionID = string(session.SessionId)
	} else {
		if _, err := connection.LoadSession(ctx, acp.LoadSessionRequest{
			Cwd: r.layout.Workspace, SessionId: acp.SessionId(continuationID), McpServers: []acp.McpServer{},
		}); err != nil {
			stopCommand(cmd, stdin)
			return fmt.Errorf("load %s ACP session %s: %w", name, continuationID, err)
		}
		r.sessionID = continuationID
	}

	r.usage.reset()
	r.process = cmd
	r.input = stdin
	r.connection = connection
	r.client = client
	return nil
}

func (r *runner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopProcess()
}

func (r *runner) stopProcess() error {
	var err error
	if r.input != nil {
		err = r.input.Close()
	}
	if r.process != nil && r.process.Process != nil {
		if killErr := r.process.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) && err == nil {
			err = killErr
		}
		_ = r.process.Wait()
	}
	r.process = nil
	r.input = nil
	r.connection = nil
	r.client = nil
	r.sessionID = ""
	return err
}

func stopCommand(cmd *exec.Cmd, input io.Closer) {
	_ = input.Close()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}
