package telemetry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/set"
	"slices"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	GetCharacterTelemetry(ctx context.Context, query Query) (Result, error)
}

type service struct {
	users     UserReader
	snapshots SnapshotReader
	matches   MatchStore
	manifests ItemManifestReader
}

var _ Service = (*service)(nil)

func NewService(
	users UserReader,
	snapshots SnapshotReader,
	matches MatchStore,
	manifests ItemManifestReader,
) Service {
	return &service{
		users:     users,
		snapshots: snapshots,
		matches:   matches,
		manifests: manifests,
	}
}

func (s *service) GetCharacterTelemetry(ctx context.Context, query Query) (Result, error) {
	q, err := query.NormalizeAndValidate()
	if err != nil {
		return Result{}, err
	}

	logFields := clog.Fields{
		"userId":      q.UserID,
		"characterId": q.CharacterID,
		"gameMode":    string(q.GameMode),
		"limit":       q.Limit,
	}
	if q.SnapshotID != "" {
		logFields["snapshotId"] = q.SnapshotID
	}
	if !q.From.IsZero() {
		logFields["from"] = q.From.Format(time.RFC3339)
	}
	if !q.To.IsZero() {
		logFields["to"] = q.To.Format(time.RFC3339)
	}
	clog.WithGroupFields(ctx, "telemetryService.getCharacterTelemetry", logFields)

	u, err := s.users.GetUser(ctx, q.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, domain.ErrUserNotFound) {
			return Result{}, fmt.Errorf("user %s: %w", q.UserID, ErrNotFound)
		}
		return Result{}, fmt.Errorf("fetch user %s: %w", q.UserID, err)
	}
	if !u.OwnsCharacter(q.CharacterID) {
		return Result{}, fmt.Errorf("character %s not found for user %s: %w", q.CharacterID, u.ID, ErrNotFound)
	}

	effectiveSnapshotID := q.SnapshotID
	preloadedSnapshots := make(map[string]Snapshot)
	if q.SnapshotID != "" {
		snap, err := s.snapshots.Get(ctx, q.SnapshotID)
		if err != nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, domain.ErrSnapshotNotFound) {
				return Result{}, fmt.Errorf("snapshot %s: %w", q.SnapshotID, ErrNotFound)
			}
			return Result{}, fmt.Errorf("fetch snapshot %s: %w", q.SnapshotID, err)
		}
		if !snap.BelongsTo(u.ID, q.CharacterID) {
			return Result{}, fmt.Errorf("snapshot %s does not belong to character %s: %w", q.SnapshotID, q.CharacterID, ErrNotFound)
		}
		preloadedSnapshots[snap.ID] = snap
		if snap.IsArchived() {
			target, err := s.snapshots.Get(ctx, snap.MergedIntoID)
			if err != nil {
				if errors.Is(err, ErrNotFound) || errors.Is(err, domain.ErrSnapshotNotFound) {
					return Result{}, fmt.Errorf("merged target snapshot %s: %w", snap.MergedIntoID, ErrNotFound)
				}
				return Result{}, fmt.Errorf("fetch merged target snapshot %s: %w", snap.MergedIntoID, err)
			}
			if !target.IsActiveFor(u.ID, q.CharacterID) {
				return Result{}, fmt.Errorf("merged target snapshot %s unavailable: %w", snap.MergedIntoID, ErrNotFound)
			}
			effectiveSnapshotID = target.ID
			preloadedSnapshots[target.ID] = target
		}
	}

	var (
		selected     []Match
		weaponHints  = make(map[int64]weaponHint)
		totalCount   int
		truncated    bool
		usedFastPath bool
	)

	recordWeaponHints := func(rawKills []RawWeaponKill) {
		for _, wk := range rawKills {
			if wk.ItemHash == 0 || (wk.Kills <= 0 && wk.PrecisionKills <= 0) {
				continue
			}
			weaponHints[wk.ItemHash] = mergeWeaponHint(weaponHints[wk.ItemHash], wk)
		}
	}

	if q.GameMode == GameModeAll && effectiveSnapshotID == "" {
		usedFastPath = true
		rawMatches, total, isTruncated, err := s.matches.ListRecentUnfiltered(ctx, q.CharacterID, q.From, q.To, q.Limit)
		if err != nil {
			return Result{}, fmt.Errorf("list character telemetry: %w", err)
		}
		selected = make([]Match, 0, len(rawMatches))
		for _, raw := range rawMatches {
			selected = append(selected, toDomainMatch(raw, resolveEstimatedGameMode(raw)))
			recordWeaponHints(raw.WeaponKills)
		}
		totalCount = total
		truncated = isTruncated
	} else {
		selected = make([]Match, 0, min(q.Limit, 64))
		err := s.matches.StreamMatches(ctx, q.CharacterID, effectiveSnapshotID, q.From, q.To, func(raw RawMatch) error {
			estMode := resolveEstimatedGameMode(raw)
			if q.GameMode != GameModeAll && estMode != q.GameMode {
				return nil
			}
			if effectiveSnapshotID != "" {
				if !raw.SnapshotConfidence.IsValidSnapshotLink() || raw.RawSnapshotID != effectiveSnapshotID {
					return nil
				}
			}
			totalCount++
			if len(selected) < q.Limit {
				selected = append(selected, toDomainMatch(raw, estMode))
				recordWeaponHints(raw.WeaponKills)
			}
			return nil
		})
		if err != nil {
			return Result{}, fmt.Errorf("stream character telemetry: %w", err)
		}
		truncated = totalCount > q.Limit
	}

	slices.SortFunc(selected, func(a, b Match) int {
		if c := a.Period.Compare(b.Period); c != 0 {
			return c
		}
		return cmp.Compare(a.ActivityID, b.ActivityID)
	})

	resolvedMatches, referencedSnaps, err := s.resolveSnapshots(ctx, u.ID, q.CharacterID, selected, preloadedSnapshots)
	if err != nil {
		return Result{}, err
	}

	weaponHints = enrichWeaponHintsFromSnapshots(weaponHints, referencedSnaps)

	var (
		itemDefs        map[int64]domain.ItemManifest
		attemptedHashes *set.Set[int64]
	)
	if missingHashes := collectMissingManifestHashes(referencedSnaps, weaponHints); len(missingHashes) > 0 && s.manifests != nil {
		itemDefs, err = s.manifests.GetItemsByIDs(ctx, missingHashes)
		if err != nil {
			clog.WithGroupField(ctx, "telemetryService.getCharacterTelemetry", "itemManifestLookupError", err.Error())
		} else {
			attemptedHashes = set.FromSlice(missingHashes)
		}
	}
	if missingFrameHashes := collectMissingIntrinsicFrameManifestHashes(referencedSnaps, weaponHints, itemDefs, attemptedHashes); len(missingFrameHashes) > 0 && s.manifests != nil {
		frameDefs, frameErr := s.manifests.GetItemsByIDs(ctx, missingFrameHashes)
		if frameErr != nil {
			clog.WithGroupField(ctx, "telemetryService.getCharacterTelemetry", "intrinsicFrameManifestLookupError", frameErr.Error())
		} else {
			itemDefs = mergeItemManifests(itemDefs, frameDefs)
		}
	}
	if missingPlugHashes := collectMissingIntrinsicPlugHashes(referencedSnaps, weaponHints, itemDefs); len(missingPlugHashes) > 0 && s.manifests != nil {
		plugDefs, plugErr := s.manifests.GetItemsByIDs(ctx, missingPlugHashes)
		if plugErr != nil {
			clog.WithGroupField(ctx, "telemetryService.getCharacterTelemetry", "intrinsicPlugManifestLookupError", plugErr.Error())
		} else {
			itemDefs = mergeItemManifests(itemDefs, plugDefs)
		}
	}

	snapshotsMap := buildSnapshotSummaries(referencedSnaps, itemDefs)
	observedLegacyFrames := collectObservedLegacyIntrinsicFrames(referencedSnaps, weaponHints, itemDefs)
	weaponsMap := buildWeaponSummaries(weaponHints, itemDefs, observedLegacyFrames)

	clog.WithGroupFields(ctx, "telemetryService.getCharacterTelemetry", clog.Fields{
		"resolvedUserId": u.ID,
		"matchCount":     len(resolvedMatches),
		"totalCount":     totalCount,
		"truncated":      truncated,
		"snapshotCount":  len(snapshotsMap),
		"weaponCount":    len(weaponsMap),
		"usedFastPath":   usedFastPath,
	})

	return Result{
		Matches:    resolvedMatches,
		Snapshots:  snapshotsMap,
		Weapons:    weaponsMap,
		TotalCount: totalCount,
		Truncated:  truncated,
	}, nil
}

