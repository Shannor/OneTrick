package firestore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	coreactivity "oneTrick/core/activity"
	"oneTrick/core/domain"
	corefireteam "oneTrick/core/fireteam"
	coresnapshot "oneTrick/core/snapshot"
	coretelemetry "oneTrick/core/telemetry"
	coreticker "oneTrick/core/ticker"
	coreuser "oneTrick/core/user"
	"oneTrick/set"
	"oneTrick/utils"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	usersCollection        = "users"
	userInBatchLimit       = 30
	userOrInBatchLimit     = 15
	userLookupInBatchLimit = 10 // Three lookup fields share Firestore’s 30-disjunction limit.
	userPrefixLimit        = 25
	legacyUsersCacheTTL    = 5 * time.Minute
	userPrefixHighEnd      = "\uf8ff"
)

type UserStore struct {
	db *firestore.Client

	// loadAllUsersFn defaults to scanning Firestore's users collection and can be overridden in unit tests.
	loadAllUsersFn func(ctx context.Context) ([]domain.User, error)

	refreshMu        sync.Mutex
	legacyMu         sync.RWMutex
	legacyUsers      []domain.User
	legacyExpiresAt  time.Time
	legacyAllIndexed bool
}

var (
	_ coreuser.Store           = (*UserStore)(nil)
	_ coreactivity.UserLookup  = (*UserStore)(nil)
	_ corefireteam.UserStore   = (*UserStore)(nil)
	_ coresnapshot.UserReader  = (*UserStore)(nil)
	_ coretelemetry.UserReader = (*UserStore)(nil)
	_ coreticker.UserReader    = (*UserStore)(nil)
)

func NewUserStore(db *firestore.Client) *UserStore {
	return &UserStore{db: db}
}

type userDoc struct {
	ID                    string          `firestore:"id"`
	MemberID              string          `firestore:"memberId"`
	PrimaryMembershipID   string          `firestore:"primaryMembershipId"`
	UniqueName            string          `firestore:"uniqueName"`
	DisplayName           string          `firestore:"displayName"`
	DisplayNameLower      string          `firestore:"displayNameLower"`
	UniqueNameLower       string          `firestore:"uniqueNameLower"`
	Memberships           []membershipDoc `firestore:"memberships"`
	CreatedAt             time.Time       `firestore:"createdAt"`
	CharacterIDs          []string        `firestore:"characterIds"`
	Characters            []characterDoc  `firestore:"characters"`
	LastUpdatedCharacters time.Time       `firestore:"lastUpdatedCharacters"`
}

type membershipDoc struct {
	ID          string `firestore:"id"`
	Type        int64  `firestore:"type"`
	DisplayName string `firestore:"displayName"`
}

// characterDoc preserves historical Firestore wire keys: "color" (not "emblemColor")
// and capitalized "Stats" (legacy api.Character lacked a firestore tag on Stats).
type characterDoc struct {
	ID                  string                  `firestore:"id"`
	Class               string                  `firestore:"class"`
	Race                string                  `firestore:"race"`
	CurrentTitle        string                  `firestore:"currentTitle"`
	Light               int64                   `firestore:"light"`
	EmblemURL           string                  `firestore:"emblemURL"`
	EmblemBackgroundURL string                  `firestore:"emblemBackgroundURL"`
	Color               colorDoc                `firestore:"color"`
	Stats               map[string]classStatDoc `firestore:"Stats,omitempty"`
}

type colorDoc struct {
	Red   int `firestore:"red"`
	Green int `firestore:"green"`
	Blue  int `firestore:"blue"`
	Alpha int `firestore:"alpha"`
}

type classStatDoc struct {
	Name            string `firestore:"name"`
	Description     string `firestore:"description"`
	Icon            string `firestore:"icon"`
	HasIcon         bool   `firestore:"hasIcon"`
	StatCategory    int    `firestore:"statCategory"`
	AggregationType int    `firestore:"aggregationType"`
	Value           int32  `firestore:"value"`
}

