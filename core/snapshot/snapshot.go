package snapshot

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/generator"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	GetEquippedBuild(ctx context.Context, owner domain.User, userID, characterID string) (EquippedBuild, error)
	Save(ctx context.Context, userID, membershipID, characterID string) (domain.CharacterSnapshot, error)
	SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts SessionCheckInOptions) (SessionCheckInResult, error)
	GetAllByCharacter(ctx context.Context, userID, characterID string, count, offset int) ([]domain.CharacterSnapshot, error)
	Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error)
	GetAll(ctx context.Context) ([]domain.CharacterSnapshot, error)
	ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
	Merge(ctx context.Context, userID, targetSnapshotID string, sourceSnapshotIDs []string) (domain.CharacterSnapshot, error)
	// RetryPendingRebinds completes pending aggregate link rebinding for a committed merge.
	RetryPendingRebinds(ctx context.Context, targetSnapshotID string) error
	Restore(ctx context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error)
	// MakePrimary returns the promoted snapshot alongside ErrMakePrimaryRebindFailed if rebinding fails after commit.
	MakePrimary(ctx context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error)
	FindBestFit(ctx context.Context, userID, characterID string, activityPeriod time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error)
	Update(ctx context.Context, userID, snapshotID string, input UpdateInput) (domain.CharacterSnapshot, error)
	SetFocus(ctx context.Context, userID, snapshotID string, isFocused bool) (domain.CharacterSnapshot, error)
	Delete(ctx context.Context, snapshotID, userID string) error
	BackfillSnapshotInfo(ctx context.Context) (BackfillResult, error)
}

type service struct {
	store        Store
	users        UserReader
	liveLoadout  LiveLoadoutReader
	aggregates   AggregateLinkUpdater
	itemManifest ItemDefinitionReader
}

var _ Service = (*service)(nil)

func NewService(
	store Store,
	users UserReader,
	liveLoadout LiveLoadoutReader,
	aggregates AggregateLinkUpdater,
	itemManifest ItemDefinitionReader,
) Service {
	return &service{
		store:        store,
		users:        users,
		liveLoadout:  liveLoadout,
		aggregates:   aggregates,
		itemManifest: itemManifest,
	}
}

func (s *service) create(ctx context.Context, userID string, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	if snap.Hash == "" {
		hash, err := snap.Loadout.Hash()
		if err != nil {
			return domain.CharacterSnapshot{}, err
		}
		snap.Hash = hash
	}

	clog.Group(ctx, "snapshotService.create").Fields(clog.Fields{
		"userId": userID,
		"hash":   snap.Hash,
	})

	lookupHashes := loadoutLookupHashes(snap.Loadout, snap.Hash)
	var existingSnapshot *domain.CharacterSnapshot
	for len(lookupHashes) > 0 {
		candidate, err := s.store.GetByHashes(ctx, lookupHashes)
		if err != nil {
			return domain.CharacterSnapshot{}, err
		}
		if candidate == nil {
			break
		}
		if candidate.Hash == snap.Hash || candidate.Loadout.SameWeaponTraitPerks(snap.Loadout) {
			existingSnapshot = candidate
			break
		}
		clog.Group(ctx, "snapshotService.create").Fields(clog.Fields{
			"skippedLegacySnapshotId": candidate.ID,
			"skippedLegacyReason":     "weapon_trait_mismatch",
		})
		index := slices.Index(lookupHashes, candidate.Hash)
		if index < 0 {
			break
		}
		lookupHashes = lookupHashes[index+1:]
	}
	if existingSnapshot != nil {
		if existingSnapshot.Hash != snap.Hash {
			clog.Group(ctx, "snapshotService.create").Set("matchedLegacyHash", true)
		}
		if existingSnapshot.IsArchived() {
			resolvedSnap, recorded, err := s.recordArchivedCheckIn(ctx, *existingSnapshot, snap.Loadout)
			if err != nil {
				return domain.CharacterSnapshot{}, err
			}
			if recorded {
				return resolvedSnap, nil
			}
			*existingSnapshot = resolvedSnap
		}

		if len(existingSnapshot.ArmorSetBonuses) == 0 && len(snap.ArmorSetBonuses) > 0 {
			if err := s.store.UpdateArmorSetBonuses(ctx, existingSnapshot.ID, snap.ArmorSetBonuses, time.Now()); err != nil {
				clog.Group(ctx, "snapshotService.create").Warning("armorSetBonusBackfillFailed", clog.Fields{
					"err": err.Error(),
				})
			} else {
				existingSnapshot.ArmorSetBonuses = slices.Clone(snap.ArmorSetBonuses)
				clog.Group(ctx, "snapshotService.create").Set("backfilledArmorSetBonuses", true)
			}
		}

		clog.Group(ctx, "snapshotService.create").Fields(clog.Fields{
			"snapshotId": existingSnapshot.ID,
			"isExisting": true,
		})
		return s.createHistoryEntry(ctx, *existingSnapshot, snap.Loadout)
	}

	snap.UserID = userID
	now := time.Now()
	snap.CreatedAt = now
	snap.UpdatedAt = now
	if snap.Name == "" {
		snap.Name = generator.PVPName()
	}
	created, err := s.store.Create(ctx, snap)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	clog.Group(ctx, "snapshotService.create").Fields(clog.Fields{
		"snapshotId": created.ID,
		"isExisting": false,
	})
	return s.createHistoryEntry(ctx, created, created.Loadout)
}

func (s *service) resolveAutoForwardTarget(ctx context.Context, group string, archived *domain.CharacterSnapshot) (*domain.CharacterSnapshot, error) {
	if archived == nil || !archived.IsArchived() {
		return nil, nil
	}
	targetID := archived.MergedIntoID
	targetSnap, err := s.readMergeTarget(ctx, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			clog.Group(ctx, group).Warning("snapshotMergeTargetMissing", clog.Fields{
				"archivedSnapshotId": archived.ID,
				"missingTargetId":    targetID,
			})
			_ = s.store.ClearMergeArchiveFields(ctx, archived.ID, time.Now())
			archived.MergedIntoID = ""
			archived.MergedAt = nil
			return nil, nil
		}
		return nil, err
	}
	if targetSnap.IsArchived() {
		return nil, nil
	}
	return &targetSnap, nil
}

func loadoutLookupHashes(loadout domain.Loadout, hash string) []string {
	hashes := []string{hash}
	if preTraitHash, err := loadout.PreTraitHash(); err == nil && preTraitHash != "" && !slices.Contains(hashes, preTraitHash) {
		hashes = append(hashes, preTraitHash)
	}
	if legacyHash, err := loadout.LegacyHash(); err == nil && legacyHash != "" && !slices.Contains(hashes, legacyHash) {
		hashes = append(hashes, legacyHash)
	}
	return hashes
}

func (s *service) readMergeTarget(ctx context.Context, targetID string) (domain.CharacterSnapshot, error) {
	target, err := s.store.Get(ctx, targetID)
	if err == nil && target.IsArchived() {
		// Follow one extra hop in case a merge chain was not flattened.
		return s.store.Get(ctx, target.MergedIntoID)
	}
	return target, err
}

const archivedHistoryPreservationWindow = 24 * time.Hour

