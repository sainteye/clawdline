package observability

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// daemonCapacityMeasures measures every row of the register's "daemon" area
// (capacity.AreaOf), one reading per row.
func (s *capacityState) daemonCapacityMeasures() map[string]func() capacity.Reading {
	rt := s.capacityRuntime
	out := map[string]func() capacity.Reading{
		capacity.BotShellCacheRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: readValue(rt.BotShell).Samples, Note: "latest account shell observation"}
		},
		capacity.BotShellCacheSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: int64(readValue(rt.BotShell).Age.Seconds()), Note: "age of the latest observation, checked on the next Bot launch"}
		},
		capacity.BotShellFishConfigEntries: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-directory fingerprint scan ceiling; no listing is retained"}
		},
		capacity.BotShellProbeBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: readValue(rt.BotShell).Bytes, Note: "captured byte count of the latest shell probe"}
		},
		capacity.BotShellProbeMilliseconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: readValue(rt.BotShell).Milliseconds, Note: "duration of the latest shell probe"}
		},
		"diagnostics.doctor_checks": s.owner.DoctorChecksReading,
		"diagnostics.doctor_history_rows": func() capacity.Reading {
			return s.owner.DoctorReading(false)
		},
		"diagnostics.doctor_history_bytes": func() capacity.Reading {
			return s.owner.DoctorReading(true)
		},
		"diagnostics.doctor_history_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, WindowSeconds: 259200, Note: "expired transitions are pruned on the next quota observation or report"}
		},
		"diagnostics.doctor_version_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-machine Doctor bound; exported reports state evidence coverage"}
		},
		"diagnostics.doctor_version_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-machine Doctor bound; exported reports state evidence coverage"}
		},
		"diagnostics.doctor_report_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-machine Doctor bound; exported reports state evidence coverage"}
		},
		capacity.DiagnosticsReportBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request bound on a page's diagnostic report; one report and its predecessor are kept"}
		},
		"diagnostics.doctor_description_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-machine Doctor bound; exported reports state evidence coverage"}
		},

		capacity.DeployHealthSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-deploy health guard; no retained wait"}
		},
		capacity.LogDaemon: func() capacity.Reading {
			w, ok := daemonLogs.Load(s.owner.dir)
			if !ok {
				return capacity.Unmeasured("this process writes its log to stderr, not to a file")
			}
			return w.(*logs.Writer).Reading()
		},
		"log.service_bytes":               noteReading("startup rotation threshold for Unix service.log to service.previous.log"),
		"diagnostics.reports_total_bytes": noteReading("combined byte budget for stored HTML reports under reports/; oldest removed first"),
		capacity.DevicesList:              readOrUnavailable(rt.Devices, "the device store is not configured"),
		capacity.PushSubscriptions:        readOrUnavailable(rt.PushSubscriptions, "configuration service unavailable"),
		capacity.DiagnosticsRouteStatKeys: readOrUnavailable(rt.RouteKeys, "route statistics are not configured"),
		capacity.DiagnosticsRouteLatencySamples: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-route ring"}
		},
		capacity.SettingsRequestBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.NotificationRulesRows: readOrUnavailable(rt.NotificationRules, "configuration service unavailable"),
		capacity.NotificationRuleLabel: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-rule admission guard; no retained buffer"}
		},
		capacity.NotificationRuleWait: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-rule delay guard; no retained buffer"}
		},
		capacity.AuditSecurity:    readOrUnavailable(rt.SecurityAudit, "the device store is not configured"),
		capacity.SSEScreenPending: readOrUnavailable(rt.ScreenStreams, "this server publishes no event stream"),
	}
	for _, e := range capacity.Register() {
		if strings.HasPrefix(e.Name, "diagnostics.api_") {
			name := strings.TrimPrefix(e.Name, "diagnostics.api_")
			out[e.Name] = func() capacity.Reading {
				rt := s.owner.performance()
				if rt == nil {
					_, err := os.Stat(filepath.Join(s.owner.dir, "api-performance", "history.sqlite"))
					if errors.Is(err, os.ErrNotExist) {
						return capacity.Reading{Known: true, Note: "monitoring has not started; no local history exists"}
					}
					return capacity.Unmeasured("owner-local API monitoring is not running")
				}
				n, known := rt.Usage(name)
				if !known {
					return capacity.Unmeasured("owner-local API storage is unavailable")
				}
				return capacity.Reading{Known: true, Used: n, Note: "owner-local operational aggregates; not uploaded"}
			}
			continue
		}
		if strings.HasPrefix(e.Name, "diagnostics.refusal_") {
			name := strings.TrimPrefix(e.Name, "diagnostics.refusal_")
			out[e.Name] = func() capacity.Reading {
				rt := s.owner.refusals()
				if rt == nil {
					_, err := os.Stat(filepath.Join(s.owner.dir, "refusal-metrics", "history.sqlite"))
					if errors.Is(err, os.ErrNotExist) {
						return capacity.Reading{Known: true, Note: "refusal tracking has not started; no local history exists"}
					}
					return capacity.Unmeasured("owner-local refusal tracking is not running")
				}
				n, known := rt.Usage(name)
				if !known {
					return capacity.Unmeasured("owner-local refusal storage is unavailable")
				}
				return capacity.Reading{Known: true, Used: n, Note: "owner-local refusal aggregates; not uploaded"}
			}
		}
	}
	return out
}
