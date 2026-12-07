package projectsops

import "github.com/sainteye/clawdline/internal/domain/capacity"

func (s *Service) projectFilesLiveMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"projects.codegraph_service_roots": func() capacity.Reading {
			cg := s.codegraphBuilds()
			if cg == nil {
				return capacity.Unmeasured("codegraph port is not configured")
			}
			return capacity.Reading{Known: true, Used: cg.ServiceCount(), Note: "bounded local CodeGraph service; no query queue or paid backend"}
		},
		"projects.codegraph_build_jobs": func() capacity.Reading {
			cg := s.codegraphBuilds()
			if cg == nil {
				return capacity.Unmeasured("codegraph port is not configured")
			}
			_, held := cg.Counts()
			return capacity.Reading{Known: true, Used: held, Note: "held build statuses; terminal rows expire after the operation window on the next start"}
		},
		"projects.codegraph_build_workers": func() capacity.Reading {
			cg := s.codegraphBuilds()
			if cg == nil {
				return capacity.Unmeasured("codegraph port is not configured")
			}
			active, _ := cg.Counts()
			return capacity.Reading{Known: true, Used: active, Note: "one active machine-wide build; other roots are refused without a queue"}
		},
		"projects.ops_github_cache": func() capacity.Reading {
			opsPort := s.opsDocs()
			if opsPort == nil {
				return capacity.Unmeasured("ops docs port is not configured")
			}
			return capacity.Reading{Known: true, Used: int64(opsPort.Cached()), Note: "repository visibility answers kept for ten minutes; the oldest is forgotten first"}
		},
	}
}

// CacheCapacityMeasures reports Project-owned rows in the shared cache area.
func (s *Service) CacheCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		capacity.CacheGitNotRepo:         func() capacity.Reading { return s.gitNotRepos().AgeReading() },
		capacity.CacheGitNotRepoRows:     func() capacity.Reading { return s.gitNotRepos().RowsReading() },
		capacity.CacheSessionProjectKeys: s.projectKeys.Reading,
	}
}