func (s *service) recordArchivedCheckIn(ctx context.Context, existingSnapshot domain.CharacterSnapshot, capturedLoadout domain.Loadout) (domain.CharacterSnapshot, bool, error) {
	metaLoadout := capturedLoadout
	if len(metaLoadout) == 0 {
		metaLoadout = existingSnapshot.Loadout
	}
	for range maxSnapshotCASAttempts {
		targetSnap, err := s.resolveAutoForwardTarget(ctx, "snapshotService.create", &existingSnapshot)
		if err != nil {
			return domain.CharacterSnapshot{}, false, err
		}
		if targetSnap == nil {
			return existingSnapshot, false, nil
		}

		now := time.Now()
		history := domain.HistoryEntry{
			ParentID:    existingSnapshot.ID,
			UserID:      existingSnapshot.UserID,
			CharacterID: existingSnapshot.CharacterID,
			Timestamp:   now,
			Meta:        metaLoadout.HistoryMeta(),
		}
		historyID, err := s.store.CreateHistoryForArchived(ctx, history, targetSnap.ID, now)
		if err == nil {
			clog.Group(ctx, "snapshotService.create").Fields(clog.Fields{
				"snapshotId":        targetSnap.ID,
				"autoForwardedFrom": existingSnapshot.ID,
				"isExisting":        true,
			})
			clog.Group(ctx, "snapshotService.createHistoryEntry").Fields(clog.Fields{
				"snapshotId": existingSnapshot.ID,
				"historyId":  historyID,
			})
			return *targetSnap, true, nil
		}
		if !errors.Is(err, ErrRevisionConflict) {
			return domain.CharacterSnapshot{}, false, err
		}

		latest, getErr := s.store.Get(ctx, existingSnapshot.ID)
		if getErr != nil {
			return domain.CharacterSnapshot{}, false, getErr
		}
		existingSnapshot = latest
		if !existingSnapshot.IsArchived() {
			return existingSnapshot, false, nil
		}
	}
	return domain.CharacterSnapshot{}, false, ErrRevisionConflict
}

func (s *service) createHistoryEntry(ctx context.Context, og domain.CharacterSnapshot, capturedLoadout domain.Loadout) (domain.CharacterSnapshot, error) {
	metaLoadout := capturedLoadout
	if len(metaLoadout) == 0 {
		metaLoadout = og.Loadout
	}
	now := time.Now()
	history := domain.HistoryEntry{
		ParentID:    og.ID,
		UserID:      og.UserID,
		CharacterID: og.CharacterID,
		Timestamp:   now,
		Meta:        metaLoadout.HistoryMeta(),
	}
	historyID, err := s.store.CreateHistory(ctx, history, now)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	og.UpdatedAt = now
	clog.Group(ctx, "snapshotService.createHistoryEntry").Fields(clog.Fields{
		"snapshotId": og.ID,
		"historyId":  historyID,
	})
	return og, nil
}

func (s *service) GetAllByCharacter(ctx context.Context, userID, characterID string, count, offset int) ([]domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.getAllByCharacter").Fields(clog.Fields{
		"userId":      userID,
		"characterId": characterID,
		"count":       count,
		"offset":      offset,
	})
	allSnapshots, err := s.store.ListByCharacter(ctx, userID, characterID)
	if err != nil {
		return nil, err
	}

	snapshots := make([]domain.CharacterSnapshot, 0, len(allSnapshots))
	for _, snap := range allSnapshots {
		if !snap.IsArchived() {
			snapshots = append(snapshots, snap)
		}
	}

	slices.SortFunc(snapshots, func(a, b domain.CharacterSnapshot) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})

	if offset > 0 {
		if offset >= len(snapshots) {
			clog.Group(ctx, "snapshotService.getAllByCharacter").Set("returnedCount", 0)
			return []domain.CharacterSnapshot{}, nil
		}
		snapshots = snapshots[offset:]
	}

	if count > 0 && count < len(snapshots) {
		snapshots = snapshots[:count]
	}

	clog.Group(ctx, "snapshotService.getAllByCharacter").Set("returnedCount", len(snapshots))
	return snapshots, nil
}

func (s *service) Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.get").Set("snapshotId", snapshotID)
	return s.store.Get(ctx, snapshotID)
}

func (s *service) GetAll(ctx context.Context) ([]domain.CharacterSnapshot, error) {
	results, err := s.store.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	clog.Group(ctx, "snapshotService.getAll").Set("returnedCount", len(results))
	return results, nil
}

func (s *service) ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.listRecent").Set("limit", limit)
	results, err := s.store.ListRecent(ctx, limit)
	if err != nil {
		return nil, err
	}
	clog.Group(ctx, "snapshotService.listRecent").Set("returnedCount", len(results))
	return results, nil
}

func (s *service) GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.getByIds").Set("requestedCount", len(snapshotIDs))
	uniqueIDs := utils.UniqueNonZero(snapshotIDs)
	clog.Group(ctx, "snapshotService.getByIds").Set("uniqueCount", len(uniqueIDs))
	if len(uniqueIDs) == 0 {
		clog.Group(ctx, "snapshotService.getByIds").Set("returnedCount", 0)
		return []domain.CharacterSnapshot{}, nil
	}

	allResults, err := s.store.GetByIDs(ctx, uniqueIDs)
	if err != nil {
		return nil, err
	}
	clog.Group(ctx, "snapshotService.getByIds").Set("returnedCount", len(allResults))
	return allResults, nil
}

func (s *service) Update(ctx context.Context, userID, snapshotID string, input UpdateInput) (domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.update").Fields(clog.Fields{
		"userId":     userID,
		"snapshotId": snapshotID,
	})
	if userID == "" {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}
	snap, err := s.store.Get(ctx, snapshotID)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	if snap.UserID != userID {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}

	name := snap.Name
	if input.Name != "" {
		name = input.Name
	}
	description := snap.Description
	if input.HasDescription {
		description = input.Description
	}

	now := time.Now()
	if err := s.store.UpdateMetadata(ctx, snapshotID, name, description, now); err != nil {
		return domain.CharacterSnapshot{}, err
	}
	snap.Name = name
	snap.Description = description
	snap.UpdatedAt = now
	return snap, nil
}

const maxSnapshotCASAttempts = 8

func (s *service) SetFocus(ctx context.Context, userID, snapshotID string, isFocused bool) (domain.CharacterSnapshot, error) {
	userID = strings.TrimSpace(userID)
	snapshotID = strings.TrimSpace(snapshotID)
	clog.Group(ctx, "snapshotService.setFocus").Fields(clog.Fields{
		"userId":     userID,
		"snapshotId": snapshotID,
		"isFocused":  isFocused,
	})
	if userID == "" {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}
	if snapshotID == "" {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: snapshot id is required", ErrInvalidFocus)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for range maxSnapshotCASAttempts {
		meta, err := s.store.GetWithMeta(ctx, snapshotID)
		if err != nil {
			return domain.CharacterSnapshot{}, err
		}

		var (
			peers []domain.CharacterSnapshot
			guard *CharacterSnapshotSetGuard
		)
		if needsCharacterFocusCapCheck(meta.Snapshot, userID, isFocused) {
			peerMetas, err := s.store.ListByCharacterWithMeta(ctx, userID, meta.Snapshot.CharacterID)
			if err != nil {
				return domain.CharacterSnapshot{}, err
			}
			peers, guard = buildCharacterSnapshotGuard(userID, meta.Snapshot.CharacterID, peerMetas)
		}

		updated, changed, err := resolveFocusUpdate(meta.Snapshot, peers, userID, isFocused, MaxFocusedSnapshotsPerCharacter, now)
		if err != nil {
			return domain.CharacterSnapshot{}, err
		}
		if !changed {
			return updated, nil
		}

		err = s.store.UpdateFocusIfUnchanged(ctx, FocusWrite{
			SnapshotID: snapshotID,
			Revision:   meta.Revision,
			IsFocused:  updated.IsFocused,
			FocusedAt:  updated.FocusedAt,
			UpdatedAt:  updated.UpdatedAt,
		}, guard)
		if err == nil {
			return updated, nil
		}
		if errors.Is(err, ErrRevisionConflict) {
			continue
		}
		return domain.CharacterSnapshot{}, err
	}
	return domain.CharacterSnapshot{}, ErrRevisionConflict
}