func (s *UserStore) GetUser(ctx context.Context, lookupID string) (domain.User, error) {
	lookupID = strings.TrimSpace(lookupID)
	if s.db == nil || lookupID == "" {
		return domain.User{}, domain.ErrUserNotFound
	}
	orFilter := firestore.OrFilter{
		Filters: []firestore.EntityFilter{
			firestore.PropertyFilter{Path: "id", Operator: "==", Value: lookupID},
			firestore.PropertyFilter{Path: "memberId", Operator: "==", Value: lookupID},
			firestore.PropertyFilter{Path: "primaryMembershipId", Operator: "==", Value: lookupID},
		},
	}

	iter := s.db.Collection(usersCollection).WhereEntity(orFilter).Limit(1).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return domain.User{}, err
		}
		var raw userDoc
		if err := doc.DataTo(&raw); err != nil {
			return domain.User{}, err
		}
		return fromUserDoc(raw, doc.Ref.ID), nil
	}
	return domain.User{}, domain.ErrUserNotFound
}

// FindByLookupIDs resolves each requested user or membership ID using the same
// indexed fields as GetUser. It returns successful matches alongside any
// errors encountered while reading the batches. Missing IDs are omitted.
func (s *UserStore) FindByLookupIDs(ctx context.Context, lookupIDs []string) (map[string]domain.User, error) {
	ids := utils.UniqueTrimmedStrings(lookupIDs)
	users := make(map[string]domain.User, len(ids))
	if s.db == nil {
		return users, nil
	}

	col := s.db.Collection(usersCollection)
	var lookupErr error
	for _, chunk := range utils.Chunk(ids, userLookupInBatchLimit) {
		filter := firestore.OrFilter{Filters: []firestore.EntityFilter{
			firestore.PropertyFilter{Path: "id", Operator: "in", Value: chunk},
			firestore.PropertyFilter{Path: "memberId", Operator: "in", Value: chunk},
			firestore.PropertyFilter{Path: "primaryMembershipId", Operator: "in", Value: chunk},
		}}
		docs, err := col.WhereEntity(filter).Documents(ctx).GetAll()
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			if ctx.Err() != nil {
				break
			}
			continue
		}

		requested := set.FromSlice(chunk)
		for _, doc := range docs {
			var raw userDoc
			if err := doc.DataTo(&raw); err != nil {
				lookupErr = errors.Join(lookupErr, fmt.Errorf("decode user %s: %w", doc.Ref.ID, err))
				continue
			}
			user := fromUserDoc(raw, doc.Ref.ID)
			for _, id := range [...]string{raw.ID, raw.MemberID, raw.PrimaryMembershipID} {
				if _, found := users[id]; !found && requested.Contains(id) {
					users[id] = user
				}
			}
		}
	}

	return users, lookupErr
}

func (s *UserStore) GetByIDs(ctx context.Context, userIDs []string) ([]domain.User, error) {
	uniqueIDs := utils.UniqueTrimmedStrings(userIDs)
	if s.db == nil || len(uniqueIDs) == 0 {
		return []domain.User{}, nil
	}

	col := s.db.Collection(usersCollection)
	results := make([]domain.User, 0, len(uniqueIDs))
	for _, chunk := range utils.Chunk(uniqueIDs, userInBatchLimit) {
		refs := make([]*firestore.DocumentRef, len(chunk))
		for i, id := range chunk {
			refs[i] = col.Doc(id)
		}
		docs, err := s.db.GetAll(ctx, refs)
		if err != nil {
			return nil, err
		}
		chunkUsers, err := decodeUserDocs(docs)
		if err != nil {
			return nil, err
		}
		results = append(results, chunkUsers...)
	}
	return results, nil
}

func (s *UserStore) GetAll(ctx context.Context) ([]domain.User, error) {
	if s.db == nil {
		return []domain.User{}, nil
	}
	docs, err := s.db.Collection(usersCollection).Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeUserDocs(docs)
}

func mergeUsersByID(existing map[string]domain.User, users []domain.User) map[string]domain.User {
	merged := make(map[string]domain.User, len(existing)+len(users))
	maps.Copy(merged, existing)
	for _, u := range users {
		if u.ID != "" {
			merged[u.ID] = u
		}
	}
	return merged
}

