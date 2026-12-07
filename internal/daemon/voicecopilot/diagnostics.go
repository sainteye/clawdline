package voicecopilot

import "github.com/sainteye/clawdline/internal/domain/capacity"

// CapacityMeasures supplies live readings for the module's in-memory state and settings.
func (s *Service) CapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"voice.question_contexts":   s.questionAnalysisMeasure(false),
		"voice.question_concurrent": s.questionAnalysisMeasure(true),
		"voice.work_auto_continue":  s.voiceAutoContinueMeasure,
		"voice.vocabulary_terms":    s.voiceVocabularyTermsMeasure,
	}
}

func (s *Service) questionAnalysisMeasure(active bool) func() capacity.Reading {
	const note = "demand-only question analysis; source revision and conversation identity remain pinned"
	return func() capacity.Reading {
		s.questionAnalysis.Lock()
		defer s.questionAnalysis.Unlock()
		used := int64(len(s.questionAnalysis.contexts))
		if active {
			used = int64(s.questionAnalysis.active)
		}
		return capacity.Reading{Known: true, Used: used, Note: note}
	}
}

func (s *Service) voiceAutoContinueMeasure() capacity.Reading {
	settings, err := s.readCopilot()
	if err != nil {
		return capacity.Unmeasured("voice settings unavailable")
	}
	return capacity.Reading{Known: true, Used: int64(settings.Effective().WorkAutoContinue), Note: "configured automatic tasks per batch, default three; next batch requires approval; unrelated to concurrency or retained inbox size"}
}

func (s *Service) voiceVocabularyTermsMeasure() capacity.Reading {
	values, err := s.settingsFile().Read()
	if err != nil {
		return capacity.Unmeasured("the settings file cannot be read")
	}
	return capacity.Reading{Known: true, Used: int64(len(readVoiceOptions(values, true).custom))}
}
