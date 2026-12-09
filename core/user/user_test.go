package user

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type fakeUserSearcher struct {
	results      []domain.BungieUserSearchResult
	hasMore      bool
	err          error
	searchFn     func(ctx context.Context, prefix string, page int32) ([]domain.BungieUserSearchResult, bool, error)
	capturedPref string
	capturedPage int32
	calls        int
}

func (f *fakeUserSearcher) SearchUsers(ctx context.Context, prefix string, page int32) ([]domain.BungieUserSearchResult, bool, error) {
	f.calls++
	f.capturedPref = prefix
	f.capturedPage = page
	if f.searchFn != nil {
		return f.searchFn(ctx, prefix, page)
	}
	if f.err != nil {
		return nil, false, f.err
	}
	return f.results, f.hasMore, nil
}

type fakeCharacterGateway struct {
	chars  []domain.Character
	err    error
	getFn  func(ctx context.Context, pmID int64, mType int64) ([]domain.Character, error)
	calls  atomic.Int32
}

func (f *fakeCharacterGateway) GetCharacters(ctx context.Context, pmID int64, mType int64) ([]domain.Character, error) {
	f.calls.Add(1)
	if f.getFn != nil {
		return f.getFn(ctx, pmID, mType)
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.chars, nil
}

type fakeStore struct {
	mu sync.Mutex

	usersByLookupID map[string]domain.User
	allUsers        []domain.User
	allErr          error
	lookupErr       error
	lookupCalls     int
	capturedLookups []string

	prefixUsers       []domain.User
	prefixErr         error
	prefixFn          func(ctx context.Context, queryLower string, rawTrimmed string) ([]domain.User, error)
	prefixCalls       int
	crossRefUsers     []domain.User
	crossRefErr       error
	crossRefCalls     int
	capturedBungieIDs []string
	capturedPrimIDs   []string

	partyUsers          []domain.User
	partyErr            error
	partyLookupCalls    int
	capturedPartyMemIDs []string

	charUsers       []domain.User
	charErr         error
	charLookupCalls int
	capturedCharIDs []string

	createdUser domain.User
	createErr   error

	updateCharCalls   atomic.Int32
	updatedUserID     string
	updatedCharacters []domain.Character
	updatedCharIDs    []string
	updateCharErr     error

	updateSearchUserID string
	updateDisplayLower string
	updateUniqueLower  string
	updateSearchErr    error
}

func (f *fakeStore) GetUser(_ context.Context, id string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupCalls++
	f.capturedLookups = append(f.capturedLookups, id)
	if f.lookupErr != nil {
		return domain.User{}, f.lookupErr
	}
	if u, ok := f.usersByLookupID[id]; ok {
		return u, nil
	}
	return domain.User{}, ErrNotFound
}

func (f *fakeStore) GetAll(_ context.Context) ([]domain.User, error) {
	if f.allErr != nil {
		return nil, f.allErr
	}
	return f.allUsers, nil
}

func (f *fakeStore) FindByPrefix(ctx context.Context, queryLower string, rawTrimmed string) ([]domain.User, error) {
	f.prefixCalls++
	if f.prefixFn != nil {
		return f.prefixFn(ctx, queryLower, rawTrimmed)
	}
	if f.prefixErr != nil {
		return nil, f.prefixErr
	}
	return f.prefixUsers, nil
}

func (f *fakeStore) FindByMembershipIDs(_ context.Context, bungieNetIDs []string, primaryMembershipIDs []string) ([]domain.User, error) {
	f.crossRefCalls++
	f.capturedBungieIDs = append([]string(nil), bungieNetIDs...)
	f.capturedPrimIDs = append([]string(nil), primaryMembershipIDs...)
	if f.crossRefErr != nil {
		return nil, f.crossRefErr
	}
	return f.crossRefUsers, nil
}

func (f *fakeStore) FindByCharacterIDs(_ context.Context, characterIDs []string) ([]domain.User, error) {
	f.charLookupCalls++
	f.capturedCharIDs = append([]string(nil), characterIDs...)
	if f.charErr != nil {
		return nil, f.charErr
	}
	return f.charUsers, nil
}

func (f *fakeStore) Create(_ context.Context, u domain.User) (domain.User, error) {
	if f.createErr != nil {
		return domain.User{}, f.createErr
	}
	if u.ID == "" {
		u.ID = "created-id"
	}
	f.createdUser = u
	return u, nil
}

func (f *fakeStore) UpdateCharacters(_ context.Context, userID string, characters []domain.Character, characterIDs []string, _ time.Time) error {
	f.updateCharCalls.Add(1)
	f.mu.Lock()
	f.updatedUserID = userID
	f.updatedCharacters = characters
	f.updatedCharIDs = characterIDs
	f.mu.Unlock()
	return f.updateCharErr
}

func (f *fakeStore) UpdateSearchFields(_ context.Context, userID string, displayNameLower string, uniqueNameLower string) error {
	f.updateSearchUserID = userID
	f.updateDisplayLower = displayNameLower
	f.updateUniqueLower = uniqueNameLower
	return f.updateSearchErr
}

func TestGetProfileCharacterRefreshAndFallback(t *testing.T) {
	t.Run("returns ErrNotFound when user does not exist", func(t *testing.T) {
		svc := NewService(&fakeStore{}, &fakeCharacterGateway{}, nil)
		_, err := svc.GetProfile(context.Background(), "missing")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("populates and persists characters synchronously when user has no characters", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					"u-empty": {
						ID:                  "u-empty",
						PrimaryMembershipID: "4611686018499886480",
						Memberships:         []domain.Membership{{ID: "4611686018499886480", Type: 3}},
					},
				},
			}
			chars := &fakeCharacterGateway{
				chars: []domain.Character{{ID: "char-1", Class: "Hunter", Light: 2010}},
			}
			svc := NewService(store, chars, nil)

			u, err := svc.GetProfile(context.Background(), "u-empty")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(u.Characters) != 1 || u.Characters[0].ID != "char-1" {
				t.Fatalf("expected hydrated characters, got %+v", u.Characters)
			}
			if !u.LastUpdatedCharacters.Equal(now) {
				t.Fatalf("expected LastUpdatedCharacters=%v, got %v", now, u.LastUpdatedCharacters)
			}
			if store.updateCharCalls.Load() != 1 || !reflect.DeepEqual(store.updatedCharIDs, []string{"char-1"}) {
				t.Fatalf("expected 1 UpdateCharacters call with [char-1], got calls=%d ids=%v", store.updateCharCalls.Load(), store.updatedCharIDs)
			}
		})
	})

	t.Run("skips background refresh when characters were updated within 6h TTL", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					"u-fresh": {
						ID:                    "u-fresh",
						PrimaryMembershipID:   "4611686018499886480",
						Memberships:           []domain.Membership{{ID: "4611686018499886480", Type: 3}},
						Characters:            []domain.Character{{ID: "char-existing", Class: "Hunter", Light: 2010}},
						LastUpdatedCharacters: now.Add(-2 * time.Hour),
					},
				},
			}
			chars := &fakeCharacterGateway{
				chars: []domain.Character{{ID: "char-new", Class: "Hunter", Light: 2020}},
			}
			svc := NewService(store, chars, nil)

			_, err := svc.GetProfile(context.Background(), "u-fresh")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			synctest.Wait()
			if chars.calls.Load() != 0 || store.updateCharCalls.Load() != 0 {
				t.Fatalf("expected 0 refreshes within 6h TTL, got gateway=%d store=%d", chars.calls.Load(), store.updateCharCalls.Load())
			}
		})
	})

	t.Run("uses static characters after the refresh TTL expires", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const userID = "preview-user"
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					userID: {
						ID:                    userID,
						PrimaryMembershipID:   "4611686019000000021",
						Memberships:           []domain.Membership{{ID: "4611686019000000021", Type: 3}},
						Characters:            []domain.Character{{ID: "preview-character", Class: "Hunter"}},
						LastUpdatedCharacters: time.Now().Add(-2 * CharacterRefreshTTL),
						StaticCharacters:      true,
					},
				},
			}
			chars := &fakeCharacterGateway{}
			u, err := NewService(store, chars, nil).GetProfile(t.Context(), userID)
			if err != nil || len(u.Characters) != 1 || u.Characters[0].ID != "preview-character" {
				t.Fatalf("GetProfile: characters=%+v, err=%v", u.Characters, err)
			}
			synctest.Wait()
			if chars.calls.Load() != 0 || store.updateCharCalls.Load() != 0 {
				t.Fatal("static character list refreshed")
			}
		})
	})

	t.Run("triggers background refresh when characters exceed 6h TTL", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					"u-stale": {
						ID:                    "u-stale",
						PrimaryMembershipID:   "4611686018499886480",
						Memberships:           []domain.Membership{{ID: "4611686018499886480", Type: 3}},
						Characters:            []domain.Character{{ID: "char-old", Class: "Hunter", Light: 2000}},
						LastUpdatedCharacters: now.Add(-7 * time.Hour),
					},
				},
			}
			chars := &fakeCharacterGateway{
				chars: []domain.Character{{ID: "char-refreshed", Class: "Hunter", Light: 2020}},
			}
			svc := NewService(store, chars, nil)

			u, err := svc.GetProfile(context.Background(), "u-stale")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(u.Characters) != 1 || u.Characters[0].ID != "char-old" {
				t.Fatalf("expected stale cached characters returned immediately, got %+v", u.Characters)
			}

			synctest.Wait()
			if store.updateCharCalls.Load() != 1 || !reflect.DeepEqual(store.updatedCharIDs, []string{"char-refreshed"}) {
				t.Fatalf("expected background refresh to persist [char-refreshed], got calls=%d ids=%v", store.updateCharCalls.Load(), store.updatedCharIDs)
			}
		})
	})

	t.Run("deduplicates concurrent in-flight background refreshes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					"u-inflight": {
						ID:                    "u-inflight",
						PrimaryMembershipID:   "4611686018499886480",
						Memberships:           []domain.Membership{{ID: "4611686018499886480", Type: 3}},
						Characters:            []domain.Character{{ID: "char-existing", Class: "Warlock", Light: 2010}},
						LastUpdatedCharacters: now.Add(-12 * time.Hour),
					},
				},
			}
			chars := &fakeCharacterGateway{
				chars: []domain.Character{{ID: "char-new", Class: "Warlock", Light: 2020}},
			}
			svc := &service{store: store, characters: chars}
			svc.inFlightCharacterUpdates.Store("u-inflight", struct{}{})
			defer svc.inFlightCharacterUpdates.Delete("u-inflight")

			_, err := svc.GetProfile(context.Background(), "u-inflight")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			synctest.Wait()
			if chars.calls.Load() != 0 || store.updateCharCalls.Load() != 0 {
				t.Fatalf("expected in-flight guard to suppress duplicate background update, got gateway=%d store=%d", chars.calls.Load(), store.updateCharCalls.Load())
			}
		})
	})

	t.Run("bounds stalled background refresh with timeout and clears in-flight lock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := &fakeStore{
				usersByLookupID: map[string]domain.User{
					"u-stall": {
						ID:                    "u-stall",
						PrimaryMembershipID:   "4611686018499886480",
						Memberships:           []domain.Membership{{ID: "4611686018499886480", Type: 3}},
						Characters:            []domain.Character{{ID: "char-old", Class: "Titan", Light: 2000}},
						LastUpdatedCharacters: now.Add(-12 * time.Hour),
					},
				},
			}
			var gotErr atomic.Value
			chars := &fakeCharacterGateway{
				getFn: func(ctx context.Context, _ int64, _ int64) ([]domain.Character, error) {
					<-ctx.Done()
					gotErr.Store(ctx.Err())
					return nil, ctx.Err()
				},
			}
			svc := &service{store: store, characters: chars}

			if _, err := svc.GetProfile(context.Background(), "u-stall"); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			time.Sleep(defaultBackgroundRefreshTimeout)
			synctest.Wait()

			if err, _ := gotErr.Load().(error); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected background refresh to fail with DeadlineExceeded, got %v", err)
			}
			if _, stillInFlight := svc.inFlightCharacterUpdates.Load("u-stall"); stillInFlight {
				t.Fatalf("expected in-flight lock to be cleared after timeout")
			}
			if store.updateCharCalls.Load() != 0 {
				t.Fatalf("expected 0 store updates after timed-out refresh, got %d", store.updateCharCalls.Load())
			}
		})
	})
}