func (s *UserStore) FindByPrefix(ctx context.Context, queryLower string, rawTrimmed string) ([]domain.User, error) {
	if s.db == nil || queryLower == "" {
		return nil, nil
	}

	byID := make(map[string]domain.User)
	endBound := queryLower + userPrefixHighEnd

	displayDocs, err := s.db.Collection(usersCollection).
		Where("displayNameLower", ">=", queryLower).
		Where("displayNameLower", "<=", endBound).
		Limit(userPrefixLimit).
		Documents(ctx).
		GetAll()
	if err != nil {
		return nil, err
	}
	displayUsers, err := decodeUserDocs(displayDocs)
	if err != nil {
		return nil, err
	}
	byID = mergeUsersByID(byID, displayUsers)

	uniqueDocs, err := s.db.Collection(usersCollection).
		Where("uniqueNameLower", ">=", queryLower).
		Where("uniqueNameLower", "<=", endBound).
		Limit(userPrefixLimit).
		Documents(ctx).
		GetAll()
	if err != nil {
		return nil, err
	}
	uniqueUsers, err := decodeUserDocs(uniqueDocs)
	if err != nil {
		return nil, err
	}
	byID = mergeUsersByID(byID, uniqueUsers)

	if isASCIIDigits(rawTrimmed) {
		orFilter := firestore.OrFilter{
			Filters: []firestore.EntityFilter{
				firestore.PropertyFilter{Path: "memberId", Operator: "==", Value: rawTrimmed},
				firestore.PropertyFilter{Path: "primaryMembershipId", Operator: "==", Value: rawTrimmed},
			},
		}
		idDocs, err := s.db.Collection(usersCollection).
			WhereEntity(orFilter).
			Limit(userPrefixLimit).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, err
		}
		idUsers, err := decodeUserDocs(idDocs)
		if err != nil {
			return nil, err
		}
		byID = mergeUsersByID(byID, idUsers)
	}

	// Fallback for legacy Firestore user documents created before displayNameLower / uniqueNameLower existed.
	legacyUsers, err := s.getLegacyUnindexedUsers(ctx)
	if err == nil && len(legacyUsers) > 0 {
		byID = mergeUsersByID(byID, matchLegacyUsers(legacyUsers, queryLower, byID, userPrefixLimit))
	}

	results := make([]domain.User, 0, len(byID))
	for _, u := range byID {
		results = append(results, u)
	}
	return results, nil
}

func (s *UserStore) FindByMembershipIDs(ctx context.Context, bungieNetIDs []string, primaryMembershipIDs []string) ([]domain.User, error) {
	if s.db == nil {
		return nil, nil
	}

	byID := make(map[string]domain.User)

	for _, chunk := range utils.Chunk(utils.UniqueTrimmedStrings(bungieNetIDs), userInBatchLimit) {
		docs, err := s.db.Collection(usersCollection).
			Where("memberId", "in", chunk).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, err
		}
		users, err := decodeUserDocs(docs)
		if err != nil {
			return nil, err
		}
		byID = mergeUsersByID(byID, users)
	}

	for _, chunk := range utils.Chunk(utils.UniqueTrimmedStrings(primaryMembershipIDs), userInBatchLimit) {
		docs, err := s.db.Collection(usersCollection).
			Where("primaryMembershipId", "in", chunk).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, err
		}
		users, err := decodeUserDocs(docs)
		if err != nil {
			return nil, err
		}
		byID = mergeUsersByID(byID, users)
	}

	results := make([]domain.User, 0, len(byID))
	for _, u := range byID {
		results = append(results, u)
	}
	return results, nil
}

func (s *UserStore) FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error) {
	chunks := utils.Chunk(utils.UniqueTrimmedStrings(membershipIDs), userOrInBatchLimit)
	if s.db == nil || len(chunks) == 0 {
		return []domain.User{}, nil
	}

	byID := make(map[string]domain.User, len(membershipIDs))
	for _, chunk := range chunks {
		orFilter := firestore.OrFilter{
			Filters: []firestore.EntityFilter{
				firestore.PropertyFilter{Path: "primaryMembershipId", Operator: "in", Value: chunk},
				firestore.PropertyFilter{Path: "memberId", Operator: "in", Value: chunk},
			},
		}
		docs, err := s.db.Collection(usersCollection).
			WhereEntity(orFilter).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, err
		}
		users, err := decodeUserDocs(docs)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			if u.ID != "" {
				byID[u.ID] = u
			}
		}
	}

	results := make([]domain.User, 0, len(byID))
	for _, u := range byID {
		results = append(results, u)
	}
	return results, nil
}

