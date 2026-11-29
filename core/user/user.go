package user

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/utils"
	"strings"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	GetProfile(ctx context.Context, lookupID string) (domain.User, error)
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
	GetByIDs(ctx context.Context, userIDs []string) ([]domain.User, error)
	FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error)
	FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error)
	CreateUser(ctx context.Context, u domain.User) (domain.User, error)
	GetMembershipType(ctx context.Context, userID string, membershipID string) (int64, error)
	GetPrimaryMembership(ctx context.Context, userID string) (int64, int64, error)
	BackfillCharacters(ctx context.Context, userID string) error
	BackfillAllUsersCharacters(ctx context.Context) (BackfillResult, error)
	UpdateCharacters(ctx context.Context, userID string, characters []domain.Character) error
	UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error
	GetAll(ctx context.Context) ([]domain.User, error)
	GetByCharacterID(ctx context.Context, characterID string) (domain.User, bool, error)
	Search(ctx context.Context, query string, page int) ([]SearchResult, bool, error)
}

type service struct {
	store                    Store
	characters               CharacterGateway
	searcher                 UserSearcher
	bungieTimeout            time.Duration
	now                      func() time.Time
	inFlightCharacterUpdates sync.Map
}

var _ Service = (*service)(nil)

func NewService(store Store, characters CharacterGateway, searcher UserSearcher) Service {
	return &service{
		store:      store,
		characters: characters,
		searcher:   searcher,
		now:        time.Now,
	}
}

func (s *service) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *service) GetProfile(ctx context.Context, lookupID string) (domain.User, error) {
	u, err := s.GetUser(ctx, lookupID)
	if err != nil {
		return domain.User{}, err
	}
	if s.characters == nil {
		return u, nil
	}

	if len(u.Characters) == 0 {
		pmID, mType, err := u.PrimaryMembership()
		if err != nil {
			return domain.User{}, err
		}
		chars, err := s.characters.GetCharacters(ctx, pmID, mType)
		if err != nil {
			return domain.User{}, err
		}
		if len(chars) > 0 {
			u.Characters = chars
			u.CharacterIDs = domain.CharacterIDsFrom(chars)
			u.LastUpdatedCharacters = s.currentTime()
			if updateErr := s.UpdateCharacters(ctx, u.ID, chars); updateErr != nil {
				clog.WithGroupField(ctx, "userService.getProfile", "warning", fmt.Sprintf("failed to persist refreshed characters: %v", updateErr))
			}
		}
		return u, nil
	}

	if u.LastUpdatedCharacters.Add(CharacterRefreshTTL).Before(s.currentTime()) {
		if _, loaded := s.inFlightCharacterUpdates.LoadOrStore(u.ID, struct{}{}); !loaded {
			userSnapshot := u
			clog.Go(ctx, "update-user-characters-bg", func(bgCtx context.Context) error {
				defer s.inFlightCharacterUpdates.Delete(userSnapshot.ID)
				clog.WithGroupFields(bgCtx, "userService.refreshCharacters", clog.Fields{
					"userId":              userSnapshot.ID,
					"primaryMembershipId": userSnapshot.PrimaryMembershipID,
				})
				pmID, mType, err := userSnapshot.PrimaryMembership()
				if err != nil {
					return err
				}
				chars, err := s.characters.GetCharacters(bgCtx, pmID, mType)
				if err != nil {
					return err
				}
				if len(chars) == 0 {
					clog.WithGroupField(bgCtx, "userService.refreshCharacters", "warning", "no characters found for user")
					return nil
				}
				return s.UpdateCharacters(bgCtx, userSnapshot.ID, chars)
			})
		}
	}

	return u, nil
}

func (s *service) GetUser(ctx context.Context, lookupID string) (domain.User, error) {
	clog.WithGroupField(ctx, "userService.getUser", "lookupId", lookupID)
	if s.store == nil {
		return domain.User{}, ErrNotFound
	}
	u, err := s.store.GetUser(ctx, lookupID)
	if err != nil {
		return domain.User{}, err
	}
	clog.WithGroupField(ctx, "userService.getUser", "userId", u.ID)
	return u, nil
}

func (s *service) GetByIDs(ctx context.Context, userIDs []string) ([]domain.User, error) {
	uniqueIDs := utils.UniqueTrimmedStrings(userIDs)
	if s.store == nil || len(uniqueIDs) == 0 {
		return []domain.User{}, nil
	}
	return s.store.GetByIDs(ctx, uniqueIDs)
}

func (s *service) FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error) {
	uniqueIDs := utils.UniqueTrimmedStrings(membershipIDs)
	if s.store == nil || len(uniqueIDs) == 0 {
		return []domain.User{}, nil
	}
	return s.store.FindByPartyMembershipIDs(ctx, uniqueIDs)
}

func (s *service) FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error) {
	uniqueIDs := utils.UniqueTrimmedStrings(characterIDs)
	clog.WithGroupField(ctx, "userService.findByCharacterIds", "requestedCount", len(uniqueIDs))
	if s.store == nil || len(uniqueIDs) == 0 {
		clog.WithGroupField(ctx, "userService.findByCharacterIds", "returnedCount", 0)
		return []domain.User{}, nil
	}
	users, err := s.store.FindByCharacterIDs(ctx, uniqueIDs)
	if err != nil {
		return nil, err
	}
	clog.WithGroupField(ctx, "userService.findByCharacterIds", "returnedCount", len(users))
	return users, nil
}

