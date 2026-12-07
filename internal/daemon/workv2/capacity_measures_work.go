package workv2

import (
	"context"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// WorkCapacityMeasures measures every row of the register's "work" area
// (capacity.AreaOf), one reading per row.
func (s *workCore) WorkCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		capacity.WorkOpen: func() capacity.Reading {
			n, err := s.runtime.Store.Work.Board.WorkOpenCount(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			v2, err := s.runtime.Store.Work.Items.WorkV2CapacityCounts(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: n + v2["open"]}
		},
		capacity.WorkPlanning: func() capacity.Reading {
			return s.workV2CapacityReading("planning")
		},
		capacity.WorkAssignments: func() capacity.Reading {
			return s.workV2CapacityReading("assignments")
		},
		capacity.WorkDocumentsPerItem: func() capacity.Reading {
			return s.workV2DocumentCapacityReading()
		},
		capacity.WorkImagesPerItem: func() capacity.Reading {
			return s.workV2CapacityReading("images_per_item")
		},
		capacity.WorkImageBytes: func() capacity.Reading {
			return s.workV2CapacityReading("image_bytes_max")
		},
		capacity.WorkImageBytesPerItem: func() capacity.Reading {
			return s.workV2CapacityReading("image_bytes_per_item")
		},
		capacity.WorkImageBytesTotal: func() capacity.Reading {
			return s.workV2CapacityReading("image_bytes_total")
		},
		capacity.WorkImageRequestBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.WorkStepsPerItem: func() capacity.Reading {
			return s.workV2CapacityReading("steps_per_item")
		},
		capacity.WorkRootLandingsPerItem: func() capacity.Reading {
			return s.workV2CapacityReading("root_landings_per_item")
		},
		capacity.WorkItemTitleBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.WorkItemDescriptionBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.WorkItemUserActionBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.WorkCompletionReasonBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.WorkRequestBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.WorkDigests: func() capacity.Reading {
			n, err := proposalstore.NewProposal(s.runtime.Store.DB()).DigestCount(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: n}
		},
		capacity.WorkCardDescriptionRunes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-card description preview; complete text remains on the one-item read"}
		},
		capacity.WorkImplementingStaleSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "quiet window before an executing Board item surfaces as stale; no retained buffer"}
		},
		capacity.WorkListPageRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer Board page; later rows remain behind next_cursor"}
		},
		capacity.WorkIssueSyncResponseBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer guard on GitHub replies; no retained buffer"}
		},
		capacity.WorkIssueSyncTokenFileBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read guard on the one GitHub token file"}
		},
		capacity.WorkIssueSyncDeviceSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-flow deadline; a new start issues a new code"}
		},
		capacity.WorkIssueSyncScanRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-create read window; no retained rows"}
		},
		capacity.WorkIssueSyncJiraResponse: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer guard on Jira replies; no retained buffer"}
		},
		capacity.WorkIssueSyncJiraCredential: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read guard on the one Jira credential file"}
		},
		capacity.WorkIssueSyncJiraProjects: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer picker page; no retained rows"}
		},
		capacity.WorkIssueSyncLinksPerPass: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-pass call budget; later links wait for the next pass"}
		},
		capacity.WorkIssueSyncRetrySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "longest wait between two attempts on one link"}
		},
	}
}
func (s *workCore) workV2CapacityReading(name string) capacity.Reading {
	counts, err := s.runtime.Store.Work.Items.WorkV2CapacityCounts(context.Background())
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	return capacity.Reading{Known: true, Used: counts[name]}
}

func (s *workCore) workV2DocumentCapacityReading() capacity.Reading {
	counts, err := s.runtime.Store.Work.Items.WorkV2CapacityCounts(context.Background())
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	r := capacity.Reading{Known: true, Used: counts["documents_per_item"]}
	for _, group := range []struct {
		closed bool
		count  int64
		label  string
	}{
		{false, r.Used, "Writable items at the document limit"},
		{true, counts["closed_documents_per_item"], "Closed items retained at the document limit"},
	} {
		if group.count < store.WorkV2DocumentLimit {
			continue
		}
		ids, err := s.runtime.Store.Work.Items.WorkV2ItemsAtDocumentLimit(context.Background(), group.closed)
		if err != nil {
			return capacity.Unmeasured(err.Error())
		}
		if len(ids) == 0 {
			continue
		}
		more := ""
		if len(ids) > 3 {
			ids, more = ids[:3], ", and more"
		}
		if r.Note != "" {
			r.Note += "; "
		}
		r.Note += group.label + ": " + strings.Join(ids, ", ") + more
	}
	if r.Used >= store.WorkV2DocumentLimit {
		r.Note += ". Revise an existing document or split distinct work into another item."
	}
	return r
}
