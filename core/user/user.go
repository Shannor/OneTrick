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

const defaultBackgroundRefreshTimeout = 15 * time.Second

type Service interface {
	GetProfile(ctx context.Context, lookupID string) (domain.User, error)
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
	FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error)
	CreateUser(ctx context.Context, u domain.User) (domain.User, error)
	GetMembershipType(ctx context.Context, userID string, membershipID string) (int64, error)
	GetPrimaryMembership(ctx context.Context, userID string) (int64, int64, error)
	BackfillAllUsersCharacters(ctx context.Context) (BackfillResult, error)
	UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error
	Search(ctx context.Context, query string, page int) ([]SearchResult, bool, error)
}

type Timeouts struct {
	SearchTimeout            time.Duration
	BackgroundRefreshTimeout time.Duration
}

type Option func(*service)

func WithTimeouts(timeouts Timeouts) Option {
	return func(s *service) {
		if timeouts.SearchTimeout > 0 {
			s.timeouts.SearchTimeout = timeouts.SearchTimeout
		}
		if timeouts.BackgroundRefreshTimeout > 0 {
			s.timeouts.BackgroundRefreshTimeout = timeouts.BackgroundRefreshTimeout
		}
	}
}

type service struct {
	store                    Store
	characters               CharacterGateway
	searcher                 UserSearcher
	timeouts                 Timeouts
	inFlightCharacterUpdates sync.Map
}

var _ Service = (*service)(nil)

func NewService(store Store, characters CharacterGateway, searcher UserSearcher, opts ...Option) Service {
	svc := &service{
		store:      store,
		characters: characters,
		searcher:   searcher,
		timeouts: Timeouts{
			SearchTimeout:            defaultBungieSearchTimeout,
			BackgroundRefreshTimeout: defaultBackgroundRefreshTimeout,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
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
			u.LastUpdatedCharacters = time.Now()
			if updateErr := s.updateCharacters(ctx, u.ID, chars); updateErr != nil {
				clog.Group(ctx, "userService.getProfile").Warning("refreshedCharactersPersistFailed", clog.Fields{"err": updateErr.Error()})
			}
		}
		return u, nil
	}

	if u.LastUpdatedCharacters.Add(CharacterRefreshTTL).Before(time.Now()) {
		if _, loaded := s.inFlightCharacterUpdates.LoadOrStore(u.ID, struct{}{}); !loaded {
			userSnapshot := u
			clog.Go(ctx, "update-user-characters-bg", func(bgCtx context.Context) error {
				defer s.inFlightCharacterUpdates.Delete(userSnapshot.ID)
				refreshCtx, cancel := context.WithTimeout(bgCtx, s.timeouts.BackgroundRefreshTimeout)
				defer cancel()
				clog.Group(refreshCtx, "userService.refreshCharacters").Fields(clog.Fields{
					"userId":              userSnapshot.ID,
					"primaryMembershipId": userSnapshot.PrimaryMembershipID,
				})
				pmID, mType, err := userSnapshot.PrimaryMembership()
				if err != nil {
					return err
				}
				chars, err := s.characters.GetCharacters(refreshCtx, pmID, mType)
				if err != nil {
					return err
				}
				if len(chars) == 0 {
					clog.Group(refreshCtx, "userService.refreshCharacters").Warning("noCharactersFound", nil)
					return nil
				}
				return s.updateCharacters(refreshCtx, userSnapshot.ID, chars)
			})
		}
	}

	return u, nil
}

func (s *service) GetUser(ctx context.Context, lookupID string) (domain.User, error) {
	clog.Group(ctx, "userService.getUser").Set("lookupId", lookupID)
	if s.store == nil {
		return domain.User{}, ErrNotFound
	}
	u, err := s.store.GetUser(ctx, lookupID)
	if err != nil {
		return domain.User{}, err
	}
	clog.Group(ctx, "userService.getUser").Set("userId", u.ID)
	return u, nil
}

