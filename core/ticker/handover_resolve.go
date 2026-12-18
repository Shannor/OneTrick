package ticker

import (
	"cmp"
	"fmt"
	"oneTrick/core/domain"
)

type HandoverTargetPlan struct {
	Result              PrepareHandoverTargetResult
	CreateTarget        bool
	ClearSourceStaged   bool
	UpdatedSourceStaged *domain.StagedHandover
}

type HandoverSourcePlan struct {
	Result            FinalizeHandoverSourceResult
	DeleteSource      bool
	CompleteSource    bool
	ClearSourceStaged bool
	PersistSummary    *domain.SessionSummary
}

func ResolveStagedHandover(meta domain.SessionWithMeta, staged *domain.StagedHandover) (*domain.StagedHandover, bool) {
	if staged == nil || !meta.Session.IsPending() {
		return nil, meta.StagedHandover != nil
	}
	next := *staged
	if next.TargetSessionID == "" && meta.StagedHandover != nil && meta.StagedHandover.CharacterID == next.CharacterID {
		next.TargetSessionID = meta.StagedHandover.TargetSessionID
	}
	return &next, true
}

func CanPrepareHandoverTarget(source *domain.SessionWithMeta, expectedCharacterID string) bool {
	if source == nil || !source.Session.IsPending() {
		return false
	}
	if source.StagedHandover != nil &&
		expectedCharacterID != "" &&
		source.StagedHandover.CharacterID != "" &&
		source.StagedHandover.CharacterID != expectedCharacterID {
		return false
	}
	return true
}

func CanResumeHandoverTarget(target *domain.Session, expectedKey domain.SessionKey) bool {
	return target != nil &&
		target.Key() == expectedKey &&
		(target.IsPending() || len(target.AggregateIDs) > 0)
}

func ResolveHandoverTarget(
	input PrepareHandoverTargetInput,
	newTargetID string,
	source *domain.SessionWithMeta,
	savedTarget *domain.Session,
	activeOnTarget *domain.Session,
) HandoverTargetPlan {
	if source == nil {
		return HandoverTargetPlan{
			Result: PrepareHandoverTargetResult{Status: HandoverTargetSourceInactive},
		}
	}
	if !source.Session.IsPending() {
		return HandoverTargetPlan{
			Result: PrepareHandoverTargetResult{
				Status: HandoverTargetSourceInactive,
				Source: source.Session,
			},
			ClearSourceStaged: source.StagedHandover != nil,
		}
	}
	if !CanPrepareHandoverTarget(source, input.ExpectedStagedCharacter) {
		return HandoverTargetPlan{
			Result: PrepareHandoverTargetResult{
				Status: HandoverTargetSourceInactive,
				Source: source.Session,
			},
		}
	}

	targetKey := input.TargetDraft.Key()
	if CanResumeHandoverTarget(savedTarget, targetKey) {
		return HandoverTargetPlan{
			Result: PrepareHandoverTargetResult{
				Status: HandoverTargetResumed,
				Target: *savedTarget,
				Source: source.Session,
			},
		}
	}

	savedTargetID := source.StagedTargetSessionID()
	if activeOnTarget != nil && activeOnTarget.ID != "" {
		if savedTargetID != "" && activeOnTarget.ID == savedTargetID {
			return HandoverTargetPlan{
				Result: PrepareHandoverTargetResult{
					Status: HandoverTargetResumed,
					Target: *activeOnTarget,
					Source: source.Session,
				},
			}
		}
		return HandoverTargetPlan{
			Result: PrepareHandoverTargetResult{
				Status: HandoverTargetAlreadyActive,
				Target: *activeOnTarget,
				Source: source.Session,
			},
			ClearSourceStaged: source.StagedHandover != nil,
		}
	}

	candidate := input.TargetDraft
	candidate.ID = newTargetID
	candidate.AggregateIDs = candidate.NormalizedAggregateIDs()

	var staged domain.StagedHandover
	if source.StagedHandover != nil {
		staged = *source.StagedHandover
	}
	staged.CharacterID = cmp.Or(staged.CharacterID, input.ExpectedStagedCharacter, candidate.CharacterID)
	if staged.DetectedAt.IsZero() {
		staged.DetectedAt = candidate.StartedAt
	}
	if staged.LastSnapshotID == "" && input.InitialSnapshot != nil && input.InitialSnapshot.SnapshotID != "" {
		staged.LastSnapshotID = input.InitialSnapshot.SnapshotID
		staged.LastSnapshotHash = input.InitialSnapshot.SnapshotHash
		staged.LastSnapshotRecordedAt = input.InitialSnapshot.RecordedAt
	}
	staged.TargetSessionID = candidate.ID

	return HandoverTargetPlan{
		Result: PrepareHandoverTargetResult{
			Status: HandoverTargetCreated,
			Target: candidate,
			Source: source.Session,
		},
		CreateTarget:        true,
		UpdatedSourceStaged: &staged,
	}
}

func ResolveHandoverSource(
	input FinalizeHandoverSourceInput,
	source *domain.SessionWithMeta,
) (HandoverSourcePlan, error) {
	if source == nil {
		return HandoverSourcePlan{
			Result: FinalizeHandoverSourceResult{Outcome: HandoverSourceMissing},
		}, nil
	}
	live := source.Session
	if !live.IsPending() {
		return HandoverSourcePlan{
			Result: FinalizeHandoverSourceResult{
				Outcome: HandoverSourceAlreadyComplete,
				Session: live,
			},
			ClearSourceStaged: source.StagedHandover != nil,
		}, nil
	}
	if err := validateSourceStagedHandover(input, source.StagedHandover); err != nil {
		return HandoverSourcePlan{}, err
	}

	if len(live.AggregateIDs) == 0 {
		return HandoverSourcePlan{
			Result: FinalizeHandoverSourceResult{
				Outcome: HandoverSourceDeleted,
				Session: live,
			},
			DeleteSource: true,
		}, nil
	}

	completedAt := input.CompletedAt
	if completedAt.IsZero() || completedAt.Before(live.StartedAt) {
		completedAt = live.StartedAt
	}
	completed, _ := live.Complete(completedAt)
	completed.CompletedBy = new(input.CompletedBy)

	var (
		persistSummary     *domain.SessionSummary
		summaryNeedsUpdate bool
	)
	if input.Summary != nil && input.ExpectedSummaryMatches == len(live.AggregateIDs) {
		persistSummary = new(*input.Summary)
		completed.Summary = persistSummary
	} else {
		summaryNeedsUpdate = true
	}

	return HandoverSourcePlan{
		Result: FinalizeHandoverSourceResult{
			Outcome:            HandoverSourceCompleted,
			Session:            completed,
			SummaryNeedsUpdate: summaryNeedsUpdate,
		},
		CompleteSource: true,
		PersistSummary: persistSummary,
	}, nil
}

func validateSourceStagedHandover(input FinalizeHandoverSourceInput, staged *domain.StagedHandover) error {
	if staged == nil {
		return nil
	}
	if input.ExpectedCharacterID != "" && staged.CharacterID != "" && staged.CharacterID != input.ExpectedCharacterID {
		return fmt.Errorf("source session %s staged handover character changed concurrently", input.SourceSessionID)
	}
	if input.TargetSessionID != "" && staged.TargetSessionID != "" && staged.TargetSessionID != input.TargetSessionID {
		return fmt.Errorf("source session %s staged handover target changed concurrently", input.SourceSessionID)
	}
	return nil
}