func TestBackfillAllUsersCharacters(t *testing.T) {
	store := &fakeStore{
		allUsers: []domain.User{
			{
				ID:                  "u-ok",
				PrimaryMembershipID: "1001",
				Memberships:         []domain.Membership{{ID: "1001", Type: 3}},
			},
			{
				ID:                  "u-bad-membership",
				PrimaryMembershipID: "",
			},
			{
				ID:                  "u-gateway-fail",
				PrimaryMembershipID: "1002",
				Memberships:         []domain.Membership{{ID: "1002", Type: 3}},
			},
		},
	}
	chars := &fakeCharacterGateway{
		getFn: func(_ context.Context, pmID int64, _ int64) ([]domain.Character, error) {
			if pmID == 1002 {
				return nil, domain.ErrDestinyUnavailable
			}
			return []domain.Character{{ID: "char-1", Class: "Titan"}}, nil
		},
	}
	svc := NewService(store, chars, nil)

	res, err := svc.BackfillAllUsersCharacters(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Updated != 1 || res.Failed != 2 {
		t.Fatalf("expected Updated=1 Failed=2, got %+v", res)
	}
	if store.lookupCalls != 0 {
		t.Fatalf("expected 0 per-user GetUser refetches during bulk backfill, got %d", store.lookupCalls)
	}
}

func TestCreateUserAndSearchFieldNormalization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixedNow := time.Now()
		store := &fakeStore{}
		svc := NewService(store, nil, nil)

		created, err := svc.CreateUser(context.Background(), domain.User{
			MemberID:            "bnet-1",
			PrimaryMembershipID: "pm-1",
			DisplayName:         "  Weegee ",
			UniqueName:          " Weegee#1234 ",
		})
		if err != nil {
			t.Fatalf("CreateUser failed: %v", err)
		}
		if created.ID != "created-id" || created.DisplayNameLower != "weegee" || created.UniqueNameLower != "weegee#1234" || !created.CreatedAt.Equal(fixedNow) {
			t.Fatalf("unexpected created user: %+v", created)
		}

		if err := svc.UpdateSearchFields(context.Background(), "u-1", "  NewName ", " NewName#9999 "); err != nil {
			t.Fatalf("UpdateSearchFields failed: %v", err)
		}
		if store.updateSearchUserID != "u-1" || store.updateDisplayLower != "newname" || store.updateUniqueLower != "newname#9999" {
			t.Fatalf("unexpected UpdateSearchFields capture: id=%q d=%q u=%q", store.updateSearchUserID, store.updateDisplayLower, store.updateUniqueLower)
		}
	})
}

