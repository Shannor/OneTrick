package auth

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
)

type fakeOAuthGateway struct {
	exchangeToken  domain.OAuthToken
	exchangeErr    error
	refreshToken   domain.OAuthToken
	refreshErr     error
	account        domain.BungieAccount
	accountErr     error
	capturedCode   string
	capturedRefTok string
	capturedAccTok string
	accountCalls   int
}

func (f *fakeOAuthGateway) ExchangeCode(_ context.Context, code string) (domain.OAuthToken, error) {
	f.capturedCode = code
	if f.exchangeErr != nil {
		return domain.OAuthToken{}, f.exchangeErr
	}
	return f.exchangeToken, nil
}

func (f *fakeOAuthGateway) RefreshAccessToken(_ context.Context, refreshToken string) (domain.OAuthToken, error) {
	f.capturedRefTok = refreshToken
	if f.refreshErr != nil {
		return domain.OAuthToken{}, f.refreshErr
	}
	return f.refreshToken, nil
}

func (f *fakeOAuthGateway) GetCurrentAccount(_ context.Context, accessToken string) (domain.BungieAccount, error) {
	f.accountCalls++
	f.capturedAccTok = accessToken
	if f.accountErr != nil {
		return domain.BungieAccount{}, f.accountErr
	}
	return f.account, nil
}

type fakeCharacterGateway struct {
	chars              []domain.Character
	err                error
	calls              int
	capturedPrimaryID  int64
	capturedMemberType int64
}

func (f *fakeCharacterGateway) GetCharacters(_ context.Context, primaryMembershipID int64, membershipType int64) ([]domain.Character, error) {
	f.calls++
	f.capturedPrimaryID = primaryMembershipID
	f.capturedMemberType = membershipType
	if f.err != nil {
		return nil, f.err
	}
	return f.chars, nil
}

type fakeUserAccounts struct {
	user             domain.User
	getErr           error
	createdUser      domain.User
	createErr        error
	createCalls      int
	capturedLookupID string

	mu                  sync.Mutex
	updateSearchCalls   atomic.Int32
	updateSearchUserID  string
	updateSearchDisplay string
	updateSearchUnique  string
	updateSearchErr     error
	updateSearchFn      func(ctx context.Context, userID, displayName, uniqueName string) error
}

func (f *fakeUserAccounts) GetUser(_ context.Context, lookupID string) (domain.User, error) {
	f.capturedLookupID = lookupID
	if f.getErr != nil {
		return domain.User{}, f.getErr
	}
	return f.user, nil
}

func (f *fakeUserAccounts) CreateUser(_ context.Context, u domain.User) (domain.User, error) {
	f.createCalls++
	if f.createErr != nil {
		return domain.User{}, f.createErr
	}
	if u.ID == "" {
		u.ID = "created-user-1"
	}
	f.createdUser = u
	return u, nil
}

func (f *fakeUserAccounts) UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error {
	f.updateSearchCalls.Add(1)
	f.mu.Lock()
	f.updateSearchUserID = userID
	f.updateSearchDisplay = displayName
	f.updateSearchUnique = uniqueName
	fn := f.updateSearchFn
	err := f.updateSearchErr
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, userID, displayName, uniqueName)
	}
	return err
}