func (s *service) resolveSnapshots(
	ctx context.Context,
	userID, characterID string,
	matches []Match,
	preloaded map[string]Snapshot,
) ([]Match, map[string]Snapshot, error) {
	if len(matches) == 0 {
		return matches, make(map[string]Snapshot), nil
	}

	fetched := maps.Clone(preloaded)
	if fetched == nil {
		fetched = make(map[string]Snapshot)
	}

	neededPrimary := set.NewOrdered[string]()
	missingPrimary := set.NewOrdered[string]()
	missingOriginalOnly := set.NewOrdered[string]()
	for _, m := range matches {
		if m.SnapshotID == "" {
			continue
		}
		neededPrimary.Add(m.SnapshotID)
		if _, alreadyLoaded := fetched[m.SnapshotID]; !alreadyLoaded {
			missingPrimary.Add(m.SnapshotID)
		}
	}
	for _, m := range matches {
		if m.SnapshotID == "" || m.OriginalSnapshotID == "" || m.OriginalSnapshotID == m.SnapshotID {
			continue
		}
		if _, alreadyLoaded := fetched[m.OriginalSnapshotID]; alreadyLoaded {
			continue
		}
		if !missingPrimary.Contains(m.OriginalSnapshotID) {
			missingOriginalOnly.Add(m.OriginalSnapshotID)
		}
	}

	if missingPrimary.Size() > 0 || missingOriginalOnly.Size() > 0 {
		batchIDs := make([]string, 0, missingPrimary.Size()+missingOriginalOnly.Size())
		batchIDs = append(batchIDs, missingPrimary.ToSlice()...)
		batchIDs = append(batchIDs, missingOriginalOnly.ToSlice()...)

		snaps, err := s.snapshots.GetByIDs(ctx, batchIDs)
		if err != nil {
			if missingOriginalOnly.Size() == 0 {
				return nil, nil, fmt.Errorf("fetch referenced snapshots: %w", err)
			}
			// Keep telemetry available if an optional pre-merge snapshot fails to decode.
			clog.WithGroupField(ctx, "telemetryService.getCharacterTelemetry", "originalSnapshotLookupError", err.Error())
			if missingPrimary.Size() > 0 {
				snaps, err = s.snapshots.GetByIDs(ctx, missingPrimary.ToSlice())
				if err != nil {
					return nil, nil, fmt.Errorf("fetch referenced snapshots: %w", err)
				}
			} else {
				snaps = nil
			}
		}
		for _, snap := range snaps {
			fetched[snap.ID] = snap
		}
	}

	// Follow 1-hop soft-archive merges so matches normalize to their active target snapshot.
	primaryIDs := neededPrimary.ToSlice()
	missingTargets := set.NewOrdered[string]()
	for _, id := range primaryIDs {
		snap, ok := fetched[id]
		if !ok || !snap.BelongsTo(userID, characterID) || !snap.IsArchived() {
			continue
		}
		if _, exists := fetched[snap.MergedIntoID]; exists {
			continue
		}
		missingTargets.Add(snap.MergedIntoID)
	}

	if missingTargets.Size() > 0 {
		targets, err := s.snapshots.GetByIDs(ctx, missingTargets.ToSlice())
		if err != nil {
			return nil, nil, fmt.Errorf("fetch merged target snapshots: %w", err)
		}
		for _, snap := range targets {
			fetched[snap.ID] = snap
		}
	}

	type resolvedPrimary struct {
		canonical     Snapshot
		archiveSource string
	}

	resolvedByRawID := make(map[string]resolvedPrimary, len(primaryIDs))
	for _, id := range primaryIDs {
		snap, ok := fetched[id]
		if !ok || !snap.BelongsTo(userID, characterID) {
			continue
		}
		if snap.IsArchived() {
			target, ok := fetched[snap.MergedIntoID]
			if !ok || !target.IsActiveFor(userID, characterID) {
				continue
			}
			resolvedByRawID[id] = resolvedPrimary{
				canonical:     target,
				archiveSource: snap.ID,
			}
			continue
		}
		resolvedByRawID[id] = resolvedPrimary{canonical: snap}
	}

	resolvedMatches := slices.Clone(matches)
	referencedSnaps := make(map[string]Snapshot, len(resolvedByRawID))
	for i := range resolvedMatches {
		m := resolvedMatches[i]
		if m.SnapshotID == "" {
			m.OriginalSnapshotID = ""
			resolvedMatches[i] = m
			continue
		}
		resolved, ok := resolvedByRawID[m.SnapshotID]
		if !ok {
			m.SnapshotID = ""
			m.OriginalSnapshotID = ""
			resolvedMatches[i] = m
			continue
		}
		m.SnapshotID = resolved.canonical.ID
		referencedSnaps[resolved.canonical.ID] = resolved.canonical

		origID := m.OriginalSnapshotID
		if origID == "" && resolved.archiveSource != "" {
			origID = resolved.archiveSource
		}
		if origID == "" || origID == m.SnapshotID {
			m.OriginalSnapshotID = ""
		} else if origSnap, exists := fetched[origID]; exists && origSnap.BelongsTo(userID, characterID) {
			m.OriginalSnapshotID = origSnap.ID
			referencedSnaps[origSnap.ID] = origSnap
		} else {
			m.OriginalSnapshotID = ""
		}
		resolvedMatches[i] = m
	}

	return resolvedMatches, referencedSnaps, nil
}