func TestUserServiceSearch(t *testing.T) {
	hunter := domain.Character{ID: "char-1", Class: "Hunter", Light: 2010}

	t.Run("recorded Firestore-only match returns isRecorded=true, userId, and characters", func(t *testing.T) {
		store := &fakeStore{
			prefixUsers: []domain.User{
				{
					ID:                  "user-1",
					MemberID:            "bnet-1",
					PrimaryMembershipID: "pm-1",
					DisplayName:         "Weegee",
					UniqueName:          "Weegee#1234",
					Memberships: []domain.Membership{
						{ID: "pm-1", Type: 3, DisplayName: "WeegeeSteam"},
					},
					Characters: []domain.Character{hunter},
				},
			},
		}
		d2 := &fakeUserSearcher{results: []domain.BungieUserSearchResult{}, hasMore: false}
		svc := NewService(store, nil, d2)

		results, hasMore, err := svc.Search(context.Background(), "Weegee", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if hasMore {
			t.Errorf("expected hasMore=false")
		}
		if len(results) != 1 {
			t.Fatalf("expected 1 result, got %d", len(results))
		}
		got := results[0]
		if !got.IsRecorded || got.UserID != "user-1" || len(got.Characters) != 1 || got.Characters[0].ID != "char-1" {
			t.Fatalf("unexpected recorded search result: %+v", got)
		}
		if got.PrimaryMembershipType != 3 || got.BungieNetMembershipID != "bnet-1" {
			t.Fatalf("unexpected membership fields: %+v", got)
		}
	})

	t.Run("unrecorded Bungie-only match returns isRecorded=false and empty userId/characters", func(t *testing.T) {
		store := &fakeStore{}
		d2 := &fakeUserSearcher{
			hasMore: true,
			results: []domain.BungieUserSearchResult{
				{
					BungieNetMembershipID: "bnet-99",
					PrimaryMembershipID:   "pm-99",
					PrimaryMembershipType: 2,
					DisplayName:           "RandomGuardian",
					UniqueName:            "RandomGuardian#9999",
					IconPath:              "/icons/psn.png",
					AlternateNames:        []string{"RandomPSN"},
				},
			},
		}
		svc := NewService(store, nil, d2)

		results, hasMore, err := svc.Search(context.Background(), "Random", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !hasMore || len(results) != 1 {
			t.Fatalf("expected hasMore=true and 1 result, got hasMore=%v len=%d", hasMore, len(results))
		}
		got := results[0]
		if got.IsRecorded || got.UserID != "" || got.Characters != nil {
			t.Fatalf("unexpected unrecorded result: %+v", got)
		}
	})

	t.Run("Bungie hit cross-referenced with recorded Firestore user is upgraded, merged, deduplicated, and ranked first", func(t *testing.T) {
		recordedUser := domain.User{
			ID:                  "user-recorded",
			MemberID:            "bnet-rec",
			PrimaryMembershipID: "pm-rec",
			DisplayName:         "Guardian",
			UniqueName:          "Guardian",
			Memberships: []domain.Membership{
				{ID: "pm-rec", Type: 3, DisplayName: "GuardianOldSteam"},
			},
			Characters: []domain.Character{hunter},
		}
		store := &fakeStore{
			prefixUsers:   []domain.User{recordedUser},
			crossRefUsers: []domain.User{recordedUser},
		}
		d2 := &fakeUserSearcher{
			hasMore: true,
			results: []domain.BungieUserSearchResult{
				{
					BungieNetMembershipID: "bnet-unrec-1",
					PrimaryMembershipID:   "pm-unrec-1",
					DisplayName:           "GuardianAlpha",
					UniqueName:            "GuardianAlpha#1111",
					AlternateNames:        []string{"Alpha"},
				},
				{
					BungieNetMembershipID: "bnet-rec",
					PrimaryMembershipID:   "pm-rec",
					PrimaryMembershipType: 3,
					DisplayName:           "Guardian",
					UniqueName:            "Guardian#4321",
					IconPath:              "/icons/steam.png",
					AlternateNames:        []string{"GuardianSteam"},
				},
			},
		}
		svc := NewService(store, nil, d2)

		results, hasMore, err := svc.Search(context.Background(), "Guardian", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !hasMore || len(results) != 2 {
			t.Fatalf("expected hasMore=true and 2 results, got hasMore=%v results=%+v", hasMore, results)
		}

		first := results[0]
		if !first.IsRecorded || first.UserID != "user-recorded" || len(first.Characters) != 1 {
			t.Fatalf("expected recorded user ranked first with characters, got %+v", first)
		}
		if first.UniqueName != "Guardian#4321" || first.IconPath != "/icons/steam.png" {
			t.Fatalf("expected merged Bungie UniqueName and IconPath, got %+v", first)
		}
		wantAlt := []string{"GuardianSteam", "GuardianOldSteam"}
		if !reflect.DeepEqual(first.AlternateNames, wantAlt) {
			t.Fatalf("expected merged AlternateNames=%v, got %v", wantAlt, first.AlternateNames)
		}
		if results[1].IsRecorded || results[1].PrimaryMembershipID != "pm-unrec-1" {
			t.Fatalf("expected unrecorded Bungie hit second, got %+v", results[1])
		}
	})

	t.Run("page > 0 skips local prefix query but still cross-references Bungie hits", func(t *testing.T) {
		store := &fakeStore{
			crossRefUsers: []domain.User{
				{
					ID:                  "user-page1",
					MemberID:            "bnet-p1",
					PrimaryMembershipID: "pm-p1",
					DisplayName:         "PageOneHero",
					UniqueName:          "PageOneHero#7777",
					Characters:          []domain.Character{hunter},
				},
			},
		}
		d2 := &fakeUserSearcher{
			hasMore: false,
			results: []domain.BungieUserSearchResult{
				{
					PrimaryMembershipID: "pm-p1",
					DisplayName:         "PageOneHero",
					UniqueName:          "PageOneHero#7777",
					AlternateNames:      []string{},
				},
			},
		}
		svc := NewService(store, nil, d2)

		results, hasMore, err := svc.Search(context.Background(), "PageOne", 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if hasMore || store.prefixCalls != 0 || store.crossRefCalls != 1 {
			t.Fatalf("expected hasMore=false prefixCalls=0 crossRefCalls=1, got %v/%d/%d", hasMore, store.prefixCalls, store.crossRefCalls)
		}
		if len(results) != 1 || !results[0].IsRecorded || results[0].UserID != "user-page1" {
			t.Fatalf("expected page 1 Bungie hit upgraded to recorded user, got %+v", results)
		}
	})

	t.Run("deterministic ranking across all tiers and preserves Bungie order for unrecorded hits", func(t *testing.T) {
		store := &fakeStore{
			prefixUsers: []domain.User{
				{ID: "u-rec-other", PrimaryMembershipID: "pm-3", DisplayName: "ApexZero", UniqueName: "ApexZero#3333"},
				{ID: "u-rec-display", PrimaryMembershipID: "pm-2", DisplayName: "Apex", UniqueName: "Apex#2222"},
				{ID: "u-rec-unique", PrimaryMembershipID: "pm-1", DisplayName: "ApexRec", UniqueName: "Apex#1234"},
			},
		}
		d2 := &fakeUserSearcher{
			results: []domain.BungieUserSearchResult{
				{PrimaryMembershipID: "pm-u1", DisplayName: "ApexZeta", UniqueName: "ApexZeta#8888", AlternateNames: []string{}},
				{PrimaryMembershipID: "pm-u2", DisplayName: "ApexAlpha", UniqueName: "ApexAlpha#9999", AlternateNames: []string{}},
				{PrimaryMembershipID: "pm-u-exact", DisplayName: "ApexUnrec", UniqueName: "apex#1234", AlternateNames: []string{}},
			},
		}
		svc := NewService(store, nil, d2)

		results, _, err := svc.Search(context.Background(), "APEX#1234", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gotIDs := make([]string, len(results))
		for i, r := range results {
			gotIDs[i] = r.PrimaryMembershipID
		}
		wantIDs := []string{"pm-1", "pm-u-exact", "pm-2", "pm-3", "pm-u1", "pm-u2"}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("expected ranking order %v, got %v", wantIDs, gotIDs)
		}

		results2, _, err := svc.Search(context.Background(), "apex", 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		gotIDs2 := make([]string, len(results2))
		for i, r := range results2 {
			gotIDs2[i] = r.PrimaryMembershipID
		}
		wantIDs2 := []string{"pm-2", "pm-1", "pm-3", "pm-u1", "pm-u2", "pm-u-exact"}
		if !reflect.DeepEqual(gotIDs2, wantIDs2) {
			t.Fatalf("expected displayName ranking order %v, got %v", wantIDs2, gotIDs2)
		}
	})

	t.Run("graceful degradation returns Firestore results and hasMore=false when Bungie fails", func(t *testing.T) {
		store := &fakeStore{
			prefixUsers: []domain.User{
				{
					ID:                  "user-local",
					PrimaryMembershipID: "pm-local",
					DisplayName:         "Weegee",
					UniqueName:          "Weegee#1234",
					Characters:          []domain.Character{hunter},
				},
			},
		}
		d2 := &fakeUserSearcher{err: domain.ErrDestinyUnavailable}
		svc := NewService(store, nil, d2)

		ctx := clog.NewContext(context.Background())
		results, hasMore, err := svc.Search(ctx, "Weegee", 0)
		if err != nil {
			t.Fatalf("expected graceful fallback without error, got %v", err)
		}
		if hasMore || len(results) != 1 || !results[0].IsRecorded || results[0].UserID != "user-local" || store.crossRefCalls != 0 {
			t.Fatalf("unexpected degraded search result: hasMore=%v results=%+v crossRefCalls=%d", hasMore, results, store.crossRefCalls)
		}
		if bag := clog.BagFromContext(ctx); bag == nil || !bag.HasWarning() {
			t.Errorf("expected clog FieldBag to record warning on Bungie degradation")
		}
	})

	t.Run("bounded Bungie timeout degrades promptly to recorded Firestore matches with warning", func(t *testing.T) {
		store := &fakeStore{
			prefixUsers: []domain.User{
				{
					ID:                  "user-timeout",
					PrimaryMembershipID: "pm-timeout",
					DisplayName:         "Weegee",
					UniqueName:          "Weegee#1234",
					Characters:          []domain.Character{hunter},
				},
			},
		}
		d2 := &fakeUserSearcher{
			searchFn: func(ctx context.Context, _ string, _ int32) ([]domain.BungieUserSearchResult, bool, error) {
				<-ctx.Done()
				return nil, false, ctx.Err()
			},
		}
		svc := &service{
			searcher:      d2,
			store:         store,
			bungieTimeout: 30 * time.Millisecond,
		}

		ctx := clog.NewContext(context.Background())
		start := time.Now()
		results, hasMore, err := svc.Search(ctx, "Weegee", 0)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("expected graceful degradation on Bungie timeout, got err=%v", err)
		}
		if elapsed > time.Second || hasMore || len(results) != 1 || results[0].UserID != "user-timeout" {
			t.Fatalf("unexpected timeout degradation: elapsed=%v hasMore=%v results=%+v", elapsed, hasMore, results)
		}
		if bag := clog.BagFromContext(ctx); bag == nil || !bag.HasWarning() {
			t.Errorf("expected clog FieldBag to record warning on Bungie timeout")
		}
	})

	t.Run("caller cancellation returns context.Canceled without false bungieDegraded warning", func(t *testing.T) {
		reqCtx, cancelReq := context.WithCancel(clog.NewContext(context.Background()))
		store := &fakeStore{}
		d2 := &fakeUserSearcher{
			searchFn: func(ctx context.Context, _ string, _ int32) ([]domain.BungieUserSearchResult, bool, error) {
				cancelReq()
				<-ctx.Done()
				return nil, false, ctx.Err()
			},
		}
		svc := NewService(store, nil, d2)

		_, _, err := svc.Search(reqCtx, "Weegee", 0)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on caller abort, got %v", err)
		}
		if bag := clog.BagFromContext(reqCtx); bag != nil && bag.HasWarning() {
			t.Errorf("expected no degradation warning on normal caller cancellation")
		}
	})

	t.Run("page 0 executes Firestore prefix query concurrently with Bungie search", func(t *testing.T) {
		firestoreStarted := make(chan struct{})
		bungieStarted := make(chan struct{})

		store := &fakeStore{
			prefixFn: func(_ context.Context, _ string, _ string) ([]domain.User, error) {
				close(firestoreStarted)
				select {
				case <-bungieStarted:
				case <-time.After(time.Second):
					return nil, errors.New("timed out waiting for concurrent Bungie search")
				}
				return []domain.User{{ID: "u-conc", PrimaryMembershipID: "pm-conc", DisplayName: "Conc"}}, nil
			},
		}
		d2 := &fakeUserSearcher{
			searchFn: func(_ context.Context, _ string, _ int32) ([]domain.BungieUserSearchResult, bool, error) {
				close(bungieStarted)
				select {
				case <-firestoreStarted:
				case <-time.After(time.Second):
					return nil, false, errors.New("timed out waiting for concurrent Firestore search")
				}
				return []domain.BungieUserSearchResult{}, false, nil
			},
		}
		svc := NewService(store, nil, d2)

		results, _, err := svc.Search(context.Background(), "Conc", 0)
		if err != nil {
			t.Fatalf("expected concurrent page 0 search to succeed, got %v", err)
		}
		if len(results) != 1 || results[0].PrimaryMembershipID != "pm-conc" {
			t.Fatalf("unexpected concurrent search results: %+v", results)
		}
	})

	t.Run("propagates Firestore error when local prefix search fails", func(t *testing.T) {
		store := &fakeStore{prefixErr: errors.New("firestore unavailable")}
		d2 := &fakeUserSearcher{}
		svc := NewService(store, nil, d2)

		if _, _, err := svc.Search(context.Background(), "Weegee", 0); err == nil {
			t.Fatal("expected error when Firestore fails")
		}
	})
}

func TestFindByCharacterIDs(t *testing.T) {
	t.Run("deduplicates trimmed character IDs and skips store on empty input", func(t *testing.T) {
		store := &fakeStore{
			charUsers: []domain.User{
				{ID: "u-1", DisplayName: "Alpha", CharacterIDs: []string{"char-1"}},
			},
		}
		svc := NewService(store, nil, nil)

		empty, err := svc.FindByCharacterIDs(context.Background(), []string{"", "   "})
		if err != nil || len(empty) != 0 || store.charLookupCalls != 0 {
			t.Fatalf("expected 0 calls and empty slice, got len=%d calls=%d err=%v", len(empty), store.charLookupCalls, err)
		}

		got, err := svc.FindByCharacterIDs(context.Background(), []string{" char-1 ", "char-1", "", "char-2"})
		if err != nil {
			t.Fatalf("FindByCharacterIDs failed: %v", err)
		}
		if store.charLookupCalls != 1 || !reflect.DeepEqual(store.capturedCharIDs, []string{"char-1", "char-2"}) {
			t.Fatalf("unexpected FindByCharacterIDs store call: calls=%d ids=%v", store.charLookupCalls, store.capturedCharIDs)
		}
		if len(got) != 1 || got[0].ID != "u-1" {
			t.Fatalf("unexpected users returned: %+v", got)
		}
	})
}

func TestSearchResultSetPipeline(t *testing.T) {
	bungieHits := []SearchResult{
		{
			PrimaryMembershipID:   "pm-1",
			BungieNetMembershipID: "bnet-1",
			DisplayName:           "Alpha",
			UniqueName:            "Alpha#1111",
			IconPath:              "/icons/alpha.png",
			Characters:            []domain.Character{},
		},
	}
	crossRef := []domain.User{
		{
			ID:                  "u-1",
			MemberID:            "bnet-1",
			PrimaryMembershipID: "pm-1",
			DisplayName:         "Alpha",
			UniqueName:          "Alpha",
			Characters:          []domain.Character{{ID: "char-1", Class: "Hunter"}},
		},
		{
			ID:                  "u-unmatched",
			MemberID:            "bnet-other",
			PrimaryMembershipID: "pm-other",
			DisplayName:         "UnmatchedCrossRef",
		},
	}
	recorded := []domain.User{
		{
			ID:                  "u-local-only",
			PrimaryMembershipID: "pm-local",
			DisplayName:         "AlphaLocal",
			UniqueName:          "AlphaLocal#2222",
		},
	}

	results, recordedCount := newSearchResultSet(
		"Alpha",
		withBungieHits(bungieHits),
		withRecordedEnrichment(crossRef),
		withRecordedUsers(recorded),
	).ranked()

	if recordedCount != 2 || len(results) != 2 {
		t.Fatalf("expected 2 recorded results (ignoring unmatched crossRef), got len=%d recorded=%d results=%+v", len(results), recordedCount, results)
	}
	if results[0].UserID != "u-1" || results[0].IconPath != "/icons/alpha.png" || results[0].UniqueName != "Alpha#1111" {
		t.Fatalf("expected enriched Bungie hit first, got %+v", results[0])
	}
	if len(results[0].Characters) != 1 || results[0].Characters[0].ID != "char-1" {
		t.Fatalf("expected non-empty recorded Characters to merge over empty non-nil slice, got %+v", results[0].Characters)
	}
	if results[1].UserID != "u-local-only" {
		t.Fatalf("expected local-only recorded user second, got %+v", results[1])
	}
}