func TestLoginWorkflow_FirstTimeUserProvisioning(t *testing.T) {
	t.Run("provisions cross-save user using primary membership type", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			oauth := &fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{
					AccessToken:      "acc-1",
					TokenType:        "Bearer",
					ExpiresIn:        3600,
					RefreshToken:     "ref-1",
					RefreshExpiresIn: 7776000,
					MembershipID:     "9999",
				},
				account: domain.BungieAccount{
					BungieNetMembershipID: "9999",
					DisplayName:           "TestGuardian",
					UniqueName:            "TestGuardian#1234",
					PrimaryMembershipID:   "4611686018499886480",
					DestinyMemberships: []domain.Membership{
						{ID: "12345", Type: 1, DisplayName: "XboxName"},
						{ID: "4611686018499886480", Type: 3, DisplayName: "SteamName"},
					},
				},
			}
			chars := &fakeCharacterGateway{
				chars: []domain.Character{
					{ID: "char-1", Class: "Titan", Light: 2010},
					{ID: "char-2", Class: "Hunter", Light: 2005},
				},
			}
			users := &fakeUserAccounts{
				getErr: ErrUserNotFound,
			}

			wf := NewLoginWorkflow(oauth, chars, users)
			res, err := wf.Login(context.Background(), "  valid-code  ")
			if err != nil {
				t.Fatalf("expected login to succeed, got: %v", err)
			}

			if oauth.capturedCode != "valid-code" || oauth.capturedAccTok != "acc-1" {
				t.Fatalf("unexpected oauth calls: code=%q accTok=%q", oauth.capturedCode, oauth.capturedAccTok)
			}
			if chars.capturedPrimaryID != 4611686018499886480 || chars.capturedMemberType != 3 {
				t.Fatalf("expected character fetch (4611686018499886480, 3), got (%d, %d)", chars.capturedPrimaryID, chars.capturedMemberType)
			}
			if users.createCalls != 1 {
				t.Fatalf("expected 1 CreateUser call, got %d", users.createCalls)
			}
			if users.createdUser.PrimaryMembershipID != "4611686018499886480" ||
				!reflect.DeepEqual(users.createdUser.CharacterIDs, []string{"char-1", "char-2"}) ||
				len(users.createdUser.Characters) != 2 ||
				!users.createdUser.LastUpdatedCharacters.Equal(now) {
				t.Fatalf("unexpected created user: %+v", users.createdUser)
			}
			if !res.IsNewUser || res.UserID != "created-user-1" || res.PrimaryMembershipID != "4611686018499886480" || !res.IssuedAt.Equal(now) {
				t.Fatalf("unexpected login result: %+v", res)
			}
		})
	})

	t.Run("falls back to first valid Destiny membership when cross-save is disabled", func(t *testing.T) {
		oauth := &fakeOAuthGateway{
			exchangeToken: domain.OAuthToken{
				AccessToken:  "acc-2",
				MembershipID: "9999",
			},
			account: domain.BungieAccount{
				BungieNetMembershipID: "9999",
				DisplayName:           "XboxGuardian",
				DestinyMemberships: []domain.Membership{
					{ID: "12345", Type: 1, DisplayName: "XboxGuardian"},
				},
			},
		}
		chars := &fakeCharacterGateway{
			chars: []domain.Character{{ID: "char-xbox", Class: "Warlock", Light: 2000}},
		}
		users := &fakeUserAccounts{getErr: ErrUserNotFound}

		wf := NewLoginWorkflow(oauth, chars, users)
		res, err := wf.Login(context.Background(), "valid-code")
		if err != nil {
			t.Fatalf("expected login to succeed, got: %v", err)
		}
		if chars.capturedPrimaryID != 12345 || chars.capturedMemberType != 1 {
			t.Fatalf("expected fallback membership (12345, 1), got (%d, %d)", chars.capturedPrimaryID, chars.capturedMemberType)
		}
		if res.PrimaryMembershipID != "12345" || !res.IsNewUser {
			t.Fatalf("unexpected login result: %+v", res)
		}
	})

	t.Run("returns ErrNoDestinyMembership when Bungie account has no Destiny memberships", func(t *testing.T) {
		oauth := &fakeOAuthGateway{
			exchangeToken: domain.OAuthToken{AccessToken: "acc-3", MembershipID: "9999"},
			account: domain.BungieAccount{
				BungieNetMembershipID: "9999",
				DisplayName:           "NoDestinyPlayer",
			},
		}
		chars := &fakeCharacterGateway{}
		users := &fakeUserAccounts{getErr: ErrUserNotFound}

		wf := NewLoginWorkflow(oauth, chars, users)
		_, err := wf.Login(context.Background(), "valid-code")
		if !errors.Is(err, ErrNoDestinyMembership) {
			t.Fatalf("expected ErrNoDestinyMembership, got %v", err)
		}
		if chars.calls != 0 || users.createCalls != 0 {
			t.Fatalf("expected no character fetch or user creation, got chars=%d create=%d", chars.calls, users.createCalls)
		}
	})

	t.Run("returns error when Bungie account is empty or primary membership ID is non-numeric", func(t *testing.T) {
		wfEmpty := NewLoginWorkflow(
			&fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "9999"},
				account:       domain.BungieAccount{},
			},
			&fakeCharacterGateway{},
			&fakeUserAccounts{getErr: ErrUserNotFound},
		)
		if _, err := wfEmpty.Login(context.Background(), "code"); err == nil {
			t.Fatal("expected error for empty BungieAccount")
		}

		wfBadID := NewLoginWorkflow(
			&fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "9999"},
				account: domain.BungieAccount{
					BungieNetMembershipID: "9999",
					PrimaryMembershipID:   "not-numeric",
					DestinyMemberships:    []domain.Membership{{ID: "not-numeric", Type: 3}},
				},
			},
			&fakeCharacterGateway{},
			&fakeUserAccounts{getErr: ErrUserNotFound},
		)
		if _, err := wfBadID.Login(context.Background(), "code"); err == nil {
			t.Fatal("expected error for non-numeric primary membership ID")
		}
	})

	t.Run("propagates Destiny unavailable error from character gateway", func(t *testing.T) {
		oauth := &fakeOAuthGateway{
			exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "9999"},
			account: domain.BungieAccount{
				BungieNetMembershipID: "9999",
				DestinyMemberships:    []domain.Membership{{ID: "12345", Type: 3}},
			},
		}
		chars := &fakeCharacterGateway{err: ErrDestinyUnavailable}
		users := &fakeUserAccounts{getErr: ErrUserNotFound}

		_, err := NewLoginWorkflow(oauth, chars, users).Login(context.Background(), "code")
		if !errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}
		if users.createCalls != 0 {
			t.Fatalf("expected CreateUser not to be called on character fetch error")
		}
	})
}