func (s *UserStore) FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error) {
	chunks := utils.Chunk(utils.UniqueTrimmedStrings(characterIDs), userInBatchLimit)
	if s.db == nil || len(chunks) == 0 {
		return []domain.User{}, nil
	}

	byID := make(map[string]domain.User, len(characterIDs))
	for _, chunk := range chunks {
		docs, err := s.db.Collection(usersCollection).
			Where("characterIds", "array-contains-any", chunk).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, err
		}
		users, err := decodeUserDocs(docs)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			if u.ID != "" {
				byID[u.ID] = u
			}
		}
	}

	results := make([]domain.User, 0, len(byID))
	for _, u := range byID {
		results = append(results, u)
	}
	return results, nil
}

func (s *UserStore) Create(ctx context.Context, u domain.User) (domain.User, error) {
	if s.db == nil {
		return domain.User{}, errors.New("firestore client is nil")
	}
	ref := s.db.Collection(usersCollection).NewDoc()
	u.ID = ref.ID
	if _, err := ref.Set(ctx, toUserDoc(u)); err != nil {
		return domain.User{}, err
	}
	return u, nil
}

func (s *UserStore) UpdateCharacters(ctx context.Context, userID string, characters []domain.Character, characterIDs []string, updatedAt time.Time) error {
	if s.db == nil {
		return errors.New("firestore client is nil")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return domain.ErrUserNotFound
	}
	updates := []firestore.Update{
		{Path: "characterIds", Value: characterIDs},
		{Path: "characters", Value: toCharacterDocs(characters)},
		{Path: "lastUpdatedCharacters", Value: updatedAt},
	}
	if _, err := s.db.Collection(usersCollection).Doc(userID).Update(ctx, updates); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrUserNotFound
		}
		return fmt.Errorf("failed to update user characters: %w", err)
	}
	return nil
}

func (s *UserStore) UpdateCharactersIfUnchanged(
	ctx context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []domain.Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	if s.db == nil {
		return false, errors.New("firestore client is nil")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false, domain.ErrUserNotFound
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}

	ref := s.db.Collection(usersCollection).Doc(userID)
	updated := false
	err := s.db.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return domain.ErrUserNotFound
			}
			return fmt.Errorf("failed to load user for conditional character update: %w", err)
		}
		var raw userDoc
		if err := doc.DataTo(&raw); err != nil {
			return fmt.Errorf("failed to decode user for conditional character update: %w", err)
		}
		storedAt := raw.LastUpdatedCharacters.UTC().Truncate(time.Microsecond)
		expectedAt := expectedUpdatedAt.UTC().Truncate(time.Microsecond)
		if !storedAt.Equal(expectedAt) || observedAt.UTC().Before(storedAt) {
			updated = false
			return nil
		}
		updates := []firestore.Update{
			{Path: "characterIds", Value: characterIDs},
			{Path: "characters", Value: toCharacterDocs(characters)},
			{Path: "lastUpdatedCharacters", Value: observedAt.UTC()},
		}
		if err := tx.Update(ref, updates); err != nil {
			return fmt.Errorf("failed to update user characters: %w", err)
		}
		updated = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return updated, nil
}

func (s *UserStore) UpdateSearchFields(ctx context.Context, userID string, displayNameLower string, uniqueNameLower string) error {
	if s.db == nil {
		return errors.New("firestore client is nil")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return domain.ErrUserNotFound
	}
	updates := []firestore.Update{
		{Path: "displayNameLower", Value: displayNameLower},
		{Path: "uniqueNameLower", Value: uniqueNameLower},
	}
	if _, err := s.db.Collection(usersCollection).Doc(userID).Update(ctx, updates); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrUserNotFound
		}
		return fmt.Errorf("failed to update user search fields: %w", err)
	}
	s.evictLegacyUser(userID)
	return nil
}

