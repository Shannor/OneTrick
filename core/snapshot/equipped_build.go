package snapshot

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"strconv"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func (s *service) GetEquippedBuild(ctx context.Context, owner domain.User, userID, characterID string) (EquippedBuild, error) {
	if owner.ID == "" || owner.ID != userID {
		return EquippedBuild{}, ErrUnauthorized
	}
	bungieCharacterID, err := strconv.ParseInt(characterID, 10, 64)
	if err != nil || bungieCharacterID <= 0 {
		return EquippedBuild{}, ErrInvalidCharacterID
	}
	if !owner.OwnsCharacter(characterID) {
		return EquippedBuild{}, ErrEquippedBuildNotFound
	}

	membershipID, membershipType, err := owner.PrimaryMembership()
	if err != nil {
		return EquippedBuild{}, err
	}
	loadout, matchReady, err := s.liveLoadout.GetEquippedLoadout(ctx, membershipID, membershipType, bungieCharacterID)
	if err != nil {
		return EquippedBuild{}, fmt.Errorf("read equipped loadout: %w", err)
	}
	if len(loadout) == 0 {
		return EquippedBuild{}, ErrEquippedBuildNotFound
	}

	build := EquippedBuild{Loadout: loadout, CheckedAt: time.Now().UTC()}
	if !matchReady {
		return build, nil
	}

	matchID, err := s.findTrackedBuild(ctx, userID, characterID, loadout)
	if err != nil {
		clog.WithGroupField(ctx, "snapshotService.getEquippedBuild", "matchError", err.Error())
	}
	build.MatchedSnapshotID = matchID
	return build, nil
}

func (s *service) findTrackedBuild(ctx context.Context, userID, characterID string, loadout domain.Loadout) (string, error) {
	hash, err := loadout.Hash()
	if err != nil {
		return "", err
	}
	match, err := s.store.GetByCharacterHashes(ctx, userID, characterID, loadoutLookupHashes(loadout, hash))
	if err != nil || match == nil {
		return "", err
	}
	if match.IsArchived() {
		target, err := s.readMergeTarget(ctx, match.MergedIntoID)
		if errors.Is(err, ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		match = &target
	}
	if match.UserID != userID || !match.IsActiveFor(userID, characterID) {
		return "", nil
	}
	return match.ID, nil
}
