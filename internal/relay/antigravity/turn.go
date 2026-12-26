package antigravity

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
)

var (
	errResumeUnavailable = errors.New("original Antigravity conversation unavailable")
	errModelRequired     = errors.New("model family required while a family is on hold")
	errTurnUncertain     = errors.New("Antigravity turn outcome is uncertain")
)

// Each stream owns a single session. Local commands may switch accounts
// between turns, including before the first prompt of a resumed conversation.
type workerTurns struct {
	catalog                  Selector
	session                  worker.Session
	workspace, model, family string
	stream                   bool
	frontendSession, request string
	journal                  workerTurnJournal
	journalStarted           bool
	bindErr                  error
	expectedID               string
	target                   manager.WorkerTarget
	active                   atomic.Int32
	lastUsed                 atomic.Int64
}

type workerTurnJournal interface {
	BeginWorkerTurn(context.Context, string, string, manager.WorkerTarget) error
	CompleteWorkerTurn(context.Context, string, string, string) error
	AbortWorkerTurn(context.Context, string, string) error
	AcknowledgeWorkerTurn(context.Context, string) error
}

func newWorkerTurns(ctx context.Context, m Selector, workspace, model, conversation, frontendSession string, stream bool) *workerTurns {
	t := &workerTurns{catalog: m, workspace: workspace, model: model, family: antigravity.ModelFamily(model), frontendSession: frontendSession}
	t.stream = stream
	if journal, ok := m.(workerTurnJournal); ok && frontendSession != "" {
		t.journal = journal
	}
	t.session.Root, t.session.Select = m.Root(), t.selectWorker
	if conversation != "" {
		// An unavailable original must never be rebound to another profile.
		// Still allow local commands to inspect or change the selection.
		if err := t.session.BindConversation(ctx, conversation, m.WorkerHistoryHome); err != nil {
			t.bindErr = errResumeUnavailable
		}
	}
	return t
}

func (t *workerTurns) runStream(ctx context.Context, prompt, request string, sink worker.EventSink) (worker.Result, error) {
	if t.bindErr != nil {
		return worker.Result{}, t.bindErr
	}
	t.request, t.journalStarted = request, false
	// Changing the selection requires the exclusive switch lock. Do it
	// before Session.Turn takes its shared lock and verifies the target.
	id, err := waitForProfile(ctx, func(ctx context.Context) (string, error) {
		return t.catalog.PrepareWorkerTurn(ctx, t.family)
	})
	if err != nil {
		return worker.Result{}, err
	}
	t.expectedID = id
	t.target = manager.WorkerTarget{}
	result, err := t.session.TurnStream(ctx, prompt, sink)
	if t.target.ID != "" && ctx.Err() == nil {
		// The turn lock is released. A stale or rejected report must
		// never hide the original failure or cause a prompt replay.
		t.report(ctx, err)
	}
	if t.journalStarted {
		if err != nil {
			if preDeliveryWorkerError(err) {
				_ = t.journal.AbortWorkerTurn(ctx, t.frontendSession, t.request)
				t.journalStarted = false
				return worker.Result{}, err
			}
			return worker.Result{}, errors.Join(err, errTurnUncertain)
		}
		if err := t.journal.CompleteWorkerTurn(ctx, t.frontendSession, t.request, result.Conversation); err != nil {
			return worker.Result{}, err
		}
	}
	return result, err
}

func preDeliveryWorkerError(err error) bool {
	return errors.Is(err, worker.ErrWorkerStart) || errors.Is(err, worker.ErrHistory) ||
		errors.Is(err, worker.ErrConversationBusy)
}

func (t *workerTurns) acknowledge(ctx context.Context) string {
	if t.journal == nil {
		return "Turn acknowledgement is unavailable for this relay session."
	}
	if err := t.journal.AcknowledgeWorkerTurn(ctx, t.frontendSession); err != nil {
		if errors.Is(err, manager.ErrWorkerTurnMissing) {
			return "There is no unresolved Antigravity turn for this session."
		}
		return "Could not acknowledge the previous turn. Check the manager dashboard."
	}
	return "The previous uncertain turn was acknowledged. Send a new request when ready."
}

func (t *workerTurns) acknowledgeTurn(ctx context.Context) error {
	if t.journal == nil || !t.journalStarted {
		return nil
	}
	if err := t.journal.AcknowledgeWorkerTurn(ctx, t.frontendSession); err != nil {
		return err
	}
	t.journalStarted = false
	return nil
}

