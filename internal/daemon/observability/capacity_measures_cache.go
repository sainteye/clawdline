package observability

import (
	"fmt"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// cacheCapacityMeasures measures every row of the register's "cache" area
// (capacity.AreaOf), one reading per row.
func (s *capacityState) cacheCapacityMeasures() map[string]func() capacity.Reading {
	rt := s.capacityRuntime
	inventory := readValue(rt.Inventory)
	readings := readValue(rt.InventoryReading)
	var host *transcript.Host
	if inventory != nil {
		host, _ = inventory.Identity.(*transcript.Host)
	}
	return map[string]func() capacity.Reading{
		"cache.model_catalog_models": func() capacity.Reading {
			entries := 0
			if rt.ModelCatalog != nil {
				entries, _, _ = rt.ModelCatalog()
			}
			return capacity.Reading{Known: true, Note: fmt.Sprintf("per-agent ceiling on catalog models; %d agents read so far, the rest of a longer answer is dropped", entries)}
		},
		"cache.model_catalog_refresh_seconds": func() capacity.Reading {
			var oldest int64
			var refreshing int
			if rt.ModelCatalog != nil {
				_, oldest, refreshing = rt.ModelCatalog()
			}
			return capacity.Reading{Known: true, Used: oldest, Note: fmt.Sprintf("age of the oldest agent answer served; %d discoveries queued or running", refreshing)}
		},
		"cache.model_catalog_retry_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "minimum wait after a failed agent discovery; the last good list is served meanwhile"}
		},
		"cache.model_catalog_probe_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "deadline for one agent discovery, one at a time on the machine, in the Bots discovery slot"}
		},
		"cache.model_name_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "longest launchable model name; a longer name is refused, never offered"}
		},
		"cache.transcript_delta_pages": func() capacity.Reading { return s.transcriptPages(true) },
		"cache.transcript_delta_bytes": func() capacity.Reading { return s.transcriptPages(false) },
		"cache.provider_quota":         s.owner.ProviderQuotas().Reading,
		"cache.provider_quota_response_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read ceiling on credential and provider response bytes; oversized data is refused"}
		},
		"cache.provider_quota_refresh_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "minimum interval between provider metadata reads; Retry-After can extend it"}
		},
		"cache.provider_quota_request_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request deadline for provider metadata; retried once only after a Grok sign-in renewal"}
		},
		"cache.provider_quota_renew_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "deadline for one run of the Grok CLI's own silent token refresh, inside the account's single flight and cooldown"}
		},
		"cache.claude_usage_refresh_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "minimum interval between asks of Claude Code for its plan usage; asked only when the status line has no fresh window"}
		},
		"cache.claude_usage_request_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "deadline for one ask of Claude Code, process start included; no retries"}
		},
		"cache.claude_usage_reply_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-ask ceiling on Claude Code output read; larger output is refused"}
		},
		capacity.CacheTranscriptTitles: func() capacity.Reading {
			if host == nil {
				return capacity.Unmeasured("this inventory does not keep conversation titles")
			}
			return host.Titles().Reading()
		},
		capacity.CacheSessionActivity: func() capacity.Reading {
			if host == nil {
				return capacity.Unmeasured("this inventory reads no session records")
			}
			return host.Movements().Reading()
		},
		capacity.CacheBackgroundAgents: readOrUnavailable(rt.BackgroundAgents, "this server keeps no background-work cache"),
		capacity.CacheSessionSkills:    readOrUnavailable(rt.SessionSkills, "configuration service unavailable"),
		capacity.CacheSessionLinks:     readOrUnavailable(rt.SessionLinks, "project links unavailable"),
		// The screens the session list holds, and the captures it has in
		// flight (internal/app/screen_held.go).
		// An inventory with no held screens is a known zero, not an
		// unmeasured row: it reads its terminals live, so it holds none and
		// has none in flight.
		capacity.CacheTerminalScreens: func() capacity.Reading {
			if inventory == nil || inventory.Held == nil {
				return capacity.Reading{Known: true, Note: "this inventory holds no screens"}
			}
			held, _ := inventory.Held.Reading()
			return held
		},
		capacity.CacheSessionInventory: func() capacity.Reading {
			if readings == nil {
				return capacity.Reading{Known: true, Note: "this server retains no inventory readings"}
			}
			return readings.RetentionReading()
		},
		capacity.CacheSourceAnswer: func() capacity.Reading {
			if readings == nil {
				return capacity.Reading{Known: true, Note: "this server keeps no source answers"}
			}
			return readings.AnswerReading()
		},
		capacity.CachePinnedRead: func() capacity.Reading {
			if readings == nil {
				return capacity.Reading{Known: true, Note: "this server checks every pinned read against a scan of its own"}
			}
			return readings.PinnedReading(time.Duration(httptransport.CapacityLimit(capacity.CachePinnedRead)) * time.Second)
		},
		capacity.CacheReclaimSummary: s.owner.ReclaimSummaryReading,
		// The plan-window readings held. Measuring counts the map; it takes no
		// reading, which would be this row measuring itself into existence.
		capacity.CacheAssistantQuota: s.owner.QuotaReader().Reading,
		capacity.CacheSessionExecutionMemo: func() capacity.Reading {
			var held int
			var skipped int64
			if rt.ExecutionMemo != nil {
				held, skipped = rt.ExecutionMemo()
			}
			return capacity.Reading{Known: true, Used: int64(held),
				Note: strconv.FormatInt(skipped, 10) + " unchanged scan(s) answered without a write"}
		},
		capacity.CacheImageThumbs: readOrUnavailable(rt.Thumbnails, "no Session media service is attached"),
	}
}

func (s *capacityState) transcriptPages(rows bool) capacity.Reading {
	if read := s.capacityRuntime.TranscriptPages; read != nil {
		return read(rows)
	}
	return capacity.Unmeasured("no transcript baseline cache is attached")
}