func needsCharacterFocusCapCheck(snap domain.CharacterSnapshot, userID string, isFocused bool) bool {
	return isFocused && snap.UserID == userID && !snap.IsArchived() && (!snap.IsFocused || snap.FocusedAt == nil)
}

func buildCharacterSnapshotGuard(userID, characterID string, metas []domain.SnapshotWithMeta) ([]domain.CharacterSnapshot, *CharacterSnapshotSetGuard) {
	snaps := make([]domain.CharacterSnapshot, 0, len(metas))
	revisions := make(map[string]time.Time, len(metas))
	for _, m := range metas {
		snaps = append(snaps, m.Snapshot)
		revisions[m.Snapshot.ID] = m.Revision
	}
	return snaps, &CharacterSnapshotSetGuard{
		UserID:            userID,
		CharacterID:       characterID,
		ExpectedRevisions: revisions,
	}
}

type mergeCommitParams struct {
	userID     string
	mergedAt   time.Time
	maxFocused int
}

type mergeCommitPlan struct {
	target            domain.CharacterSnapshot
	mergedFromIDs     []string
	transferFocus     bool
	transferFocusedAt *time.Time
}

func resolveFocusUpdate(
	snap domain.CharacterSnapshot,
	characterSnaps []domain.CharacterSnapshot,
	userID string,
	isFocused bool,
	maxFocused int,
	now time.Time,
) (domain.CharacterSnapshot, bool, error) {
	if userID == "" || snap.UserID != userID {
		return domain.CharacterSnapshot{}, false, ErrUnauthorized
	}
	if isFocused {
		if snap.IsArchived() {
			return domain.CharacterSnapshot{}, false, fmt.Errorf("%w: %w", ErrInvalidFocus, ErrSnapshotArchived)
		}
		if snap.IsFocused && snap.FocusedAt != nil {
			return snap, false, nil
		}
		if countActiveFocusedExcluding(characterSnaps, snap.ID, nil) >= maxFocused {
			return domain.CharacterSnapshot{}, false, fmt.Errorf("%w: %w (max %d)", ErrInvalidFocus, ErrFocusLimitReached, maxFocused)
		}
		snap.IsFocused = true
		snap.FocusedAt = new(now)
		snap.UpdatedAt = now
		return snap, true, nil
	}
	if !snap.IsFocused && snap.FocusedAt == nil {
		return snap, false, nil
	}
	snap.IsFocused = false
	snap.FocusedAt = nil
	snap.UpdatedAt = now
	return snap, true, nil
}

func resolveMergeCommit(
	target domain.CharacterSnapshot,
	sources []domain.CharacterSnapshot,
	characterSnaps []domain.CharacterSnapshot,
	params mergeCommitParams,
) (mergeCommitPlan, error) {
	if err := validateMergeTarget(target, params.userID); err != nil {
		return mergeCommitPlan{}, err
	}

	sourceIDs := make([]string, 0, len(sources))
	mergedFromSeed := slices.Clone(target.MergedFromIDs)

	for _, src := range sources {
		if err := validateMergeSource(target, src, params.userID); err != nil {
			return mergeCommitPlan{}, err
		}
		sourceIDs = append(sourceIDs, src.ID)
		mergedFromSeed = append(mergedFromSeed, src.ID)
		for _, childID := range src.MergedFromIDs {
			if childID == "" || childID == target.ID {
				continue
			}
			mergedFromSeed = append(mergedFromSeed, childID)
		}
	}

	mergedFromIDs := utils.UniqueNonZero(mergedFromSeed)
	plan := mergeCommitPlan{
		mergedFromIDs: mergedFromIDs,
	}

	if transferAt, ok := resolveMergeFocusTransfer(target, sources, characterSnaps, sourceIDs, params.maxFocused, params.mergedAt); ok {
		target.IsFocused = true
		target.FocusedAt = transferAt
		plan.transferFocus = true
		plan.transferFocusedAt = transferAt
	}

	target.MergedFromIDs = mergedFromIDs
	target.UpdatedAt = params.mergedAt
	plan.target = target
	return plan, nil
}

func validateMergeTarget(target domain.CharacterSnapshot, userID string) error {
	if userID == "" || target.UserID != userID {
		return ErrUnauthorized
	}
	if target.IsArchived() {
		return fmt.Errorf("%w: target snapshot is already merged", ErrInvalidMerge)
	}
	return nil
}

func validateMergeSource(target, src domain.CharacterSnapshot, userID string) error {
	if src.UserID != userID {
		return ErrUnauthorized
	}
	if src.CharacterID != target.CharacterID {
		return fmt.Errorf("%w: snapshots must belong to the same character", ErrInvalidMerge)
	}
	if src.IsArchived() {
		return fmt.Errorf("%w: source snapshot %s is already merged", ErrInvalidMerge, src.ID)
	}
	if !target.CanMerge(src) {
		return fmt.Errorf("%w: snapshots do not share matching Kinetic, Energy, and Subclass items", ErrInvalidMerge)
	}
	return nil
}

func resolveMergeFocusTransfer(
	target domain.CharacterSnapshot,
	sources []domain.CharacterSnapshot,
	characterSnaps []domain.CharacterSnapshot,
	sourceIDs []string,
	maxFocused int,
	fallbackAt time.Time,
) (*time.Time, bool) {
	if target.IsFocused {
		return nil, false
	}
	anySourceFocused := false
	var earliestFocusedAt time.Time
	for _, src := range sources {
		if !src.IsActiveFocus() {
			continue
		}
		anySourceFocused = true
		if src.FocusedAt != nil && (earliestFocusedAt.IsZero() || src.FocusedAt.Before(earliestFocusedAt)) {
			earliestFocusedAt = *src.FocusedAt
		}
	}
	if !anySourceFocused {
		return nil, false
	}
	if countActiveFocusedExcluding(characterSnaps, target.ID, set.FromSlice(sourceIDs)) >= maxFocused {
		return nil, false
	}
	transferAt := fallbackAt
	if !earliestFocusedAt.IsZero() {
		transferAt = earliestFocusedAt
	}
	return new(transferAt), true
}

func countActiveFocusedExcluding(snapshots []domain.CharacterSnapshot, excludeID string, excludeSet *set.Set[string]) int {
	count := 0
	for _, snap := range snapshots {
		if snap.ID == excludeID || (excludeSet != nil && excludeSet.Contains(snap.ID)) {
			continue
		}
		if snap.IsActiveFocus() {
			count++
		}
	}
	return count
}

func (s *service) BackfillSnapshotInfo(ctx context.Context) (BackfillResult, error) {
	if s.itemManifest == nil {
		return BackfillResult{}, errors.New("item manifest reader not configured")
	}
	snapshots, err := s.store.ListAll(ctx)
	if err != nil {
		return BackfillResult{}, err
	}

	var rawHashes []int64
	for _, snap := range snapshots {
		for _, item := range snap.Loadout {
			rawHashes = append(rawHashes, item.ItemHash)
		}
	}
	uniqueHashes := utils.UniqueNonZero(rawHashes)
	var itemDefs map[int64]domain.ItemManifest
	if len(uniqueHashes) > 0 {
		itemDefs, err = s.itemManifest.GetItemsByIDs(ctx, uniqueHashes)
		if err != nil {
			return BackfillResult{}, err
		}
	}

	updated := 0
	failed := 0
	now := time.Now()
	_ = clog.LoopRollup(ctx, "snapshotService.backfillSnapshotItem", snapshots, func(iterCtx context.Context, _ int, snap domain.CharacterSnapshot) error {
		clog.Group(iterCtx, "snapshot").Set("snapshotId", snap.ID)
		if len(snap.Loadout) == 0 {
			return nil
		}
		updatedLoadout, itemFailures := snap.Loadout.WithManifestInfo(func(itemHash int64) (domain.ItemManifest, bool) {
			def, found := itemDefs[itemHash]
			return def, found
		})
		failed += itemFailures
		if err := s.store.UpdateLoadout(iterCtx, snap.ID, updatedLoadout, now); err != nil {
			failed++
			return err
		}
		updated++
		return nil
	})

	clog.Group(ctx, "snapshotService.backfillSnapshotInfo").Fields(clog.Fields{
		"totalSnapshots": len(snapshots),
		"updated":        updated,
		"failed":         failed,
	})
	if failed > 0 {
		clog.Group(ctx, "snapshotService.backfillSnapshotInfo").Warning("snapshotBackfillIncomplete", nil)
	}

	return BackfillResult{
		TotalSnapshots: len(snapshots),
		Updated:        updated,
		Failed:         failed,
	}, nil
}

