package auth

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const defaultSearchBackfillTimeout = 15 * time.Second

type LoginWorkflow interface {
	VerifyPrincipal(ctx context.Context, accessToken string) (domain.User, error)
	Login(ctx context.Context, code string) (Result, error)
	RefreshToken(ctx context.Context, refreshToken string) (Result, error)
}

type Option func(*loginWorkflow)

func WithSearchBackfillTimeout(timeout time.Duration) Option {
	return func(w *loginWorkflow) {
		if timeout > 0 {
			w.searchBackfillTimeout = timeout
		}
	}
}

type loginWorkflow struct {
	oauth                 OAuthGateway
	characters            CharacterGateway
	users                 UserAccounts
	searchBackfillTimeout time.Duration
}

var _ LoginWorkflow = (*loginWorkflow)(nil)

func NewLoginWorkflow(oauth OAuthGateway, characters CharacterGateway, users UserAccounts, opts ...Option) LoginWorkflow {
	wf := &loginWorkflow{
		oauth:                 oauth,
		characters:            characters,
		users:                 users,
		searchBackfillTimeout: defaultSearchBackfillTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(wf)
		}
	}
	return wf
}

func (w *loginWorkflow) VerifyPrincipal(ctx context.Context, accessToken string) (domain.User, error) {
	if strings.TrimSpace(accessToken) == "" {
		return domain.User{}, ErrInvalidCredentials
	}
	account, err := w.oauth.GetCurrentAccount(ctx, accessToken)
	if err != nil {
		return domain.User{}, err
	}
	memberID := account.BungieNetMembershipID
	if memberID == "" {
		return domain.User{}, ErrInvalidCredentials
	}
	principal, err := w.users.GetUser(ctx, memberID)
	if err != nil {
		return domain.User{}, err
	}
	if principal.ID == "" || principal.MemberID != memberID {
		return domain.User{}, ErrInvalidCredentials
	}
	return principal, nil
}

func (w *loginWorkflow) Login(ctx context.Context, code string) (Result, error) {
	code = strings.TrimSpace(code)
	clog.Group(ctx, "authWorkflow.login").Set("codeLen", len(code))

	if code == "" {
		return Result{}, fmt.Errorf("%w: authorization code is required", ErrInvalidCredentials)
	}
	if w.oauth == nil {
		return Result{}, errors.New("oauth gateway not configured")
	}
	if w.users == nil {
		return Result{}, errors.New("user accounts not configured")
	}

	token, err := w.oauth.ExchangeCode(ctx, code)
	if err != nil {
		return Result{}, err
	}

	existingUser, err := w.users.GetUser(ctx, token.MembershipID)
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return Result{}, err
	}
	if err == nil {
		clog.Group(ctx, "authWorkflow.login").Fields(clog.Fields{
			"userId":       existingUser.ID,
			"membershipId": token.MembershipID,
			"isNewUser":    false,
		})
		if existingUser.NeedsSearchFieldBackfill() {
			w.backfillSearchFieldsAsync(ctx, existingUser)
		}
		return Result{
			Token:               token,
			UserID:              existingUser.ID,
			PrimaryMembershipID: existingUser.PrimaryMembershipID,
			IsNewUser:           false,
			IssuedAt:            time.Now(),
		}, nil
	}

	account, err := w.oauth.GetCurrentAccount(ctx, token.AccessToken)
	if err != nil {
		return Result{}, err
	}
	if account.IsEmpty() {
		return Result{}, errors.New("failed to fetch user data")
	}

	u, membershipType := account.ResolveUser(token.MembershipID)
	clog.Group(ctx, "authWorkflow.login").Fields(clog.Fields{
		"membershipId":        token.MembershipID,
		"primaryMembershipId": u.PrimaryMembershipID,
		"membershipType":      membershipType,
		"numMemberships":      len(u.Memberships),
		"isNewUser":           true,
	})

	if u.PrimaryMembershipID == "" || membershipType <= 0 {
		return Result{}, ErrNoDestinyMembership
	}

	primaryMembershipID, err := strconv.ParseInt(u.PrimaryMembershipID, 10, 64)
	if err != nil {
		return Result{}, fmt.Errorf("invalid primary membership ID: %w", err)
	}
	if w.characters == nil {
		return Result{}, errors.New("character gateway not configured")
	}

	chars, err := w.characters.GetCharacters(ctx, primaryMembershipID, membershipType)
	if err != nil {
		return Result{}, err
	}

	u.CharacterIDs = domain.CharacterIDsFrom(chars)
	u.Characters = chars
	u.LastUpdatedCharacters = time.Now()

	created, err := w.users.CreateUser(ctx, u)
	if err != nil {
		return Result{}, err
	}

	clog.Group(ctx, "authWorkflow.login").Set("userId", created.ID)
	return Result{
		Token:               token,
		UserID:              created.ID,
		PrimaryMembershipID: created.PrimaryMembershipID,
		IsNewUser:           true,
		IssuedAt:            time.Now(),
	}, nil
}

func (w *loginWorkflow) RefreshToken(ctx context.Context, refreshToken string) (Result, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	clog.Group(ctx, "authWorkflow.refreshToken").Set("refreshTokenLen", len(refreshToken))

	if refreshToken == "" {
		return Result{}, fmt.Errorf("%w: refresh token is required", ErrInvalidCredentials)
	}
	if w.oauth == nil {
		return Result{}, errors.New("oauth gateway not configured")
	}
	if w.users == nil {
		return Result{}, errors.New("user accounts not configured")
	}

	token, err := w.oauth.RefreshAccessToken(ctx, refreshToken)
	if err != nil {
		return Result{}, err
	}

	existingUser, err := w.users.GetUser(ctx, token.MembershipID)
	if err != nil {
		return Result{}, err
	}

	clog.Group(ctx, "authWorkflow.refreshToken").Fields(clog.Fields{
		"userId":       existingUser.ID,
		"membershipId": token.MembershipID,
	})
	return Result{
		Token:               token,
		UserID:              existingUser.ID,
		PrimaryMembershipID: existingUser.PrimaryMembershipID,
		IsNewUser:           false,
		IssuedAt:            time.Now(),
	}, nil
}

func (w *loginWorkflow) backfillSearchFieldsAsync(ctx context.Context, u domain.User) {
	uID := u.ID
	dName := u.DisplayName
	uName := u.UniqueName
	clog.Go(ctx, "backfill-user-search-fields-bg", func(bgCtx context.Context) error {
		backfillCtx, cancel := context.WithTimeout(bgCtx, w.searchBackfillTimeout)
		defer cancel()
		clog.Group(backfillCtx, "authWorkflow.backfillSearchFields").Set("userId", uID)
		return w.users.UpdateSearchFields(backfillCtx, uID, dName, uName)
	})
}
