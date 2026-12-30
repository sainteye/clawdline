package resourcesvc

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

type legacyUsageCache struct {
	mu      sync.Mutex
	entries map[string]legacyTaskMeasurement
}

type legacyCacheSig struct {
	path    string
	exists  bool
	modUnix int64
	size    int64
}

type legacyTaskMeasurement struct {
	state        model.State
	finishedUnix int64
	workModUnix  int64
	workSize     int64
	cacheTotal   int64
	largestCache int64
	caches       []legacyCacheSig
}

func (c *legacyUsageCache) get(id string) (legacyTaskMeasurement, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.entries[id]
	return m, ok
}

func (c *legacyUsageCache) put(id string, m legacyTaskMeasurement) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]legacyTaskMeasurement{}
	}
	c.entries[id] = m
}

func (c *legacyUsageCache) delete(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

func (c *legacyUsageCache) prune(seen map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.entries {
		if _, ok := seen[id]; !ok {
			delete(c.entries, id)
		}
	}
}

func statLegacyCacheSigs(caches []ledger.GoCache, expectedPath string) ([]legacyCacheSig, bool, error) {
	sigs := make([]legacyCacheSig, 0, len(caches))
	cacheable := true
	for _, cache := range caches {
		if cache.Path != expectedPath || !cache.Rebuildable {
			return nil, false, errors.New("resource_source_cache_unverified")
		}
		info, err := os.Lstat(cache.Path)
		if os.IsNotExist(err) {
			sigs = append(sigs, legacyCacheSig{path: cache.Path})
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			cacheable = false
			continue
		}
		sigs = append(sigs, legacyCacheSig{
			path:    cache.Path,
			exists:  true,
			modUnix: info.ModTime().UnixNano(),
			size:    info.Size(),
		})
	}
	return sigs, cacheable, nil
}

// Legacy ownership is counted without reclassifying or adopting any directory.
// Task work roots, their registered gate caches and raw callback logs are
// disjoint from task-resources-v1; cache bytes are subtracted from work once.
func (s *Service) LegacyUsage(ctx context.Context) (taskresource.Usage, error) {
	u := taskresource.Usage{Known: true}
	after := ""
	seen := map[string]struct{}{}
	add := func(dst *int64, n int64) error {
		if n < 0 || *dst > math.MaxInt64-n {
			return errors.New("resource_measurement_unknown")
		}
		*dst += n
		return nil
	}
	for {
		rows, next, err := s.store().Resources.TaskResourceSourcePage(ctx, after)
		if err != nil {
			return u, err
		}
		for _, row := range rows {
			r, err := s.source.DecodeTask(row.Record)
			if err != nil || r.ID != row.ID {
				return u, errors.New("resource_source_unknown")
			}
			dir := s.Tasks.Path(r.ID)
			if _, err := os.Lstat(dir); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return u, err
			}
			if !OwnedPath(TaskRoot(s.Tasks), r.Dir, r.ID) || filepath.Clean(r.Dir) != filepath.Clean(dir) {
				return u, errors.New("resource_source_path_unverified")
			}
			work := filepath.Join(dir, "work")
			workInfo, statErr := os.Lstat(work)
			var (
				workSize     int64
				cacheSize    int64
				largestCache int64
				usedCache    bool
			)
			terminalWork := r.State.Terminal() && !r.FinishedAt.IsZero() &&
				statErr == nil && workInfo.IsDir() && workInfo.Mode()&os.ModeSymlink == 0
			var (
				gateCaches []ledger.GoCache
				cacheSigs  []legacyCacheSig
				cacheable  bool
			)
			if terminalWork {
				seen[r.ID] = struct{}{}
				cacheable = true
				if r.Gate != nil {
					gateCaches, err = s.store().Resources.GoCachesByOwner(ctx, "task", r.ID)
					if err != nil {
						return u, err
					}
					cacheSigs, cacheable, err = statLegacyCacheSigs(gateCaches, s.GateScratch(r.ID).Cache)
					if err != nil {
						return u, err
					}
				}
				if cacheable {
					if cached, ok := s.legacyUsage.get(r.ID); ok &&
						cached.state == r.State &&
						cached.finishedUnix == r.FinishedAt.UnixNano() &&
						cached.workModUnix == workInfo.ModTime().UnixNano() &&
						slices.Equal(cached.caches, cacheSigs) {
						workSize = cached.workSize
						cacheSize = cached.cacheTotal
						largestCache = cached.largestCache
						usedCache = true
					}
				}
			} else if os.IsNotExist(statErr) {
				s.legacyUsage.delete(r.ID)
			}
			if !usedCache {
				workSize, err = s.FS.LegacySize(ctx, work)
				if os.IsNotExist(err) {
					workSize = 0
				} else if err != nil {
					return u, err
				}
				if r.Gate != nil && workSize > 0 {
					if gateCaches == nil {
						gateCaches, err = s.store().Resources.GoCachesByOwner(ctx, "task", r.ID)
						if err != nil {
							return u, err
						}
					}
					for _, cache := range gateCaches {
						if cache.Path != s.GateScratch(r.ID).Cache || !cache.Rebuildable {
							return u, errors.New("resource_source_cache_unverified")
						}
						n, err := s.FS.LegacySize(ctx, cache.Path)
						if os.IsNotExist(err) {
							continue
						} else if err != nil {
							return u, err
						}
						if err := add(&cacheSize, n); err != nil {
							return u, err
						}
						largestCache = max(largestCache, n)
					}
				}
				if cacheSize > workSize {
					return u, errors.New("resource_source_changed_during_measurement")
				}
				if terminalWork && cacheable {
					s.legacyUsage.put(r.ID, legacyTaskMeasurement{
						state:        r.State,
						finishedUnix: r.FinishedAt.UnixNano(),
						workModUnix:  workInfo.ModTime().UnixNano(),
						workSize:     workSize,
						cacheTotal:   cacheSize,
						largestCache: largestCache,
						caches:       cacheSigs,
					})
				}
			}
			if cacheSize > 0 {
				if err := add(&u.CacheTotal, cacheSize); err != nil {
					return u, err
				}
				u.LargestCache = max(u.LargestCache, largestCache)
			}
			if cacheSize > workSize {
				return u, errors.New("resource_source_changed_during_measurement")
			}
			if err := add(&u.ScratchTotal, workSize-cacheSize); err != nil {
				return u, err
			}
			if r.Callback != nil {
				n, err := s.FS.LegacySize(ctx, filepath.Join(dir, "output.log"))
				if os.IsNotExist(err) {
					continue
				} else if err != nil {
					return u, err
				}
				if err := add(&u.ScratchTotal, n); err != nil {
					return u, err
				}
			}
		}
		if next == "" {
			s.legacyUsage.prune(seen)
			return u, nil
		}
		after = next
	}
}

func (s *Service) PreservationDigest(ctx context.Context, id string) (string, error) {
	o, err := s.Owner(ctx, "task", id)
	if err != nil || !o.Complete || !o.OutputsSaved {
		return "", errors.New("outputs_unverified")
	}
	files, err := s.FS.Manifest(ctx, o.OutputRoot)
	if err != nil {
		return "", err
	}
	return evidenceDigest(struct{ Files, Evidence string }{files.Digest, o.EvidenceDigest}), nil
}