func (s *UserStore) evictLegacyUser(userID string) {
	if userID == "" {
		return
	}
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	if len(s.legacyUsers) == 0 {
		return
	}
	filtered := make([]domain.User, 0, len(s.legacyUsers))
	for _, u := range s.legacyUsers {
		if u.ID != userID {
			filtered = append(filtered, u)
		}
	}
	s.legacyUsers = filtered
	if !s.legacyExpiresAt.IsZero() && len(s.legacyUsers) == 0 {
		s.legacyAllIndexed = true
	}
}

func (s *UserStore) getLegacyUnindexedUsers(ctx context.Context) ([]domain.User, error) {
	now := time.Now()
	s.legacyMu.RLock()
	if s.legacyAllIndexed {
		s.legacyMu.RUnlock()
		return nil, nil
	}
	if !s.legacyExpiresAt.IsZero() && now.Before(s.legacyExpiresAt) {
		cached := s.legacyUsers
		s.legacyMu.RUnlock()
		return cached, nil
	}
	s.legacyMu.RUnlock()

	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	now = time.Now()
	s.legacyMu.RLock()
	if s.legacyAllIndexed {
		s.legacyMu.RUnlock()
		return nil, nil
	}
	if !s.legacyExpiresAt.IsZero() && now.Before(s.legacyExpiresAt) {
		cached := s.legacyUsers
		s.legacyMu.RUnlock()
		return cached, nil
	}
	s.legacyMu.RUnlock()

	allUsers, err := s.loadAllUsers(ctx)
	if err != nil {
		return nil, err
	}

	legacy := make([]domain.User, 0)
	for _, u := range allUsers {
		if u.NeedsSearchFieldBackfill() {
			legacy = append(legacy, u)
		}
	}

	s.legacyMu.Lock()
	s.legacyUsers = legacy
	s.legacyExpiresAt = now.Add(legacyUsersCacheTTL)
	if len(legacy) == 0 {
		s.legacyAllIndexed = true
	}
	s.legacyMu.Unlock()

	return legacy, nil
}

func (s *UserStore) loadAllUsers(ctx context.Context) ([]domain.User, error) {
	if s.loadAllUsersFn != nil {
		return s.loadAllUsersFn(ctx)
	}
	return s.GetAll(ctx)
}