func (s *service) FindBestFit(
	ctx context.Context,
	userID, characterID string,
	activityPeriod time.Time,
	weapons map[string]domain.WeaponMetrics,
) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
	minTime := activityPeriod.Add(-1 * time.Hour)
	maxTime := activityPeriod.Add(15 * time.Minute)

	histories, err := s.store.ListHistoriesInWindow(ctx, userID, characterID, minTime, maxTime)
	if err != nil {
		return nil, domain.SnapshotLink{}, err
	}

	bestFit, level, matched := domain.MatchBestFitHistory(histories, activityPeriod, weapons)
	if !matched {
		link := domain.SnapshotLink{
			CharacterID:      characterID,
			ConfidenceLevel:  level,
			ConfidenceSource: domain.ConfidenceSourceSystem,
			CreatedAt:        time.Now(),
		}
		clog.Group(ctx, "snapshotService.findBestFit").Fields(clog.Fields{
			"characterId":        characterID,
			"historiesEvaluated": len(histories),
			"confidenceLevel":    string(level),
		})
		return nil, link, nil
	}

	snap, err := s.store.Get(ctx, bestFit.ParentID)
	if err != nil {
		return nil, domain.SnapshotLink{}, err
	}
	meta := domain.SelectHistoryMeta(histories, bestFit, activityPeriod, weapons)
	snap = snap.WithHistoryMeta(meta)

	resolvedID := bestFit.ParentID
	originalSnapshotID := ""
	if snap.IsArchived() {
		targetSnap, err := s.resolveAutoForwardTarget(ctx, "snapshotService.findBestFit", &snap)
		if err != nil {
			return nil, domain.SnapshotLink{}, err
		}
		if targetSnap != nil {
			clog.Group(ctx, "snapshotService.findBestFit").Set("autoForwardedFromId", snap.ID)
			originalSnapshotID = bestFit.ParentID
			resolvedID = targetSnap.ID
		}
	}

	link := domain.SnapshotLink{
		CharacterID:        characterID,
		ConfidenceLevel:    level,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          time.Now(),
		SnapshotID:         resolvedID,
		OriginalSnapshotID: originalSnapshotID,
	}

	clog.Group(ctx, "snapshotService.findBestFit").Fields(clog.Fields{
		"characterId":        characterID,
		"historiesEvaluated": len(histories),
		"confidenceLevel":    string(level),
		"snapshotId":         resolvedID,
	})
	return &snap, link, nil
}

func (s *service) generateSnapshot(ctx context.Context, userID, membershipID, characterID string, membershipType int64, preloaded *domain.LiveProfile) (domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.generateSnapshot").Fields(clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
		"characterId":  characterID,
	})

	if membershipType == 0 {
		if s.users == nil {
			return domain.CharacterSnapshot{}, errors.New("user reader not configured")
		}
		u, err := s.users.GetUser(ctx, userID)
		if err != nil {
			return domain.CharacterSnapshot{}, fmt.Errorf("failed to fetch membership type: %w", err)
		}
		membershipType, _ = u.MembershipTypeFor(membershipID)
	}

	memID, err := strconv.ParseInt(membershipID, 10, 64)
	if err != nil {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: %w", ErrInvalidMembershipID, err)
	}

	if s.liveLoadout == nil {
		return domain.CharacterSnapshot{}, errors.New("live loadout reader not configured")
	}
	var live domain.LiveLoadout
	if preloaded != nil {
		if preloaded.MintedAt == nil {
			return domain.CharacterSnapshot{}, errors.New("failed to fetch timestamp for profile data")
		}
		live, err = s.liveLoadout.HydrateLiveLoadout(ctx, memID, membershipType, characterID, *preloaded)
	} else {
		live, err = s.liveLoadout.GetLiveLoadout(ctx, memID, membershipType, characterID)
	}
	if err != nil {
		return domain.CharacterSnapshot{}, fmt.Errorf("failed to fetch profile data: %w", err)
	}
	if live.MintedAt == nil {
		return domain.CharacterSnapshot{}, errors.New("failed to fetch timestamp for profile data")
	}

	snap := live.ToSnapshot(userID, characterID)
	clog.Group(ctx, "snapshotService.generateSnapshot").Set("loadoutCount", len(snap.Loadout))
	return snap, nil
}

func (s *service) Save(ctx context.Context, userID, membershipID, characterID string) (domain.CharacterSnapshot, error) {
	clog.Group(ctx, "snapshotService.save").Fields(clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
		"characterId":  characterID,
	})
	data, err := s.generateSnapshot(ctx, userID, membershipID, characterID, 0, nil)
	if err != nil {
		return domain.CharacterSnapshot{}, fmt.Errorf("failed to build data: %w", err)
	}
	saved, err := s.create(ctx, userID, data)
	if err != nil {
		return domain.CharacterSnapshot{}, fmt.Errorf("failed to create snapshot: %w", err)
	}
	if saved.ID != "" {
		clog.Group(ctx, "snapshotService.save").Set("snapshotId", saved.ID)
	}
	return saved, nil
}

func shouldThrottleCheckIn(opts SessionCheckInOptions, currentHash, currentMetaHash string, now time.Time) bool {
	if opts.HeartbeatInterval <= 0 || opts.LastSnapshotID == "" || opts.LastSnapshotHash == "" || opts.LastSnapshotRecordedAt.IsZero() {
		return false
	}
	if opts.LastSnapshotHash != currentHash || opts.LastSnapshotMetaHash != currentMetaHash {
		return false
	}
	elapsed := now.Sub(opts.LastSnapshotRecordedAt)
	return elapsed >= 0 && elapsed < opts.HeartbeatInterval
}