func TestLoginWorkflow_ReturningUserAndSearchBackfill(t *testing.T) {
	t.Run("returns existing user without extra Bungie calls or backfill when search fields exist", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			oauth := &fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{
					AccessToken:  "acc-existing",
					MembershipID: "bnet-1",
				},
			}
			chars := &fakeCharacterGateway{}
			users := &fakeUserAccounts{
				user: domain.User{
					ID:                  "user-42",
					MemberID:            "bnet-1",
					PrimaryMembershipID: "4611686018499886480",
					DisplayName:         "Weegee",
					DisplayNameLower:    "weegee",
					UniqueName:          "Weegee#1234",
					UniqueNameLower:     "weegee#1234",
				},
			}

			wf := NewLoginWorkflow(oauth, chars, users)
			res, err := wf.Login(context.Background(), "valid-code")
			if err != nil {
				t.Fatalf("expected login to succeed, got: %v", err)
			}
			synctest.Wait()

			if res.IsNewUser || res.UserID != "user-42" || res.PrimaryMembershipID != "4611686018499886480" {
				t.Fatalf("unexpected returning user result: %+v", res)
			}
			if oauth.accountCalls != 0 || chars.calls != 0 || users.createCalls != 0 {
				t.Fatalf("expected no provisioning calls for returning user, got account=%d chars=%d create=%d", oauth.accountCalls, chars.calls, users.createCalls)
			}
			if users.updateSearchCalls.Load() != 0 {
				t.Fatalf("expected 0 search-field backfill calls, got %d", users.updateSearchCalls.Load())
			}
		})
	})

	t.Run("triggers detached search-field backfill when DisplayNameLower or UniqueNameLower is missing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			oauth := &fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{
					AccessToken:  "acc-legacy",
					MembershipID: "bnet-legacy",
				},
			}
			users := &fakeUserAccounts{
				user: domain.User{
					ID:                  "user-legacy",
					MemberID:            "bnet-legacy",
					PrimaryMembershipID: "4611686018499886480",
					DisplayName:         "LegacyGuardian",
					UniqueName:          "LegacyGuardian#4321",
				},
			}

			wf := NewLoginWorkflow(oauth, &fakeCharacterGateway{}, users)
			res, err := wf.Login(context.Background(), "valid-code")
			if err != nil {
				t.Fatalf("expected login to succeed, got: %v", err)
			}
			synctest.Wait()

			if res.UserID != "user-legacy" || res.IsNewUser {
				t.Fatalf("unexpected result: %+v", res)
			}
			if users.updateSearchCalls.Load() != 1 {
				t.Fatalf("expected 1 UpdateSearchFields backfill call, got %d", users.updateSearchCalls.Load())
			}
			users.mu.Lock()
			gotID, gotDisplay, gotUnique := users.updateSearchUserID, users.updateSearchDisplay, users.updateSearchUnique
			users.mu.Unlock()
			if gotID != "user-legacy" || gotDisplay != "LegacyGuardian" || gotUnique != "LegacyGuardian#4321" {
				t.Fatalf("unexpected backfill args: id=%q display=%q unique=%q", gotID, gotDisplay, gotUnique)
			}
		})
	})

	t.Run("bounds detached search-field backfill with timeout when store stalls", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var ctxErr atomic.Value
			users := &fakeUserAccounts{
				user: domain.User{
					ID:                  "user-stalled",
					PrimaryMembershipID: "4611686018499886480",
					DisplayName:         "StalledGuardian",
				},
				updateSearchFn: func(ctx context.Context, _, _, _ string) error {
					<-ctx.Done()
					ctxErr.Store(ctx.Err())
					return ctx.Err()
				},
			}
			oauth := &fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "bnet-stalled"},
			}

			wf := NewLoginWorkflow(oauth, &fakeCharacterGateway{}, users)
			if _, err := wf.Login(context.Background(), "valid-code"); err != nil {
				t.Fatalf("expected login to succeed, got: %v", err)
			}

			time.Sleep(defaultSearchBackfillTimeout)
			synctest.Wait()

			if got, _ := ctxErr.Load().(error); !errors.Is(got, context.DeadlineExceeded) {
				t.Fatalf("expected backfill goroutine context to expire with DeadlineExceeded, got %v", got)
			}
		})
	})

	t.Run("propagates non-NotFound user lookup errors without provisioning", func(t *testing.T) {
		storeErr := errors.New("firestore unavailable")
		oauth := &fakeOAuthGateway{
			exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "bnet-1"},
		}
		users := &fakeUserAccounts{getErr: storeErr}

		_, err := NewLoginWorkflow(oauth, &fakeCharacterGateway{}, users).Login(context.Background(), "valid-code")
		if !errors.Is(err, storeErr) {
			t.Fatalf("expected store error %v, got %v", storeErr, err)
		}
		if oauth.accountCalls != 0 {
			t.Fatalf("expected GetCurrentAccount not to be called on unexpected GetUser error")
		}
	})
}