func (s *service) FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error) {
	uniqueIDs := utils.UniqueTrimmedStrings(characterIDs)
	clog.Group(ctx, "userService.findByCharacterIds").Set("requestedCount", len(uniqueIDs))
	if s.store == nil || len(uniqueIDs) == 0 {
		clog.Group(ctx, "userService.findByCharacterIds").Set("returnedCount", 0)
		return []domain.User{}, nil
	}
	users, err := s.store.FindByCharacterIDs(ctx, uniqueIDs)
	if err != nil {
		return nil, err
	}
	clog.Group(ctx, "userService.findByCharacterIds").Set("returnedCount", len(users))
	return users, nil
}

func (s *service) CreateUser(ctx context.Context, u domain.User) (domain.User, error) {
	if s.store == nil {
		return domain.User{}, errors.New("user store not configured")
	}

	u.CreatedAt = time.Now()
	u.DisplayNameLower = strings.ToLower(strings.TrimSpace(u.DisplayName))
	u.UniqueNameLower = strings.ToLower(strings.TrimSpace(u.UniqueName))

	created, err := s.store.Create(ctx, u)
	if err != nil {
		return domain.User{}, err
	}

	clog.Group(ctx, "userService.createUser").Fields(clog.Fields{
		"userId":              created.ID,
		"memberId":            created.MemberID,
		"primaryMembershipId": created.PrimaryMembershipID,
	})
	return created, nil
}

func (s *service) GetMembershipType(ctx context.Context, userID string, membershipID string) (int64, error) {
	clog.Group(ctx, "userService.getMembershipType").Fields(clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
	})
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch user: %w", err)
	}
	membershipType, _ := u.MembershipTypeFor(membershipID)
	clog.Group(ctx, "userService.getMembershipType").Set("membershipType", membershipType)
	return membershipType, nil
}

func (s *service) GetPrimaryMembership(ctx context.Context, userID string) (int64, int64, error) {
	clog.Group(ctx, "userService.getPrimaryMembership").Set("userId", userID)
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to fetch user: %w", err)
	}
	pmID, membershipType, err := u.PrimaryMembership()
	if err != nil {
		return 0, 0, err
	}
	clog.Group(ctx, "userService.getPrimaryMembership").Fields(clog.Fields{
		"membershipId":   pmID,
		"membershipType": membershipType,
	})
	return pmID, membershipType, nil
}

func (s *service) BackfillAllUsersCharacters(ctx context.Context) (BackfillResult, error) {
	if s.store == nil {
		return BackfillResult{}, nil
	}
	users, err := s.store.GetAll(ctx)
	if err != nil {
		return BackfillResult{}, err
	}
	var res BackfillResult
	_ = clog.LoopRollup(ctx, "userService.backfillCharacters", users, func(iterCtx context.Context, _ int, u domain.User) error {
		clog.Group(iterCtx, "user").Set("userId", u.ID)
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
	if err := s.store.UpdateCharacters(ctx, u.ID, chars, charIDs, time.Now()); err != nil {
		return fmt.Errorf("failed to update user character ids: %w", err)
	}
	clog.Group(ctx, "userService.backfillCharacters").Set("characterCount", len(charIDs))
	return nil
}

func (s *service) updateCharacters(ctx context.Context, userID string, characters []domain.Character) error {
	clog.Group(ctx, "userService.updateCharacters").Fields(clog.Fields{
		"userId":         userID,
		"characterCount": len(characters),
	})
	if s.store == nil {
		return errors.New("user store not configured")
	}
	charIDs := domain.CharacterIDsFrom(characters)
	if err := s.store.UpdateCharacters(ctx, userID, characters, charIDs, time.Now()); err != nil {
		return fmt.Errorf("failed to update user characters: %w", err)
	}
	return nil
}

func (s *service) UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error {
	if userID == "" {
		return nil
	}
	if s.store == nil {
		return errors.New("user store not configured")
	}
	clog.Group(ctx, "userService.updateSearchFields").Set("userId", userID)
	displayLower := strings.ToLower(strings.TrimSpace(displayName))
	uniqueLower := strings.ToLower(strings.TrimSpace(uniqueName))
	if err := s.store.UpdateSearchFields(ctx, userID, displayLower, uniqueLower); err != nil {
		return fmt.Errorf("failed to update user search fields: %w", err)
	}
	return nil
}