func (s *service) SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts SessionCheckInOptions) (SessionCheckInResult, error) {
	clog.Group(ctx, "snapshotService.saveSessionCheckIn").Fields(clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
		"characterId":  characterID,
	})
	data, err := s.generateSnapshot(ctx, userID, membershipID, characterID, opts.MembershipType, opts.LiveProfile)
	if err != nil {
		return SessionCheckInResult{}, fmt.Errorf("failed to build data: %w", err)
	}

	if opts.RequireEquippedGear && len(data.Loadout) == 0 {
		return SessionCheckInResult{}, errors.New("no equipped items to record")
	}

	hash, err := data.Loadout.Hash()
	if err != nil {
		return SessionCheckInResult{}, fmt.Errorf("failed to hash loadout: %w", err)
	}
	metaHash, err := data.Loadout.HistoryMeta().MetadataHash()
	if err != nil {
		return SessionCheckInResult{}, fmt.Errorf("failed to hash loadout metadata: %w", err)
	}
	data.Hash = hash

	now := time.Now()
	if shouldThrottleCheckIn(opts, hash, metaHash, now) {
		clog.Group(ctx, "snapshotService.saveSessionCheckIn").Fields(clog.Fields{
			"snapshotId":             opts.LastSnapshotID,
			"hash":                   hash,
			"historyRecorded":        false,
			"sinceLastRecordSeconds": int64(now.Sub(opts.LastSnapshotRecordedAt).Seconds()),
		})
		return SessionCheckInResult{
			SnapshotID:       opts.LastSnapshotID,
			SnapshotHash:     hash,
			SnapshotMetaHash: metaHash,
			HistoryRecorded:  false,
			RecordedAt:       opts.LastSnapshotRecordedAt,
		}, nil
	}

	saved, err := s.create(ctx, userID, data)
	if err != nil {
		return SessionCheckInResult{}, fmt.Errorf("failed to create snapshot: %w", err)
	}
	clog.Group(ctx, "snapshotService.saveSessionCheckIn").Fields(clog.Fields{
		"snapshotId":      saved.ID,
		"hash":            hash,
		"historyRecorded": true,
	})
	return SessionCheckInResult{
		SnapshotID:       saved.ID,
		SnapshotHash:     hash,
		SnapshotMetaHash: metaHash,
		HistoryRecorded:  true,
		RecordedAt:       now,
	}, nil
}

func (s *service) Merge(ctx context.Context, userID, targetSnapshotID string, sourceSnapshotIDs []string) (domain.CharacterSnapshot, error) {
	if userID == "" {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}
	if targetSnapshotID == "" {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: target snapshot ID cannot be empty", ErrInvalidMerge)
	}
	uniqueSources := utils.UniqueNonZero(sourceSnapshotIDs)
	if len(uniqueSources) == 0 {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: at least one source snapshot ID is required", ErrInvalidMerge)
	}
	if slices.Contains(uniqueSources, targetSnapshotID) {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: cannot merge snapshot with itself", ErrInvalidMerge)
	}

	clog.Group(ctx, "snapshotService.merge").Fields(clog.Fields{
		"userId":            userID,
		"targetSnapshotId":  targetSnapshotID,
		"sourceSnapshotIds": uniqueSources,
	})

	targetMeta, sourceMetas, err := s.loadAndValidateMergeInputs(ctx, userID, targetSnapshotID, uniqueSources)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	mergedTarget, focusTransferred, err := s.commitMergeWithRetry(ctx, userID, targetSnapshotID, uniqueSources, targetMeta, sourceMetas, now)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}

	totalUpdatedAggregates := 0
	if s.aggregates != nil {
		updated, err := s.retryPendingRebinds(ctx, targetSnapshotID)
		if err != nil {
			clog.Group(ctx, "snapshotService.merge").Warning("aggregateLinksRebindFailed", clog.Fields{
				"targetSnapshotId":  targetSnapshotID,
				"sourceSnapshotIds": mergedTarget.PendingRebindSourceIDs,
			})
			return domain.CharacterSnapshot{}, err
		}
		totalUpdatedAggregates = updated
		mergedTarget.PendingRebindSourceIDs = nil
	}

	clog.Group(ctx, "snapshotService.merge").Fields(clog.Fields{
		"targetSnapshotId":  targetSnapshotID,
		"mergedSources":     len(uniqueSources),
		"updatedAggregates": totalUpdatedAggregates,
		"focusTransferred":  focusTransferred,
	})

	return mergedTarget, nil
}

func (s *service) RetryPendingRebinds(ctx context.Context, targetSnapshotID string) error {
	_, err := s.retryPendingRebinds(ctx, targetSnapshotID)
	return err
}

func (s *service) retryPendingRebinds(ctx context.Context, targetSnapshotID string) (int, error) {
	totalUpdated := 0
	for range maxSnapshotCASAttempts {
		meta, err := s.store.GetWithMeta(ctx, targetSnapshotID)
		if err != nil {
			return totalUpdated, err
		}
		target := meta.Snapshot
		if len(target.PendingRebindSourceIDs) == 0 {
			return totalUpdated, nil
		}
		if s.aggregates == nil {
			return totalUpdated, errors.New("aggregate link updater is unavailable")
		}

		updated, err := s.aggregates.RebindSnapshotLinks(ctx, target.CharacterID, target.PendingRebindSourceIDs, targetSnapshotID)
		totalUpdated += updated
		if err != nil {
			return totalUpdated, err
		}
		// A newer merge may have added pending sources while rebinding was in progress.
		err = s.store.ClearPendingRebindsIfUnchanged(ctx, targetSnapshotID, meta.Revision)
		if !errors.Is(err, ErrRevisionConflict) {
			return totalUpdated, err
		}
	}
	return totalUpdated, ErrRevisionConflict
}

func (s *service) loadAndValidateMergeInputs(
	ctx context.Context,
	userID, targetSnapshotID string,
	sourceSnapshotIDs []string,
) (domain.SnapshotWithMeta, []domain.SnapshotWithMeta, error) {
	targetMeta, err := s.store.GetWithMeta(ctx, targetSnapshotID)
	if err != nil {
		return domain.SnapshotWithMeta{}, nil, err
	}
	if err := validateMergeTarget(targetMeta.Snapshot, userID); err != nil {
		return domain.SnapshotWithMeta{}, nil, err
	}

	fetchedSources, err := s.store.GetByIDsWithMeta(ctx, sourceSnapshotIDs)
	if err != nil {
		return domain.SnapshotWithMeta{}, nil, err
	}
	sourcesByID := make(map[string]domain.SnapshotWithMeta, len(fetchedSources))
	for _, srcMeta := range fetchedSources {
		sourcesByID[srcMeta.Snapshot.ID] = srcMeta
	}

	sourceMetas := make([]domain.SnapshotWithMeta, 0, len(sourceSnapshotIDs))
	for _, srcID := range sourceSnapshotIDs {
		srcMeta, ok := sourcesByID[srcID]
		if !ok {
			return domain.SnapshotWithMeta{}, nil, ErrNotFound
		}
		if err := validateMergeSource(targetMeta.Snapshot, srcMeta.Snapshot, userID); err != nil {
			return domain.SnapshotWithMeta{}, nil, err
		}
		sourceMetas = append(sourceMetas, srcMeta)
	}
	return targetMeta, sourceMetas, nil
}