func TestLoginWorkflow_ErrorsAndRefreshToken(t *testing.T) {
	t.Run("Login rejects blank code and propagates OAuth credential errors", func(t *testing.T) {
		wf := NewLoginWorkflow(&fakeOAuthGateway{exchangeErr: ErrInvalidCredentials}, &fakeCharacterGateway{}, &fakeUserAccounts{})

		if _, err := wf.Login(context.Background(), "   "); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected ErrInvalidCredentials for blank code, got %v", err)
		}
		if _, err := wf.Login(context.Background(), "expired-code"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected ErrInvalidCredentials from gateway, got %v", err)
		}
	})

	t.Run("RefreshToken returns renewed credentials for existing user", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			oauth := &fakeOAuthGateway{
				refreshToken: domain.OAuthToken{
					AccessToken:      "acc-new",
					TokenType:        "Bearer",
					ExpiresIn:        3600,
					RefreshToken:     "ref-new",
					RefreshExpiresIn: 7776000,
					MembershipID:     "bnet-99",
				},
			}
			users := &fakeUserAccounts{
				user: domain.User{
					ID:                  "user-99",
					MemberID:            "bnet-99",
					PrimaryMembershipID: "4611686018499886480",
				},
			}

			wf := NewLoginWorkflow(oauth, &fakeCharacterGateway{}, users)
			res, err := wf.RefreshToken(context.Background(), "  ref-old  ")
			if err != nil {
				t.Fatalf("expected RefreshToken to succeed, got: %v", err)
			}
			if oauth.capturedRefTok != "ref-old" || users.capturedLookupID != "bnet-99" {
				t.Fatalf("unexpected calls: refTok=%q lookupID=%q", oauth.capturedRefTok, users.capturedLookupID)
			}
			if res.UserID != "user-99" || res.PrimaryMembershipID != "4611686018499886480" || res.Token.AccessToken != "acc-new" || res.IsNewUser || !res.IssuedAt.Equal(now) {
				t.Fatalf("unexpected RefreshToken result: %+v", res)
			}
		})
	})

	t.Run("RefreshToken maps blank token, OAuth errors, and missing users", func(t *testing.T) {
		wfEmpty := NewLoginWorkflow(&fakeOAuthGateway{}, &fakeCharacterGateway{}, &fakeUserAccounts{})
		if _, err := wfEmpty.RefreshToken(context.Background(), "  "); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected ErrInvalidCredentials for blank refresh token, got %v", err)
		}

		wfBadTok := NewLoginWorkflow(&fakeOAuthGateway{refreshErr: ErrInvalidCredentials}, &fakeCharacterGateway{}, &fakeUserAccounts{})
		if _, err := wfBadTok.RefreshToken(context.Background(), "stale-ref"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("expected ErrInvalidCredentials, got %v", err)
		}

		wfDown := NewLoginWorkflow(&fakeOAuthGateway{refreshErr: ErrDestinyUnavailable}, &fakeCharacterGateway{}, &fakeUserAccounts{})
		if _, err := wfDown.RefreshToken(context.Background(), "ref"); !errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}

		wfMissingUser := NewLoginWorkflow(
			&fakeOAuthGateway{refreshToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "ghost"}},
			&fakeCharacterGateway{},
			&fakeUserAccounts{getErr: ErrUserNotFound},
		)
		if _, err := wfMissingUser.RefreshToken(context.Background(), "ref"); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
	})

	t.Run("guards nil dependencies cleanly", func(t *testing.T) {
		if _, err := NewLoginWorkflow(nil, nil, nil).Login(context.Background(), "code"); err == nil {
			t.Fatal("expected error for nil oauth gateway in Login")
		}
		if _, err := NewLoginWorkflow(&fakeOAuthGateway{}, nil, nil).Login(context.Background(), "code"); err == nil {
			t.Fatal("expected error for nil user store in Login")
		}
		if _, err := NewLoginWorkflow(nil, nil, nil).RefreshToken(context.Background(), "ref"); err == nil {
			t.Fatal("expected error for nil oauth gateway in RefreshToken")
		}
		if _, err := NewLoginWorkflow(&fakeOAuthGateway{}, nil, nil).RefreshToken(context.Background(), "ref"); err == nil {
			t.Fatal("expected error for nil user store in RefreshToken")
		}
		wfNilChars := NewLoginWorkflow(
			&fakeOAuthGateway{
				exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "9999"},
				account: domain.BungieAccount{
					BungieNetMembershipID: "9999",
					DestinyMemberships:    []domain.Membership{{ID: "12345", Type: 3}},
				},
			},
			nil,
			&fakeUserAccounts{getErr: ErrUserNotFound},
		)
		if _, err := wfNilChars.Login(context.Background(), "code"); err == nil {
			t.Fatal("expected error for nil character gateway on new user provisioning")
		}
	})
}