func resolveEstimatedGameMode(raw RawMatch) GameMode {
	return GameMode(gamemode.ResolveName(string(raw.StoredEstimatedGameMode), raw.Mode, raw.Activity))
}

func toDomainMatch(raw RawMatch, estMode GameMode) Match {
	snapshotID := ""
	originalSnapshotID := ""
	if raw.SnapshotConfidence.IsValidSnapshotLink() && raw.RawSnapshotID != "" {
		snapshotID = raw.RawSnapshotID
		if raw.RawOriginalSnapshotID != "" && raw.RawOriginalSnapshotID != raw.RawSnapshotID {
			originalSnapshotID = raw.RawOriginalSnapshotID
		}
	}
	var (
		weaponKills          map[int64]int
		weaponPrecisionKills map[int64]int
	)
	for _, wk := range raw.WeaponKills {
		if wk.ItemHash == 0 {
			continue
		}
		if wk.Kills > 0 {
			if weaponKills == nil {
				weaponKills = make(map[int64]int, len(raw.WeaponKills))
			}
			weaponKills[wk.ItemHash] += wk.Kills
		}
		if wk.PrecisionKills > 0 {
			if weaponPrecisionKills == nil {
				weaponPrecisionKills = make(map[int64]int, len(raw.WeaponKills))
			}
			weaponPrecisionKills[wk.ItemHash] += wk.PrecisionKills
		}
	}
	return Match{
		ActivityID:           raw.ActivityID,
		Period:               raw.Period,
		Location:             raw.Location,
		Activity:             raw.Activity,
		EstimatedGameMode:    estMode,
		Kills:                raw.Kills,
		Deaths:               raw.Deaths,
		Assists:              raw.Assists,
		Won:                  raw.Won,
		TimePlayedSeconds:    raw.TimePlayedSeconds,
		HasTimePlayedSeconds: raw.HasTimePlayedSeconds,
		SessionID:            raw.SessionID,
		SnapshotID:           snapshotID,
		OriginalSnapshotID:   originalSnapshotID,
		SnapshotConfidence:   raw.SnapshotConfidence,
		WeaponKills:          weaponKills,
		WeaponPrecisionKills: weaponPrecisionKills,
	}
}