func (s *service) commitMergeWithRetry(
	ctx context.Context,
	userID, targetSnapshotID string,
	sourceSnapshotIDs []string,
	targetMeta domain.SnapshotWithMeta,
	sourceMetas []domain.SnapshotWithMeta,
	mergedAt time.Time,
) (domain.CharacterSnapshot, bool, error) {
	for attempt := range maxSnapshotCASAttempts {
		if attempt > 0 {
			var err error
			targetMeta, sourceMetas, err = s.loadAndValidateMergeInputs(ctx, userID, targetSnapshotID, sourceSnapshotIDs)
			if err != nil {
				return domain.CharacterSnapshot{}, false, err
			}
		}

		sources := make([]domain.CharacterSnapshot, 0, len(sourceMetas))
		sourceRevisions := make([]SnapshotRevision, 0, len(sourceMetas))
		var candidateChildren []string
		anySourceFocused := false

		for _, srcMeta := range sourceMetas {
			src := srcMeta.Snapshot
			sources = append(sources, src)
			sourceRevisions = append(sourceRevisions, SnapshotRevision{
				ID:       src.ID,
				Revision: srcMeta.Revision,
			})
			if src.IsActiveFocus() {
				anySourceFocused = true
			}
			for _, childID := range src.MergedFromIDs {
				if childID != "" && childID != targetMeta.Snapshot.ID {
					candidateChildren = append(candidateChildren, childID)
				}
			}
		}

		var repointChildren []SnapshotRevision
		rebindIDs := slices.Clone(sourceSnapshotIDs)
		if uniqueChildren := utils.UniqueNonZero(candidateChildren); len(uniqueChildren) > 0 {
			childMetas, err := s.store.GetByIDsWithMeta(ctx, uniqueChildren)
			if err != nil {
				return domain.CharacterSnapshot{}, false, err
			}
			repointChildren = make([]SnapshotRevision, 0, len(childMetas))
			for _, cm := range childMetas {
				rebindIDs = append(rebindIDs, cm.Snapshot.ID)
				repointChildren = append(repointChildren, SnapshotRevision{
					ID:       cm.Snapshot.ID,
					Revision: cm.Revision,
				})
			}
		}

		var (
			peers []domain.CharacterSnapshot
			guard *CharacterSnapshotSetGuard
		)
		if anySourceFocused && !targetMeta.Snapshot.IsFocused && targetMeta.Snapshot.UserID == userID && !targetMeta.Snapshot.IsArchived() {
			peerMetas, err := s.store.ListByCharacterWithMeta(ctx, userID, targetMeta.Snapshot.CharacterID)
			if err != nil {
				return domain.CharacterSnapshot{}, false, err
			}
			peers, guard = buildCharacterSnapshotGuard(userID, targetMeta.Snapshot.CharacterID, peerMetas)
		}

		plan, err := resolveMergeCommit(targetMeta.Snapshot, sources, peers, mergeCommitParams{
			userID:     userID,
			mergedAt:   mergedAt,
			maxFocused: MaxFocusedSnapshotsPerCharacter,
		})
		if err != nil {
			return domain.CharacterSnapshot{}, false, err
		}

		plan.target.PendingRebindSourceIDs = utils.UnionNonZero(targetMeta.Snapshot.PendingRebindSourceIDs, rebindIDs)
		err = s.store.ApplyMergeBatch(ctx, MergeBatchWrite{
			TargetID:            targetMeta.Snapshot.ID,
			TargetRevision:      targetMeta.Revision,
			TargetMergedFromIDs: plan.mergedFromIDs,
			TargetSetFocus:      plan.transferFocus,
			TargetFocusedAt:     plan.transferFocusedAt,
			Sources:             sourceRevisions,
			RepointChildren:     repointChildren,
			MergedAt:            mergedAt,

			PendingRebindSourceIDs: plan.target.PendingRebindSourceIDs,
		}, guard)
		if err == nil {
			return plan.target, plan.transferFocus, nil
		}
		if errors.Is(err, ErrRevisionConflict) {
			continue
		}
		return domain.CharacterSnapshot{}, false, err
	}
	return domain.CharacterSnapshot{}, false, ErrRevisionConflict
}