func matchLegacyUsers(legacyUsers []domain.User, queryLower string, existing map[string]domain.User, limit int) []domain.User {
	if limit <= 0 || queryLower == "" {
		return nil
	}
	matched := make([]domain.User, 0)
	for _, u := range legacyUsers {
		if len(matched) >= limit {
			break
		}
		if _, exists := existing[u.ID]; exists {
			continue
		}
		dLower := strings.ToLower(strings.TrimSpace(u.DisplayName))
		uLower := strings.ToLower(strings.TrimSpace(u.UniqueName))
		if strings.HasPrefix(dLower, queryLower) || strings.HasPrefix(uLower, queryLower) {
			matched = append(matched, u)
		}
	}
	return matched
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func decodeUserDocs(docs []*firestore.DocumentSnapshot) ([]domain.User, error) {
	out := make([]domain.User, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		var raw userDoc
		if err := doc.DataTo(&raw); err != nil {
			return nil, fmt.Errorf("failed to convert doc %s: %w", doc.Ref.ID, err)
		}
		out = append(out, fromUserDoc(raw, doc.Ref.ID))
	}
	return out, nil
}

func toUserDoc(u domain.User) userDoc {
	return userDoc{
		ID:                    u.ID,
		MemberID:              u.MemberID,
		PrimaryMembershipID:   u.PrimaryMembershipID,
		UniqueName:            u.UniqueName,
		DisplayName:           u.DisplayName,
		DisplayNameLower:      u.DisplayNameLower,
		UniqueNameLower:       u.UniqueNameLower,
		Memberships:           toMembershipDocs(u.Memberships),
		CreatedAt:             u.CreatedAt,
		CharacterIDs:          u.CharacterIDs,
		Characters:            toCharacterDocs(u.Characters),
		LastUpdatedCharacters: u.LastUpdatedCharacters,
	}
}

func fromUserDoc(raw userDoc, docID string) domain.User {
	id := raw.ID
	if id == "" {
		id = docID
	}
	return domain.User{
		ID:                    id,
		MemberID:              raw.MemberID,
		PrimaryMembershipID:   raw.PrimaryMembershipID,
		UniqueName:            raw.UniqueName,
		DisplayName:           raw.DisplayName,
		DisplayNameLower:      raw.DisplayNameLower,
		UniqueNameLower:       raw.UniqueNameLower,
		Memberships:           fromMembershipDocs(raw.Memberships),
		CreatedAt:             raw.CreatedAt,
		CharacterIDs:          raw.CharacterIDs,
		Characters:            fromCharacterDocs(raw.Characters),
		LastUpdatedCharacters: raw.LastUpdatedCharacters,
	}
}

func toMembershipDocs(memberships []domain.Membership) []membershipDoc {
	if memberships == nil {
		return nil
	}
	out := make([]membershipDoc, 0, len(memberships))
	for _, m := range memberships {
		out = append(out, membershipDoc{
			ID:          m.ID,
			Type:        m.Type,
			DisplayName: m.DisplayName,
		})
	}
	return out
}

func fromMembershipDocs(docs []membershipDoc) []domain.Membership {
	if docs == nil {
		return nil
	}
	out := make([]domain.Membership, 0, len(docs))
	for _, d := range docs {
		out = append(out, domain.Membership{
			ID:          d.ID,
			Type:        d.Type,
			DisplayName: d.DisplayName,
		})
	}
	return out
}

func toCharacterDocs(chars []domain.Character) []characterDoc {
	if chars == nil {
		return nil
	}
	out := make([]characterDoc, 0, len(chars))
	for _, c := range chars {
		var stats map[string]classStatDoc
		if c.Stats != nil {
			stats = make(map[string]classStatDoc, len(c.Stats))
			for k, st := range c.Stats {
				stats[k] = classStatDoc{
					Name:            st.Name,
					Description:     st.Description,
					Icon:            st.Icon,
					HasIcon:         st.HasIcon,
					StatCategory:    st.StatCategory,
					AggregationType: st.AggregationType,
					Value:           st.Value,
				}
			}
		}
		out = append(out, characterDoc{
			ID:                  c.ID,
			Class:               c.Class,
			Race:                c.Race,
			CurrentTitle:        c.CurrentTitle,
			Light:               c.Light,
			EmblemURL:           c.EmblemURL,
			EmblemBackgroundURL: c.EmblemBackgroundURL,
			Color: colorDoc{
				Red:   c.EmblemColor.Red,
				Green: c.EmblemColor.Green,
				Blue:  c.EmblemColor.Blue,
				Alpha: c.EmblemColor.Alpha,
			},
			Stats: stats,
		})
	}
	return out
}

func fromCharacterDocs(docs []characterDoc) []domain.Character {
	if docs == nil {
		return nil
	}
	out := make([]domain.Character, 0, len(docs))
	for _, d := range docs {
		var stats map[string]domain.ClassStat
		if d.Stats != nil {
			stats = make(map[string]domain.ClassStat, len(d.Stats))
			for k, st := range d.Stats {
				stats[k] = domain.ClassStat{
					Name:            st.Name,
					Description:     st.Description,
					Icon:            st.Icon,
					HasIcon:         st.HasIcon,
					StatCategory:    st.StatCategory,
					AggregationType: st.AggregationType,
					Value:           st.Value,
				}
			}
		}
		out = append(out, domain.Character{
			ID:                  d.ID,
			Class:               d.Class,
			Race:                d.Race,
			CurrentTitle:        d.CurrentTitle,
			Light:               d.Light,
			EmblemURL:           d.EmblemURL,
			EmblemBackgroundURL: d.EmblemBackgroundURL,
			EmblemColor: domain.Color{
				Red:   d.Color.Red,
				Green: d.Color.Green,
				Blue:  d.Color.Blue,
				Alpha: d.Color.Alpha,
			},
			Stats: stats,
		})
	}
	return out
}
