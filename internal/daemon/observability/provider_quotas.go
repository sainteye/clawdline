package observability

import (
	"context"
	"errors"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"math"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/grok"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/contract"
)

var grokResolver = sync.OnceValue(func() *antigravity.Resolver { return grok.NewResolver(grok.DefaultCandidates(), nil) })

// renewGrokSignIn runs the verified Grok CLI's own silent refresh. A busy or
// unreadable installation probe is unavailable, never an expired sign-in.
func renewGrokSignIn(ctx context.Context) error {
	installation := grokResolver().Snapshot(ctx)
	if installation.Reason == "provider_cli_busy" || installation.Reason == "provider_cli_unreadable" {
		return providerquota.ErrRenewalUnavailable
	}
	if !installation.Compatible || installation.Path == "" {
		return errors.New("grok CLI is not installed")
	}
	return grok.Renew(ctx, installation.Path)
}

func nativeGeminiWindows(reading *contract.SessionLimits) []providerquota.Window {
	windows := []providerquota.Window{}
	if reading == nil {
		return windows
	}
	for _, w := range reading.Windows {
		window := providerquota.Window{Name: w.Name, UsedPercent: w.UsedPercent}
		if w.ResetsAt != 0 {
			reset := w.ResetsAt
			window.ResetsAt = &reset
		}
		windows = append(windows, window)
	}
	return windows
}

// RecordNativeGeminiQuota records an Antigravity host's account quota reading.
func (s *Service) RecordNativeGeminiQuota(reading *contract.SessionLimits, err error) {
	problem := ""
	if err != nil {
		problem = "unavailable"
	}
	s.providerQuotaReader().RecordGemini(time.Now(), nativeGeminiWindows(reading), problem)
}

// ProviderQuotas is the account quota service behind /v1/provider-quotas.
func (s *Service) ProviderQuotas() *providerquota.Service { return s.providerQuotaReader() }

func (s *Service) providerQuotaReader() *providerquota.Service {
	s.providerQuotaOnce.Do(func() {
		if s.providerQuotaService == nil {
			home, _ := os.UserHomeDir()
			s.providerQuotaService = providerquota.New(home, s.QuotaReader())
			s.providerQuotaService.WithGrokRenewal(renewGrokSignIn)
			s.providerQuotaService.WithGeminiSource(func() func(context.Context) ([]providerquota.Window, string) {
				quota := s.geminiAccountQuota()
				if quota == nil {
					return nil
				}
				return func(ctx context.Context) ([]providerquota.Window, string) {
					reading, err := quota(ctx)
					if err != nil {
						return nil, "unavailable"
					}
					return nativeGeminiWindows(reading), ""
				}
			})
		}
	})
	return s.providerQuotaService
}

func (s *Service) providerQuotas(w http.ResponseWriter, r *http.Request) {
	s.serveProviderQuotas(w, r, httptransport.CanonicalPolicyPath(httptransport.RoutePath(r)) == "/v1/provider-quotas/refresh")
}

func (s *Service) providerQuotasRefresh(w http.ResponseWriter, r *http.Request) {
	s.serveProviderQuotas(w, r, true)
}

func (s *Service) serveProviderQuotas(w http.ResponseWriter, r *http.Request, refresh bool) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Provider quotas are read with GET.")
		return
	}
	now := time.Now()
	reader := s.providerQuotaReader()
	var snapshot providerquota.Snapshot
	if refresh {
		snapshot = reader.Refresh(now)
	} else {
		snapshot = reader.Snapshot(now)
	}
	s.recordDoctorQuota(snapshot)
	httptransport.WriteJSON(w, snapshot)
}

// Both full and summary Session Info read the responding machine's account
// cache. No browser-side provider cache can substitute another machine's row.
func (s *Service) GrokSessionLimits(now time.Time) *contract.SessionLimits {
	return providerQuotaLimits("Grok", s.providerQuotaReader().Grok(now), now)
}

// Gemini Session Info and summary share the same account quota service as the
// global footer, avoiding per-conversation drift or duplicate provider reads.
func (s *Service) GeminiSessionLimits(now time.Time) *contract.SessionLimits {
	return providerQuotaLimits("Gemini", s.providerQuotaReader().Gemini(now), now)
}

func grokLimits(row providerquota.Row, now time.Time) *contract.SessionLimits {
	return providerQuotaLimits("Grok", row, now)
}

func providerQuotaLimits(detail string, row providerquota.Row, now time.Time) *contract.SessionLimits {
	out := &contract.SessionLimits{Detail: detail, ReadAtMs: now.UnixMilli(), Windows: []contract.SessionLimitWindow{}, Stale: row.Stale || row.Problem != ""}
	if row.ObservedAt != nil {
		out.At = *row.ObservedAt
		age := max(int64(0), now.Unix()-out.At)
		fresh := int64(providerquota.RefreshSecondsLimit)
		out.AgeSeconds, out.FreshForSeconds = &age, &fresh
		out.Stale = out.Stale || age >= fresh
	}
	for _, w := range row.Windows {
		if math.IsNaN(w.UsedPercent) || math.IsInf(w.UsedPercent, 0) || w.UsedPercent < 0 || w.UsedPercent > 100 {
			continue
		}
		v := contract.SessionLimitWindow{Name: w.Name, UsedPercent: w.UsedPercent, Hit: w.UsedPercent >= 100}
		if w.ResetsAt != nil {
			v.ResetsAt = *w.ResetsAt
			if *w.ResetsAt <= now.Unix() {
				out.Stale = true
			}
		}
		out.Windows = append(out.Windows, v)
	}
	if len(out.Windows) == 0 {
		out.UnknownReason = contract.AssistantUnknownReasonNoReading
		if row.Problem == "not_signed_in" {
			out.UnknownReason = contract.AssistantUnknownReasonNoRecord
		}
	}
	return out
}