func (s *service) Restore(ctx context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error) {
	userID = strings.TrimSpace(userID)
	snapshotID = strings.TrimSpace(snapshotID)
	clog.Group(ctx, "snapshotService.restore").Fields(clog.Fields{
		"userId":     userID,
		"snapshotId": snapshotID,
	})
	if userID == "" {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}
	if snapshotID == "" {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: snapshot id is required", ErrInvalidRestore)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	restored, targetIDs, err := s.commitRestoreWithRetry(ctx, userID, snapshotID, now)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}

	restoredAggregates := 0
	if s.aggregates != nil {
		// Rebind once by (characterID, restoredSnapshotID) regardless of which target
		// documents still exist so orphaned or concurrently moved links are recovered.
		updated, err := s.aggregates.RestoreSnapshotLinks(ctx, restored.CharacterID, snapshotID)
		if err != nil {
			clog.Group(ctx, "snapshotService.restore").Warning("aggregateLinksRestoreFailed", clog.Fields{
				"snapshotId":   snapshotID,
				"mergedIntoId": strings.Join(targetIDs, ","),
			})
			return domain.CharacterSnapshot{}, err
		}
		restoredAggregates = updated
	}

	clog.Group(ctx, "snapshotService.restore").Fields(clog.Fields{
		"restoredFromTargetIds": targetIDs,
		"restoredAggregates":    restoredAggregates,
	})
	return restored, nil
}

func (s *service) MakePrimary(ctx context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error) {
	userID = strings.TrimSpace(userID)
	snapshotID = strings.TrimSpace(snapshotID)
	clog.Group(ctx, "snapshotService.makePrimary").Fields(clog.Fields{
		"userId":     userID,
		"snapshotId": snapshotID,
	})
	if userID == "" {
		return domain.CharacterSnapshot{}, ErrUnauthorized
	}
	if snapshotID == "" {
		return domain.CharacterSnapshot{}, fmt.Errorf("%w: snapshot id is required", ErrInvalidRestore)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	promoted, oldPrimaryID, err := s.commitMakePrimaryWithRetry(ctx, userID, snapshotID, now)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}

	reboundAggregates := 0
	if s.aggregates != nil {
		updated, err := s.aggregates.RebindSnapshotLinksForMakePrimary(ctx, promoted.CharacterID, oldPrimaryID, promoted.ID)
		if err != nil {
			clog.Group(ctx, "snapshotService.makePrimary").Warning("aggregateLinksRebindFailed", clog.Fields{
				"oldPrimaryId": oldPrimaryID,
				"newPrimaryId": promoted.ID,
			})
			return promoted, fmt.Errorf("%w: %w", ErrMakePrimaryRebindFailed, err)
		}
		reboundAggregates = updated
	}

	clog.Group(ctx, "snapshotService.makePrimary").Fields(clog.Fields{
		"oldPrimaryId":      oldPrimaryID,
		"newPrimaryId":      promoted.ID,
		"reboundAggregates": reboundAggregates,
	})
	return promoted, nil
}

func (s *service) commitMakePrimaryWithRetry(
	ctx context.Context,
	userID, snapshotID string,
	updatedAt time.Time,
) (domain.CharacterSnapshot, string, error) {
	for range maxSnapshotCASAttempts {
		newMeta, err := s.store.GetWithMeta(ctx, snapshotID)
		if err != nil {
			return domain.CharacterSnapshot{}, "", err
		}
		if newMeta.Snapshot.UserID != userID {
			return domain.CharacterSnapshot{}, "", ErrUnauthorized
		}
		if !newMeta.Snapshot.IsArchived() {
			return domain.CharacterSnapshot{}, "", fmt.Errorf("%w: snapshot is not merged", ErrInvalidRestore)
		}

		oldPrimaryID := newMeta.Snapshot.MergedIntoID
		oldMeta, err := s.store.GetWithMeta(ctx, oldPrimaryID)
		if err != nil {
			return domain.CharacterSnapshot{}, "", err
		}
		if oldMeta.Snapshot.UserID != userID {
			return domain.CharacterSnapshot{}, "", ErrUnauthorized
		}
		if oldMeta.Snapshot.IsArchived() {
			return domain.CharacterSnapshot{}, "", fmt.Errorf("%w: merge target %s is archived", ErrInvalidRestore, oldMeta.Snapshot.ID)
		}
		if !newMeta.Snapshot.IsMakePrimaryEligible(oldMeta.Snapshot.ID, false) {
			return domain.CharacterSnapshot{}, "", fmt.Errorf("%w: snapshot is not eligible to become primary", ErrInvalidRestore)
		}

		relatedIDs := make([]string, 0, len(oldMeta.Snapshot.MergedFromIDs)+len(newMeta.Snapshot.MergedFromIDs))
		relatedIDs = append(relatedIDs, oldMeta.Snapshot.MergedFromIDs...)
		relatedIDs = append(relatedIDs, newMeta.Snapshot.MergedFromIDs...)
		relatedIDs = utils.UniqueNonZero(relatedIDs)
		relatedIDs = slices.DeleteFunc(relatedIDs, func(id string) bool {
			return id == oldMeta.Snapshot.ID || id == newMeta.Snapshot.ID
		})
		var siblingMetas []domain.SnapshotWithMeta
		if len(relatedIDs) > 0 {
			siblingMetas, err = s.store.GetByIDsWithMeta(ctx, relatedIDs)
			if err != nil {
				return domain.CharacterSnapshot{}, "", err
			}
		}
		siblingSnaps := make([]domain.CharacterSnapshot, 0, len(siblingMetas))
		metaByID := make(map[string]domain.SnapshotWithMeta, len(siblingMetas))
		for _, sm := range siblingMetas {
			siblingSnaps = append(siblingSnaps, sm.Snapshot)
			metaByID[sm.Snapshot.ID] = sm
		}

		plan, ok := domain.PlanMakePrimary(oldMeta.Snapshot, newMeta.Snapshot, siblingSnaps, updatedAt)
		if !ok {
			return domain.CharacterSnapshot{}, "", fmt.Errorf("%w: unable to plan make-primary swap", ErrInvalidRestore)
		}

		siblingWrites := make([]MakePrimarySiblingWrite, 0, len(plan.SiblingIDs))
		for _, sibID := range plan.SiblingIDs {
			sm, exists := metaByID[sibID]
			if !exists {
				continue
			}
			siblingWrites = append(siblingWrites, MakePrimarySiblingWrite{
				ID:       sibID,
				Revision: sm.Revision,
			})
		}

		batch := MakePrimaryBatchWrite{
			NewPrimaryID:       newMeta.Snapshot.ID,
			NewPrimaryRevision: newMeta.Revision,
			OldPrimaryID:       oldMeta.Snapshot.ID,
			OldPrimaryRevision: oldMeta.Revision,
			MergedFromIDs:      plan.NewPrimary.MergedFromIDs,
			TransferFocus:      oldMeta.Snapshot.IsActiveFocus(),
			FocusedAt:          oldMeta.Snapshot.ActiveFocusedAt(),
			Siblings:           siblingWrites,
			UpdatedAt:          updatedAt,
		}
		err = s.store.ApplyMakePrimaryBatch(ctx, batch)
		if err == nil {
			return plan.NewPrimary, oldMeta.Snapshot.ID, nil
		}
		if !errors.Is(err, ErrRevisionConflict) {
			return domain.CharacterSnapshot{}, "", err
		}
	}
	return domain.CharacterSnapshot{}, "", ErrRevisionConflict
}

type restoreInputs struct {
	source               domain.SnapshotWithMeta
	targets              []domain.SnapshotWithMeta
	reconcileDescendants []string
}

func (s *service) loadRestoreInputs(ctx context.Context, userID, snapshotID string) (restoreInputs, error) {
	sourceMeta, err := s.store.GetWithMeta(ctx, snapshotID)
	if err != nil {
		return restoreInputs{}, err
	}
	if sourceMeta.Snapshot.UserID != userID {
		return restoreInputs{}, ErrUnauthorized
	}
	if !sourceMeta.Snapshot.IsArchived() {
		return restoreInputs{}, fmt.Errorf("%w: snapshot is not merged", ErrInvalidRestore)
	}

	targetID := sourceMeta.Snapshot.MergedIntoID
	targetMeta, err := s.store.GetWithMeta(ctx, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			clog.Group(ctx, "snapshotService.restore").Warning("restoreMergeTargetMissing", clog.Fields{
				"snapshotId":      snapshotID,
				"missingTargetId": targetID,
			})
			return restoreInputs{source: sourceMeta}, nil
		}
		return restoreInputs{}, err
	}
	if targetMeta.Snapshot.UserID != userID {
		return restoreInputs{}, ErrUnauthorized
	}

	targets := []domain.SnapshotWithMeta{targetMeta}
	if targetMeta.Snapshot.IsArchived() {
		// Keep both B and C when a legacy merge chain (A -> B -> C) was not flattened
		// so stale mergedFromIds and stranded A-attributed matches on B are cleaned up too.
		nextID := targetMeta.Snapshot.MergedIntoID
		if nextID == snapshotID || nextID == targetMeta.Snapshot.ID {
			return restoreInputs{}, fmt.Errorf("%w: merge target chain contains a cycle", ErrInvalidRestore)
		}
		nextMeta, err := s.store.GetWithMeta(ctx, nextID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				clog.Group(ctx, "snapshotService.restore").Warning("restoreMergeTargetMissing", clog.Fields{
					"snapshotId":      snapshotID,
					"missingTargetId": nextID,
				})
				return restoreInputs{source: sourceMeta, targets: targets}, nil
			}
			return restoreInputs{}, err
		}
		if nextMeta.Snapshot.UserID != userID {
			return restoreInputs{}, ErrUnauthorized
		}
		if nextMeta.Snapshot.IsArchived() {
			return restoreInputs{}, fmt.Errorf("%w: merge target %s is archived", ErrInvalidRestore, nextMeta.Snapshot.ID)
		}
		targets = append(targets, nextMeta)
	}
	var reconcileDescendants []string
	if len(sourceMeta.Snapshot.MergedFromIDs) > 0 && len(targets) > 0 {
		childMetas, err := s.store.GetByIDsWithMeta(ctx, sourceMeta.Snapshot.MergedFromIDs)
		if err != nil {
			return restoreInputs{}, err
		}
		for _, cm := range childMetas {
			if cm.Snapshot.MergedIntoID == sourceMeta.Snapshot.ID {
				reconcileDescendants = append(reconcileDescendants, cm.Snapshot.ID)
			}
		}
	}
	return restoreInputs{
		source:               sourceMeta,
		targets:              targets,
		reconcileDescendants: reconcileDescendants,
	}, nil
}

func resolveRestoreCommit(
	source domain.CharacterSnapshot,
	targets []domain.SnapshotWithMeta,
	reconcileDescendants []string,
	updatedAt time.Time,
) (domain.CharacterSnapshot, []RestoreTargetWrite) {
	restored := source
	restored.MergedIntoID = ""
	restored.MergedAt = nil
	restored.UpdatedAt = updatedAt

	if len(targets) == 0 {
		return restored, nil
	}
	removeIDs := set.FromSlice(reconcileDescendants)
	removeIDs.Add(source.ID)
	writes := make([]RestoreTargetWrite, 0, len(targets))
	for _, targetMeta := range targets {
		remaining := make([]string, 0, len(targetMeta.Snapshot.MergedFromIDs))
		for _, id := range targetMeta.Snapshot.MergedFromIDs {
			if id == "" || removeIDs.Contains(id) {
				continue
			}
			remaining = append(remaining, id)
		}
		writes = append(writes, RestoreTargetWrite{
			ID:            targetMeta.Snapshot.ID,
			Revision:      targetMeta.Revision,
			MergedFromIDs: remaining,
		})
	}
	return restored, writes
}

func (b RestoreBatchWrite) Validate() error {
	if b.SourceID == "" {
		return ErrNotFound
	}
	if b.SourceRevision.IsZero() {
		return ErrRevisionConflict
	}
	for _, target := range b.Targets {
		if target.ID == "" || target.Revision.IsZero() {
			return ErrRevisionConflict
		}
	}
	return nil
}

func (b RestoreBatchWrite) ValidateSource(deleteFenced bool) error {
	if deleteFenced {
		return ErrNotFound
	}
	return nil
}

func (b RestoreBatchWrite) AffectedSnapshotIDs() []string {
	ids := make([]string, 0, 1+len(b.Targets))
	if b.SourceID != "" {
		ids = append(ids, b.SourceID)
	}
	for _, target := range b.Targets {
		if target.ID != "" {
			ids = append(ids, target.ID)
		}
	}
	return ids
}