func (t *workerTurns) report(ctx context.Context, err error) {
	var issue *worker.TurnError
	switch {
	case err == nil && t.target.TrackRecovery:
		_ = t.catalog.ReportWorkerOutcome(ctx, t.target, "ok", 0)
	case t.family != "" && errors.Is(err, worker.ErrQuotaRejected):
		_ = t.catalog.ReportWorkerQuota(ctx, t.target)
	case errors.As(err, &issue):
		// A print timeout can quote the last failed attempt while AGY
		// was still retrying. Keep the code in the user's error, but
		// never count that intermediate attempt against the account.
		if issue.Partial {
			_ = t.catalog.ReportWorkerOutcome(ctx, t.target, "timeout", 0)
			return
		}
		switch issue.Health {
		case "auth_required", "auth_check":
			_ = t.catalog.ReportWorkerOutcome(ctx, t.target, "auth_check", issue.HTTPStatus)
		case "network_error", "timeout", "unavailable", "rate_limited", "forbidden", "verification_required":
			_ = t.catalog.ReportWorkerOutcome(ctx, t.target, issue.Health, issue.HTTPStatus)
		}
		// Request errors, unsupported models and capacity are independent
		// of account health. Don't count or probe them.
	case errors.Is(err, worker.ErrWorkerFailed):
		_ = t.catalog.ScheduleWorkerRecheck(ctx, t.target)
	}
}

func (t *workerTurns) selectWorker(ctx context.Context) (worker.Config, error) {
	target, err := waitForProfile(ctx, func(ctx context.Context) (manager.WorkerTarget, error) {
		return t.catalog.WorkerTargetForFamily(ctx, t.family)
	})
	if err != nil {
		return worker.Config{}, err
	}
	if t.family == "" && target.RequiresExplicitFamily {
		return worker.Config{}, errModelRequired
	}
	if target.ID != t.expectedID || t.family != "" && target.Family != t.family {
		return worker.Config{}, manager.ErrCandidateChanged
	}
	home := filepath.Join(target.Home, ".gemini")
	mapping, err := worker.ResolveHistory(home)
	if err != nil {
		return worker.Config{}, err
	}
	if t.journal != nil && t.request != "" && !t.journalStarted {
		if err := t.journal.BeginWorkerTurn(ctx, t.frontendSession, t.request, target); err != nil {
			return worker.Config{}, err
		}
		t.journalStarted = true
	}
	t.target = target
	protocol := "stream-json"
	if t.stream {
		protocol = "acp"
	}
	return worker.Config{
		CredentialVersion: target.CredentialVersion, Profile: target.ID, Activation: target.Activation,
		Home: home, History: mapping, Workspace: t.workspace, Model: t.model,
		Protocol: protocol,
	}, nil
}

// A scheduled check may be renewing the login. Only retry selection,
// never a turn that a worker may already have received.
func waitForProfile[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	for {
		v, err := read(ctx)
		if !errors.Is(err, manager.ErrProfileBusy) && !errors.Is(err, provider.ErrWorkerBusy) {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Only errors known to precede delivery can leave the frontend ready to
// accept a replacement turn. Do not expose raw process errors or paths.
func blockedTurn(err error) string {
	switch {
	case errors.Is(err, errResumeUnavailable):
		return "Cannot open this conversation. Select its original profile and reopen the chat. No prompt was sent."
	case errors.Is(err, errModelRequired):
		return "A model family is on hold. Specify a Gemini, Claude or GPT model with --model. No prompt was sent."
	case errors.Is(err, worker.ErrHistory):
		return "This conversation is unavailable in the selected profile. Switch back or open a new chat. No prompt was sent."
	case errors.Is(err, worker.ErrWorkerStart):
		return "Could not start the Antigravity worker. Check the CLI and workspace. No prompt was sent."
	case errors.Is(err, manager.ErrWorkerFamilyHeld):
		return "This model family is on hold. Choose another profile with //zai switch NAME. No prompt was sent."
	case errors.Is(err, manager.ErrWorkerLoginRequired):
		return "Re-login required. Sign in again in ZAI or use //zai switch NAME. No prompt was sent."
	case errors.Is(err, manager.ErrWorkerVerificationRequired):
		return "Google verification required. Verify the account and refresh it in ZAI or use //zai switch NAME. No prompt was sent."
	case errors.Is(err, manager.ErrWorkerTurnPending):
		return "A previous Antigravity turn may have executed tools but its result was not confirmed. Use `//zai acknowledge` after reviewing the conversation, then retry with a new request."
	case errors.Is(err, manager.ErrWorkerTurnDuplicate):
		return "This request ID was already processed. Send the prompt again with a new request_id only after checking the conversation."
	case errors.Is(err, errTurnUncertain):
		return "The Antigravity worker stopped after the prompt was sent. Its outcome is uncertain. Use `//zai acknowledge` after reviewing the conversation before retrying."
	case errors.Is(err, worker.ErrSwitchBusy), errors.Is(err, worker.ErrConversationBusy):
		return "Another worker is busy. Wait for it to finish and try again. No prompt was sent."
	case errors.Is(err, manager.ErrCandidateChanged):
		return "The selected profile or model family changed. Check //zai status before retrying. No prompt was sent."
	default:
		return ""
	}
}