func (s *service) CreateUser(ctx context.Context, u domain.User) (domain.User, error) {
	if s.store == nil {
		return domain.User{}, errors.New("user store not configured")
	}

	u.CreatedAt = s.currentTime()
	u.DisplayNameLower = strings.ToLower(strings.TrimSpace(u.DisplayName))
	u.UniqueNameLower = strings.ToLower(strings.TrimSpace(u.UniqueName))

	created, err := s.store.Create(ctx, u)
	if err != nil {
		return domain.User{}, err
	}

	clog.WithGroupFields(ctx, "userService.createUser", clog.Fields{
		"userId":              created.ID,
		"memberId":            created.MemberID,
		"primaryMembershipId": created.PrimaryMembershipID,
	})
	return created, nil
}

func (s *service) GetMembershipType(ctx context.Context, userID string, membershipID string) (int64, error) {
	clog.WithGroupFields(ctx, "userService.getMembershipType", clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
	})
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch user: %w", err)
	}
	membershipType, _ := u.MembershipTypeFor(membershipID)
	clog.WithGroupField(ctx, "userService.getMembershipType", "membershipType", membershipType)
	return membershipType, nil
}

func (s *service) GetPrimaryMembership(ctx context.Context, userID string) (int64, int64, error) {
	clog.WithGroupField(ctx, "userService.getPrimaryMembership", "userId", userID)
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to fetch user: %w", err)
	}
	pmID, membershipType, err := u.PrimaryMembership()
	if err != nil {
		return 0, 0, err
	}
	clog.WithGroupFields(ctx, "userService.getPrimaryMembership", clog.Fields{
		"membershipId":   pmID,
		"membershipType": membershipType,
	})
	return pmID, membershipType, nil
}

func (s *service) BackfillCharacters(ctx context.Context, userID string) error {
	clog.WithGroupField(ctx, "userService.backfillCharacters", "userId", userID)
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to fetch user: %w", err)
	}
	return s.backfillUserCharacters(ctx, u)
}

func (s *service) BackfillAllUsersCharacters(ctx context.Context) (BackfillResult, error) {
	users, err := s.GetAll(ctx)
	if err != nil {
		return BackfillResult{}, err
	}
	var res BackfillResult
	_ = clog.LoopRollup(ctx, "userService.backfillCharacters", users, func(iterCtx context.Context, _ int, u domain.User) error {
		clog.WithGroupField(iterCtx, "user", "userId", u.ID)
		if err := s.backfillUserCharacters(iterCtx, u); err != nil {
			res.Failed++
			return err
		}
		res.Updated++
		return nil
	})
	return res, nil
}

func (s *service) backfillUserCharacters(ctx context.Context, u domain.User) error {
	if s.characters == nil {
		return errors.New("character gateway not configured")
	}
	if s.store == nil {
		return errors.New("user store not configured")
	}
	pmID, membershipType, err := u.PrimaryMembership()
	if err != nil {
		return err
	}
	chars, err := s.characters.GetCharacters(ctx, pmID, membershipType)
	if err != nil {
		return fmt.Errorf("failed to fetch characters: %w", err)
	}
	charIDs := domain.CharacterIDsFrom(chars)
	if err := s.store.UpdateCharacters(ctx, u.ID, chars, charIDs, s.currentTime()); err != nil {
		return fmt.Errorf("failed to update user character ids: %w", err)
	}
	clog.WithGroupField(ctx, "userService.backfillCharacters", "characterCount", len(charIDs))
	return nil
}

func (s *service) UpdateCharacters(ctx context.Context, userID string, characters []domain.Character) error {
	clog.WithGroupFields(ctx, "userService.updateCharacters", clog.Fields{
		"userId":         userID,
		"characterCount": len(characters),
	})
	if s.store == nil {
		return errors.New("user store not configured")
	}
	charIDs := domain.CharacterIDsFrom(characters)
	if err := s.store.UpdateCharacters(ctx, userID, characters, charIDs, s.currentTime()); err != nil {
		return fmt.Errorf("failed to update user characters: %w", err)
	}
	return nil
}

func (s *service) GetAll(ctx context.Context) ([]domain.User, error) {
	if s.store == nil {
		return []domain.User{}, nil
	}
	results, err := s.store.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	clog.WithGroupField(ctx, "userService.getAll", "returnedCount", len(results))
	return results, nil
}

func (s *service) GetByCharacterID(ctx context.Context, characterID string) (domain.User, bool, error) {
	if characterID == "" || s.store == nil {
		return domain.User{}, false, nil
	}
	clog.WithGroupField(ctx, "userService.getByCharacterId", "characterId", characterID)
	u, found, err := s.store.GetByCharacterID(ctx, characterID)
	if err != nil {
		return domain.User{}, false, err
	}
	if !found {
		clog.WithGroupField(ctx, "userService.getByCharacterId", "found", false)
		return domain.User{}, false, nil
	}
	clog.WithGroupFields(ctx, "userService.getByCharacterId", clog.Fields{
		"found":  true,
		"userId": u.ID,
	})
	return u, true, nil
}

func (s *service) UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error {
	if userID == "" {
		return nil
	}
	if s.store == nil {
		return errors.New("user store not configured")
	}
	clog.WithGroupField(ctx, "userService.updateSearchFields", "userId", userID)
	displayLower := strings.ToLower(strings.TrimSpace(displayName))
	uniqueLower := strings.ToLower(strings.TrimSpace(uniqueName))
	if err := s.store.UpdateSearchFields(ctx, userID, displayLower, uniqueLower); err != nil {
		return fmt.Errorf("failed to update user search fields: %w", err)
	}
	return nil
}
