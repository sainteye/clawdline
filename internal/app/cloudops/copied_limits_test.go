package cloudops

import (
	"github.com/sainteye/clawdline/internal/app"
	"sort"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectfiles"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/squadpack"
	"github.com/sainteye/clawdline/internal/domain/toollibrary"
	"github.com/sainteye/clawdline/internal/domain/voicework"
)

// copiedConstants is every Go constant a limit in the vocabulary table is a
// copy of, by the name the table's `copies` gives it. The generated decoders
// read the table's number; this is what keeps that number the constant's.
var copiedConstants = map[string]int64{
	"memory.RequestBodyLimit":                          memory.RequestBodyLimit,
	"memory.DescriptionByteLimit":                      memory.DescriptionByteLimit,
	"app.MaxSecretHandoffBytes":                        app.MaxSecretHandoffBytes,
	"projectassistant.MaxBotExtensions":                projectassistant.MaxBotExtensions,
	"projectassistant.MaxConfigurationOptions":         projectassistant.MaxConfigurationOptions,
	"projectassistant.MaxFallbackAgents":               projectassistant.MaxFallbackAgents,
	"capacity.MaximumBotActors":                        capacity.MaximumBotActors,
	"projectassistant.MaxRoutineEventNameBytes":        projectassistant.MaxRoutineEventNameBytes,
	"projectassistant.MaxRoutineEventFilters":          projectassistant.MaxRoutineEventFilters,
	"projectassistant.MaxRoutineEventFilterKeyBytes":   projectassistant.MaxRoutineEventFilterKeyBytes,
	"projectassistant.MaxRoutineEventFilterValueBytes": projectassistant.MaxRoutineEventFilterValueBytes,

	"projectassistant.MaxRoutineInstructionBytes":    projectassistant.MaxRoutineInstructionBytes,
	"projectassistant.MaxRoutineTimeoutSeconds":      projectassistant.MaxRoutineTimeoutSeconds,
	"projectassistant.MaxRoutineTriggers":            projectassistant.MaxRoutineTriggers,
	"projectassistant.MaxInputBytes":                 projectassistant.MaxInputBytes,
	"projectassistant.MaxNameRunes":                  projectassistant.MaxNameRunes,
	"voicework.MaxAutoContinue":                      voicework.MaxAutoContinue,
	"cloud.MaxSafeInteger":                           cloud.MaxSafeInteger,
	"projectassistant.MaxMessageBytes":               projectassistant.MaxMessageBytes,
	"projectassistant.MaxBackgroundThreads":          projectassistant.MaxBackgroundThreads,
	"projectassistant.MaxUserMessageBytes":           projectassistant.MaxUserMessageBytes,
	"projectassistant.MaxOutputBytes":                projectassistant.MaxOutputBytes,
	"projectassistant.MaxInstructionBytes":           projectassistant.MaxInstructionBytes,
	"projectassistant.MaxPageRows":                   projectassistant.MaxPageRows,
	"projectassistant.MaxTowerFloorProjectBytes":     projectassistant.MaxTowerFloorProjectBytes,
	"projectassistant.MaxSharedSettingsBodyBytes":    projectassistant.MaxSharedSettingsBodyBytes,
	"projectassistant.MaxCharterTextBytes":           projectassistant.MaxCharterTextBytes,
	"projectassistant.MaxCharterReasonBytes":         projectassistant.MaxCharterReasonBytes,
	"projectassistant.MaxCharterWorkflowStates":      projectassistant.MaxCharterWorkflowStates,
	"projectassistant.MaxCharterWorkflowTransitions": projectassistant.MaxCharterWorkflowTransitions,
	"projectassistant.MaxCharterWorkflowIDBytes":     projectassistant.MaxCharterWorkflowIDBytes,
	"projectassistant.MaxCharterWorkflowTitleBytes":  projectassistant.MaxCharterWorkflowTitleBytes,
	"projectassistant.MaxCharterWorkflowNoteBytes":   projectassistant.MaxCharterWorkflowNoteBytes,
	"projectassistant.MaxCharterRequestBytes":        projectassistant.MaxCharterRequestBytes,
	"projectassistant.MaxCharterBodyBytes":           projectassistant.MaxCharterBodyBytes,
	"projectassistant.MaxCharterPlaybookTextBytes":   projectassistant.MaxCharterPlaybookTextBytes,
	"projectassistant.MaxCharterPlaybookTitleBytes":  projectassistant.MaxCharterPlaybookTitleBytes,
	"projectassistant.MaxCharterPlaybookBots":        projectassistant.MaxCharterPlaybookBots,
	"projectassistant.MaxEventPageRows":              projectassistant.MaxEventPageRows,
	"projectassistant.MaxRoutinePreviewFieldBytes":   projectassistant.MaxRoutinePreviewFieldBytes,
	"projectassistant.MaxReadViewCursorBytes":        projectassistant.MaxReadViewCursorBytes,
	"browserbridge.MaxAuditRows":                     browserbridge.MaxAuditRows,
	"computerbridge.MaxSettingsBytes":                computerbridge.MaxSettingsBytes,
	"computerbridge.MaxAllowlistApps":                computerbridge.MaxAllowlistApps,
	"capacity.AntigravityConsentRequestBytesLimit":   capacity.AntigravityConsentRequestBytesLimit,
	"ViewerEventsBatchBytesLimit":                    ViewerEventsBatchBytesLimit,
	"SessionRowIDBytesLimit":                         SessionRowIDBytesLimit,
	"defaultModelsCloudBodyLimit":                    defaultModelsCloudBodyLimit,
	"copilotLiveCloudBodyLimit":                      copilotLiveCloudBodyLimit,
	"nextconfig.MaxVoiceVocabularyTerms":             nextconfig.MaxVoiceVocabularyTerms,
	"intentTextLimit":                                intentTextLimit,
	"projectSyncCloudBodyLimit":                      projectSyncCloudBodyLimit,
	"scheduleMaximumBytes":                           scheduleMaximumBytes,
	"snippetMaximumBytes":                            snippetMaximumBytes,
	"verificationCloudBodyLimit":                     verificationCloudBodyLimit,
	"verificationCriteriaMaximum-1":                  verificationCriteriaMaximum - 1,
	"voicePreviewEncodedBytes":                       voicePreviewEncodedBytes,
	"voiceRate":                                      voiceRate,
	"workV2CloudBodyLimit":                           workV2CloudBodyLimit,
	"workV2CloudImageBodyLimit":                      workV2CloudImageBodyLimit,
	"projectfiles.MaxWriteBytes":                     projectfiles.MaxWriteBytes,
	"squad.MaxSquadRequestBytes":                     squad.MaxSquadRequestBytes,
	"toollibrary.MaxRequestBytes":                    toollibrary.MaxRequestBytes,
	"squadpack.MaxRequestBytes":                      squadpack.MaxRequestBytes,
	"store.MaxSquadEventPageRows":                    store.MaxSquadEventPageRows,
	"store.MaxSquadEventConversationsBytes":          store.MaxSquadEventConversationsBytes,
	"store.MaxSquadSnapshotConversationsBytes":       store.MaxSquadSnapshotConversationsBytes,
}

// Every limit the table copies equals the constant it names, and every
// constant here is named by some row.
func TestCopiedLimitsAreTheirConstants(t *testing.T) {
	ops, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]int{}
	for _, row := range ops {
		fields := make([]string, 0, len(row.Decode.Fields))
		for field := range row.Decode.Fields {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			for _, c := range cloudvocab.CopiedLimits(field, row.Decode.Fields[field]) {
				named[c.Constant]++
				want, known := copiedConstants[c.Constant]
				if !known {
					t.Errorf("%s %s %s copies %s, which this test does not know", row.Op, c.Path, c.Limit, c.Constant)
					continue
				}
				if c.Value != want {
					t.Errorf("%s %s %s is %d, and %s is %d", row.Op, c.Path, c.Limit, c.Value, c.Constant, want)
				}
			}
		}
	}
	for constant := range copiedConstants {
		if named[constant] == 0 {
			t.Errorf("%s: no row copies it", constant)
		}
	}
}
