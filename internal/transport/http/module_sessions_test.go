package http_test

import (
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type unopenedTerminalHost struct{ ports.OwnedTerminals }

func init() {
	httptransport.RegisterTestSessionModule(func(dir string) httptransport.SessionModuleFixture {
		return sessions.New(sessions.Options{StateDir: dir, TerminalHost: unopenedTerminalHost{}})
	})
}

func mountSessions(t *testing.T, s *httptransport.Server) http.Handler {
	t.Helper()
	rt := httptransport.SessionRuntimeFor(s)
	// The combined fixture needs no host subprocess or private terminal socket.
	svc := sessions.New(sessions.Options{StateDir: t.TempDir(), TerminalHost: unopenedTerminalHost{}})
	svc.BindRuntime(rt)
	httptransport.WithRouteModule(svc)(s)
	httptransport.WithSessionService(svc)(s)
	httptransport.WithCapacityArea("iterm", svc.ITermCapacityMeasures)(s)
	httptransport.WithCapacityArea("terminal", svc.TerminalCapacityMeasures)(s)
	t.Cleanup(func() { _ = svc.Close() })
	return s.Handler()
}

func TestAnArchiveRetriedUnderItsKeyClosesOnce(t *testing.T) {
	httptransport.RunAnArchiveRetriedUnderItsKeyClosesOnce(t, mountSessions)
}
func TestAnArchiveNeedsAKeyASenderAndAConversation(t *testing.T) {
	httptransport.RunAnArchiveNeedsAKeyASenderAndAConversation(t, mountSessions)
}
func TestArchiveUsesTheSameCurrentCloseEvidenceAsClose(t *testing.T) {
	httptransport.RunArchiveUsesTheSameCurrentCloseEvidenceAsClose(t, mountSessions)
}
func TestAFullTerminalLaneLeavesAgentSessionsAlone(t *testing.T) {
	httptransport.RunAFullTerminalLaneLeavesAgentSessionsAlone(t, mountSessions)
}
func TestEverySessionRouteRefusesAnOrdinaryShell(t *testing.T) {
	httptransport.RunEverySessionRouteRefusesAnOrdinaryShell(t, mountSessions)
}
func TestAFailureThatMayHaveTypedIsFiled(t *testing.T) {
	httptransport.RunAFailureThatMayHaveTypedIsFiled(t, mountSessions)
}
func TestAnAnswerRetriedUnderItsKeyIsPressedOnce(t *testing.T) {
	httptransport.RunAnAnswerRetriedUnderItsKeyIsPressedOnce(t, mountSessions)
}
func TestTheKeyRouteRefusesAnAnswerForAnotherQuestion(t *testing.T) {
	httptransport.RunTheKeyRouteRefusesAnAnswerForAnotherQuestion(t, mountSessions)
}
func TestRemoteControlHTTPImagesAndPermissionUseDurableReceipts(t *testing.T) {
	httptransport.RunRemoteControlHTTPImagesAndPermissionUseDurableReceipts(t, mountSessions)
}
func TestOwnedPermissionUsesExistingHTTPKeyAuthorizationAndMenuWire(t *testing.T) {
	httptransport.RunOwnedPermissionUsesExistingHTTPKeyAuthorizationAndMenuWire(t, mountSessions)
}
func TestGrokPermissionUsesExistingAuthorizationAndNativeOffers(t *testing.T) {
	httptransport.RunGrokPermissionUsesExistingAuthorizationAndNativeOffers(t, mountSessions)
}
func TestCodexPromptSuggestionFollowsSettingsAndTheExactTurn(t *testing.T) {
	httptransport.RunCodexPromptSuggestionFollowsSettingsAndTheExactTurn(t, mountSessions)
}
func TestOwnedPromptSuggestionsUseCompletedTurnsAndHideCodexQuota(t *testing.T) {
	httptransport.RunOwnedPromptSuggestionsUseCompletedTurnsAndHideCodexQuota(t, mountSessions)
}
func TestSessionWritesAndReadsAvoidDuplicateScans(t *testing.T) {
	httptransport.RunSessionWritesAndReadsAvoidDuplicateScans(t, mountSessions)
}

func mountSessionCapacity(s *httptransport.Server, cfg config.Config) *sessions.Service {
	svc := sessions.New(sessions.Options{StateDir: cfg.Dir})
	svc.BindRuntime(httptransport.SessionRuntimeFor(s))
	httptransport.WithSessionService(svc)(s)
	httptransport.WithRouteModule(svc)(s)
	httptransport.WithCapacityArea("iterm", svc.ITermCapacityMeasures)(s)
	httptransport.WithCapacityArea("terminal", svc.TerminalCapacityMeasures)(s)
	return svc
}

func TestServeCloudReadEfficiency(t *testing.T) {
	httptransport.RunServeCloudReadEfficiency(t, mountSessions)
}
