package http

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/logs"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// daemonCapacityMeasures measures every row of the register's "daemon" area
// (capacity.AreaOf), one reading per row.
func (s *Server) daemonCapacityMeasures() map[string]func() capacity.Reading {
	out := map[string]func() capacity.Reading{
		capacity.BotShellCacheRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: s.botShellObservation().Samples, Note: "latest account shell observation"}
		},
		capacity.BotShellCacheSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: int64(s.botShellObservation().Age.Seconds()), Note: "age of the latest observation, checked on the next Bot launch"}
		},
		capacity.BotShellFishConfigEntries: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-directory fingerprint scan ceiling; no listing is retained"}
		},
		capacity.BotShellProbeBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: s.botShellObservation().Bytes, Note: "captured byte count of the latest shell probe"}
		},
		capacity.BotShellProbeMilliseconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: s.botShellObservation().Milliseconds, Note: "duration of the latest shell probe"}
		},
		"diagnostics.doctor_checks": func() capacity.Reading {
			var used int64
			if s.doctorBusy.Load() {
				used = 1
			}
			return capacity.Reading{Known: true, Used: used, Note: "active Doctor check"}
		},
		"diagnostics.doctor_history_rows": func() capacity.Reading {
			return s.doctorHistory().Reading(false)
		},
		"diagnostics.doctor_history_bytes": func() capacity.Reading {
			return s.doctorHistory().Reading(true)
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
			w, ok := daemonLogs.Load(s.cfg.Dir)
			if !ok {
				return capacity.Unmeasured("this process writes its log to stderr, not to a file")
			}
			return w.(*logs.Writer).Reading()
		},
		"log.service_bytes":               noteReading("startup rotation threshold for Unix service.log to service.previous.log"),
		"diagnostics.reports_total_bytes": noteReading("combined byte budget for stored HTML reports under reports/; oldest removed first"),
		capacity.DevicesList: func() capacity.Reading {
			g := s.gate()
			if g.files == nil {
				return capacity.Unmeasured(fmt.Sprint(g.err))
			}
			return g.files.DevicesReading()
		},
		capacity.PushSubscriptions: func() capacity.Reading {
			// Measuring does not make the push directory: a machine nobody
			// has asked to notify them holds no subscriptions, and that is a
			// known zero rather than a store opened to find out.
			if _, held := pushStores.Load(s.cfg.Dir); !held {
				_, err := os.Lstat(filepath.Join(s.cfg.Dir, adapterpush.DirName, adapterpush.SubscriptionsFile))
				if errors.Is(err, os.ErrNotExist) {
					return capacity.Reading{Known: true, Note: "nothing has subscribed on this machine"}
				}
			}
			store, err := s.push()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			reading := store.Reading()
			// A subscription made against Cloud's key can only be delivered
			// through Cloud, and a machine that is not signed in never falls
			// back to its own key, so it says here that it is holding rows it
			// cannot send to.
			if n := store.CloudSubscriptions(); n > 0 && s.pushCourier() == nil {
				reading.Note = fmt.Sprintf("%d subscription(s) made through Clawdline Cloud are undeliverable: this machine is not signed in to Cloud", n)
			}
			return reading
		},
		capacity.DiagnosticsRouteStatKeys: func() capacity.Reading { return s.routeStatsTable().keys() },
		capacity.DiagnosticsRouteLatencySamples: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-route ring"}
		},
		capacity.SettingsRequestBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.NotificationRulesRows: func() capacity.Reading {
			v, err := s.settingsFile().Read()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			rules, err := notificationRules(v)
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: int64(len(rules))}
		},
		capacity.NotificationRuleLabel: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-rule admission guard; no retained buffer"}
		},
		capacity.NotificationRuleWait: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-rule delay guard; no retained buffer"}
		},
		capacity.AuditSecurity: func() capacity.Reading {
			g := s.gate()
			if g.files == nil {
				return capacity.Unmeasured(fmt.Sprint(g.err))
			}
			return g.files.AuditReading()
		},
		capacity.SSEScreenPending: func() capacity.Reading {
			if s.screenBus == nil {
				return capacity.Unmeasured("this server publishes no event stream")
			}
			return s.screenBus.reading()
		},
	}
	for _, e := range capacity.Register() {
		if strings.HasPrefix(e.Name, "diagnostics.api_") {
			name := strings.TrimPrefix(e.Name, "diagnostics.api_")
			out[e.Name] = func() capacity.Reading {
				rt := s.routeStatsTable().performance.Load()
				if rt == nil {
					_, err := os.Stat(filepath.Join(s.cfg.Dir, "api-performance", "history.sqlite"))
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
				rt := s.routeStatsTable().refusals.Load()
				if rt == nil {
					_, err := os.Stat(filepath.Join(s.cfg.Dir, "refusal-metrics", "history.sqlite"))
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