type MakePrimarySiblingWrite struct {
	ID       string
	Revision time.Time
}

type MakePrimaryBatchWrite struct {
	NewPrimaryID       string
	NewPrimaryRevision time.Time
	OldPrimaryID       string
	OldPrimaryRevision time.Time
	MergedFromIDs      []string
	TransferFocus      bool
	FocusedAt          *time.Time
	Siblings           []MakePrimarySiblingWrite
	UpdatedAt          time.Time
}

func (b MakePrimaryBatchWrite) Validate() error {
	if b.NewPrimaryID == "" || b.OldPrimaryID == "" {
		return ErrNotFound
	}
	if b.NewPrimaryID == b.OldPrimaryID {
		return ErrRevisionConflict
	}
	if b.NewPrimaryRevision.IsZero() || b.OldPrimaryRevision.IsZero() {
		return ErrRevisionConflict
	}
	seen := set.FromSlice([]string{b.NewPrimaryID, b.OldPrimaryID})
	for _, sib := range b.Siblings {
		if sib.ID == "" || sib.Revision.IsZero() || seen.Contains(sib.ID) {
			return ErrRevisionConflict
		}
		seen.Add(sib.ID)
	}

	required := set.FromSlice([]string{b.OldPrimaryID})
	for _, sib := range b.Siblings {
		required.Add(sib.ID)
	}
	seenMerged := set.FromSlice([]string{b.NewPrimaryID})
	for _, id := range b.MergedFromIDs {
		if id == "" || seenMerged.Contains(id) {
			return ErrRevisionConflict
		}
		seenMerged.Add(id)
		required.Remove(id)
	}
	if required.Size() != 0 {
		return ErrRevisionConflict
	}
	return nil
}

func (b MakePrimaryBatchWrite) ValidateNewPrimary(deleteFenced bool) error {
	if deleteFenced {
		return ErrNotFound
	}
	return nil
}

func (b MakePrimaryBatchWrite) AffectedSnapshotIDs() []string {
	ids := make([]string, 0, 2+len(b.Siblings))
	if b.NewPrimaryID != "" {
		ids = append(ids, b.NewPrimaryID)
	}
	if b.OldPrimaryID != "" {
		ids = append(ids, b.OldPrimaryID)
	}
	for _, sib := range b.Siblings {
		if sib.ID != "" {
			ids = append(ids, sib.ID)
		}
	}
	return ids
}

func RestoreAggregateLinks(
	aggs []domain.Aggregate,
	characterID, restoredSnapshotID string,
	apply func(aggregateID string) (RestoreLinkStepResult, error),
) (int, error) {
	if characterID == "" || restoredSnapshotID == "" || apply == nil {
		return 0, nil
	}
	updated := 0
	for _, agg := range aggs {
		currentTargetID := agg.SnapshotLinks[characterID].SnapshotID
		if !agg.RestoreSnapshot(characterID, currentTargetID, restoredSnapshotID).Changed {
			continue
		}
		outcome, err := apply(agg.ID)
		if err != nil {
			return updated, fmt.Errorf("failed to restore snapshot link on aggregate %s: %w", agg.ID, err)
		}
		switch outcome {
		case RestoreLinkAggregateMissing:
			continue
		case RestoreLinkGuardRejected:
			return updated, nil
		case RestoreLinkUpdated:
			updated++
		}
	}
	return updated, nil
}

func (s *service) commitRestoreWithRetry(
	ctx context.Context,
	userID, snapshotID string,
	updatedAt time.Time,
) (domain.CharacterSnapshot, []string, error) {
	for range maxSnapshotCASAttempts {
		inputs, err := s.loadRestoreInputs(ctx, userID, snapshotID)
		if err != nil {
			return domain.CharacterSnapshot{}, nil, err
		}

		restored, targetWrites := resolveRestoreCommit(
			inputs.source.Snapshot,
			inputs.targets,
			inputs.reconcileDescendants,
			updatedAt,
		)
		batch := RestoreBatchWrite{
			SourceID:       inputs.source.Snapshot.ID,
			SourceRevision: inputs.source.Revision,
			Targets:        targetWrites,
			UpdatedAt:      updatedAt,
		}

		err = s.store.ApplyRestoreBatch(ctx, batch)
		if err == nil {
			targetIDs := make([]string, 0, len(targetWrites))
			for _, tw := range targetWrites {
				targetIDs = append(targetIDs, tw.ID)
			}
			return restored, targetIDs, nil
		}
		if errors.Is(err, ErrRevisionConflict) {
			continue
		}
		return domain.CharacterSnapshot{}, nil, err
	}
	return domain.CharacterSnapshot{}, nil, ErrRevisionConflict
}

func (s *service) Delete(ctx context.Context, snapshotID, userID string) error {
	clog.Group(ctx, "snapshotService.delete").Fields(clog.Fields{
		"snapshotId": snapshotID,
		"userId":     userID,
	})
	if strings.TrimSpace(userID) == "" {
		return ErrUnauthorized
	}
	snap, err := s.store.Get(ctx, snapshotID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			clog.Group(ctx, "snapshotService.delete").Warning("snapshotNotFound", nil)
			return ErrNotFound
		}
		return fmt.Errorf("failed to get snapshot: %w", err)
	}

	if snap.UserID != userID {
		clog.Group(ctx, "snapshotService.delete").Warning("snapshotDeletionUnauthorized", clog.Fields{
			"snapshotUserId": snap.UserID,
		})
		return ErrUnauthorized
	}

	now := time.Now()
	for _, srcID := range snap.MergedFromIDs {
		if srcID == "" {
			continue
		}
		_ = s.store.ClearMergeArchiveFields(ctx, srcID, now)
	}

	if s.aggregates != nil {
		if err := s.aggregates.RemoveSnapshotLinks(ctx, snapshotID); err != nil {
			return fmt.Errorf("failed to clean up snapshot aggregates: %w", err)
		}
	}

	if snap.IsArchived() {
		if err := s.preserveArchivedHistoryForDelete(ctx, snap, now); err != nil {
			return err
		}
		_ = s.store.RemoveMergedFromID(ctx, snap.MergedIntoID, snapshotID)
	}

	if err := s.store.DeleteSnapshotAndHistory(ctx, snapshotID); err != nil {
		return err
	}

	clog.Group(ctx, "snapshotService.delete").Set("deleted", true)
	return nil
}

func (s *service) preserveArchivedHistoryForDelete(ctx context.Context, snap domain.CharacterSnapshot, now time.Time) error {
	since := now.Add(-archivedHistoryPreservationWindow)
	for range maxSnapshotCASAttempts {
		if !snap.IsArchived() {
			return nil
		}
		targetSnap, err := s.readMergeTarget(ctx, snap.MergedIntoID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to read merge target for history preservation: %w", err)
		}
		if targetSnap.IsArchived() {
			return fmt.Errorf("merge target %s is archived: %w", targetSnap.ID, ErrRevisionConflict)
		}
		copied, copyErr := s.store.CopyHistoryToTarget(ctx, snap.ID, targetSnap.ID, since)
		if copyErr == nil {
			if copied > 0 {
				clog.Group(ctx, "snapshotService.delete").Fields(clog.Fields{
					"reparentedHistoryCount": copied,
					"reparentedToSnapshotId": targetSnap.ID,
				})
			}
			return nil
		}
		if !errors.Is(copyErr, ErrRevisionConflict) {
			return fmt.Errorf("failed to preserve archived snapshot history: %w", copyErr)
		}
		latest, getErr := s.store.Get(ctx, snap.ID)
		if getErr != nil {
			return getErr
		}
		snap = latest
	}
	return fmt.Errorf("failed to preserve archived snapshot history: %w", ErrRevisionConflict)
}