func TestLoginWorkflow_WithSearchBackfillTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const customTimeout = 2 * time.Second
		expectedDeadline := time.Now().Add(customTimeout)
		var observedDeadline atomic.Pointer[time.Time]
		var ctxErr atomic.Value
		users := &fakeUserAccounts{
			user: domain.User{
				ID:                  "u-custom-timeout",
				MemberID:            "bnet-custom-timeout",
				PrimaryMembershipID: "4611686018499886480",
				DisplayName:         "CustomTimeout",
			},
			updateSearchFn: func(ctx context.Context, _, _, _ string) error {
				if deadline, ok := ctx.Deadline(); ok {
					observedDeadline.Store(new(deadline))
				}
				<-ctx.Done()
				ctxErr.Store(ctx.Err())
				return ctx.Err()
			},
		}
		oauth := &fakeOAuthGateway{
			exchangeToken: domain.OAuthToken{AccessToken: "acc", MembershipID: "bnet-custom-timeout"},
		}

		wf := NewLoginWorkflow(oauth, &fakeCharacterGateway{}, users, WithSearchBackfillTimeout(customTimeout))
		if _, err := wf.Login(t.Context(), "valid-code"); err != nil {
			t.Fatalf("expected login to succeed, got: %v", err)
		}

		time.Sleep(customTimeout)
		synctest.Wait()

		if gotDeadline := observedDeadline.Load(); gotDeadline == nil || !gotDeadline.Equal(expectedDeadline) {
			t.Fatalf("expected backfill deadline %v, got %v", expectedDeadline, gotDeadline)
		}
		if got, _ := ctxErr.Load().(error); !errors.Is(got, context.DeadlineExceeded) {
			t.Fatalf("expected backfill goroutine context to expire after %v, got %v", customTimeout, got)
		}
	})
}
