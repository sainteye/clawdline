package refusalmetrics

import "context"

// StoreCounts reports current storage consumption for the capacity register.
type StoreCounts struct {
	BucketRows int64
	RecentRows int64
	StoreBytes int64
}

// QueryResult carries the aggregated rows returned by a Store for one window.
type QueryResult struct {
	Totals         Totals
	TopPermissions []GroupRow
	TopErrors      []GroupRow
	TopCodes       []CodeRow
	Timeline       []TimelinePoint
	Recent         []RecentRow
}

// Store persists refusal buckets and recent rows and answers bounded window queries.
type Store interface {
	Counts(ctx context.Context) (StoreCounts, error)
	Flush(ctx context.Context, batch []Event, nowMS int64) (StoreCounts, error)
	Query(ctx context.Context, f Filter, startHourMS, endHourMS int64, topLimit int) (QueryResult, error)
	Close() error
}

// StoreOpener opens an owner-local Store under dir using the resolved capacity limits.
type StoreOpener func(dir string, limits map[string]int64) (Store, error)

// HourFloorMS aligns a Unix millisecond timestamp down to its UTC hour bucket.
func HourFloorMS(ms int64) int64 {
	const hourMS = 3600 * 1000
	if ms < 0 {
		return 0
	}
	return (ms / hourMS) * hourMS
}

func cloneLimits(limits map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(limits))
	for k, v := range limits {
		out[k] = v
	}
	return out
}

func (r *Runtime) applyCounts(c StoreCounts) {
	r.bucketRows.Store(c.BucketRows)
	r.recentRows.Store(c.RecentRows)
	r.storeBytes.Store(c.StoreBytes)
}

func (r *Runtime) executeQuery(ctx context.Context, st Store, f Filter) (Summary, error) {
	nowMS := r.now().UnixMilli()
	untilMS := nowMS
	endHourMS := HourFloorMS(untilMS)
	startHourMS := endHourMS - int64(f.Hours-1)*3600*1000
	if startHourMS < 0 {
		startHourMS = 0
	}

	res, err := st.Query(ctx, f, startHourMS, endHourMS, topLimit)
	if err != nil {
		return Summary{}, err
	}
	if res.Totals.BySource == nil {
		res.Totals.BySource = map[string]int64{SourceHTTP: 0, SourceBotTool: 0, SourceCloud: 0}
	}
	if res.TopPermissions == nil {
		res.TopPermissions = []GroupRow{}
	}
	if res.TopErrors == nil {
		res.TopErrors = []GroupRow{}
	}
	if res.TopCodes == nil {
		res.TopCodes = []CodeRow{}
	}
	if res.Timeline == nil {
		res.Timeline = []TimelinePoint{}
	}
	if res.Recent == nil {
		res.Recent = []RecentRow{}
	}

	return Summary{
		Schema:         1,
		GeneratedAtMS:  nowMS,
		FromMS:         startHourMS,
		UntilMS:        untilMS,
		Hours:          f.Hours,
		Build:          r.build,
		RetentionHours: int(r.limits["hours"] - 1),
		Dropped:        r.dropped.Load(),
		StorageState:   r.storeStateText(),
		StoreFailures:  r.storeFailures.Load(),
		Totals:         res.Totals,
		TopPermissions: res.TopPermissions,
		TopErrors:      res.TopErrors,
		TopCodes:       res.TopCodes,
		Timeline:       res.Timeline,
		Recent:         res.Recent,
	}, nil
}
