package user

import (
	"context"
	"oneTrick/core/domain"
	"oneTrick/set"
	"slices"
	"strings"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const defaultBungieSearchTimeout = 4 * time.Second

func (s *service) bungieSearchTimeout() time.Duration {
	if s.bungieTimeout > 0 {
		return s.bungieTimeout
	}
	return defaultBungieSearchTimeout
}

func (s *service) Search(ctx context.Context, query string, page int) ([]SearchResult, bool, error) {
	trimmed := strings.TrimSpace(query)
	qLower := strings.ToLower(trimmed)

	clog.Group(ctx, "userService.search").Fields(clog.Fields{
		"page":     page,
		"queryLen": len(trimmed),
	})

	if trimmed == "" || page < 0 {
		clog.Group(ctx, "userService.search").Fields(clog.Fields{
			"firestoreMatches": 0,
			"bungieMatches":    0,
			"recordedCount":    0,
			"returnedCount":    0,
			"hasMore":          false,
		})
		return []SearchResult{}, false, nil
	}

	var (
		firestoreUsers []domain.User
		firestoreErr   error
		wg             sync.WaitGroup
	)
	if page == 0 && s.store != nil {
		wg.Go(func() {
			firestoreUsers, firestoreErr = s.store.FindByPrefix(ctx, qLower, trimmed)
		})
	}

	var (
		bungieResults []SearchResult
		hasMore       bool
		bungieErr     error
	)
	if s.searcher != nil {
		bungieCtx, cancel := context.WithTimeout(ctx, s.bungieSearchTimeout())
		var domainHits []domain.BungieUserSearchResult
		domainHits, hasMore, bungieErr = s.searcher.SearchUsers(bungieCtx, trimmed, int32(page))
		cancel()
		if bungieErr == nil {
			bungieResults = toSearchResults(domainHits)
		}
	}

	wg.Wait()

	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if firestoreErr != nil {
		return nil, false, firestoreErr
	}
	if bungieErr != nil {
		clog.Group(ctx, "userService.search").Set("bungieDegraded", true).
			Warning("bungieSearchUnavailable", clog.Fields{"err": bungieErr.Error()})
		bungieResults = nil
		hasMore = false
	}

	crossRefUsers := make([]domain.User, 0)
	if len(bungieResults) > 0 && s.store != nil {
		bungieNetIDs := make([]string, 0, len(bungieResults))
		primaryIDs := make([]string, 0, len(bungieResults))
		for _, r := range bungieResults {
			if r.BungieNetMembershipID != "" {
				bungieNetIDs = append(bungieNetIDs, r.BungieNetMembershipID)
			}
			if r.PrimaryMembershipID != "" {
				primaryIDs = append(primaryIDs, r.PrimaryMembershipID)
			}
		}
		if len(bungieNetIDs) > 0 || len(primaryIDs) > 0 {
			var err error
			crossRefUsers, err = s.store.FindByMembershipIDs(ctx, bungieNetIDs, primaryIDs)
			if err != nil {
				return nil, false, err
			}
		}
	}

	results, recordedCount := newSearchResultSet(
		trimmed,
		withBungieHits(bungieResults),
		withRecordedEnrichment(crossRefUsers),
		withRecordedUsers(firestoreUsers),
	).ranked()

	clog.Group(ctx, "userService.search").Fields(clog.Fields{
		"firestoreMatches": len(firestoreUsers),
		"bungieMatches":    len(bungieResults),
		"recordedCount":    recordedCount,
		"returnedCount":    len(results),
		"hasMore":          hasMore,
	})
	return results, hasMore, nil
}

type rankedSearchResult struct {
	result      SearchResult
	bungieIndex int
}

type searchResultSet struct {
	query         string
	items         []rankedSearchResult
	byUserID      map[string]int
	byPrimaryID   map[string]int
	byBungieNetID map[string]int
}

type searchStep func(searchResultSet) searchResultSet

func newSearchResultSet(query string, steps ...searchStep) searchResultSet {
	s := searchResultSet{
		query:         query,
		items:         make([]rankedSearchResult, 0),
		byUserID:      make(map[string]int),
		byPrimaryID:   make(map[string]int),
		byBungieNetID: make(map[string]int),
	}
	for _, step := range steps {
		s = step(s)
	}
	return s
}

func withBungieHits(hits []SearchResult) searchStep {
	return func(s searchResultSet) searchResultSet {
		for idx, hit := range hits {
			s.addOrMerge(hit, idx)
		}
		return s
	}
}

func withRecordedEnrichment(users []domain.User) searchStep {
	return func(s searchResultSet) searchResultSet {
		for _, u := range users {
			s.mergeExisting(userToSearchResult(u))
		}
		return s
	}
}

func withRecordedUsers(users []domain.User) searchStep {
	return func(s searchResultSet) searchResultSet {
		for _, u := range users {
			s.addOrMerge(userToSearchResult(u), -1)
		}
		return s
	}
}

func (s *searchResultSet) findIndex(r SearchResult) (int, bool) {
	if r.UserID != "" {
		if idx, ok := s.byUserID[r.UserID]; ok {
			return idx, true
		}
	}
	if r.PrimaryMembershipID != "" {
		if idx, ok := s.byPrimaryID[r.PrimaryMembershipID]; ok {
			return idx, true
		}
	}
	if r.BungieNetMembershipID != "" {
		if idx, ok := s.byBungieNetID[r.BungieNetMembershipID]; ok {
			return idx, true
		}
	}
	return -1, false
}

func (s *searchResultSet) registerKeys(r SearchResult, idx int) {
	if r.UserID != "" {
		s.byUserID[r.UserID] = idx
	}
	if r.PrimaryMembershipID != "" {
		s.byPrimaryID[r.PrimaryMembershipID] = idx
	}
	if r.BungieNetMembershipID != "" {
		s.byBungieNetID[r.BungieNetMembershipID] = idx
	}
}

func (s *searchResultSet) mergeExisting(r SearchResult) {
	if r.AlternateNames == nil {
		r.AlternateNames = []string{}
	}
	existingIdx, found := s.findIndex(r)
	if !found {
		return
	}
	merged := mergeSearchResults(s.items[existingIdx].result, r)
	s.items[existingIdx].result = merged
	s.registerKeys(merged, existingIdx)
}

func (s *searchResultSet) addOrMerge(r SearchResult, bungieIndex int) {
	if r.AlternateNames == nil {
		r.AlternateNames = []string{}
	}
	if existingIdx, found := s.findIndex(r); found {
		merged := mergeSearchResults(s.items[existingIdx].result, r)
		s.items[existingIdx].result = merged
		if s.items[existingIdx].bungieIndex < 0 && bungieIndex >= 0 {
			s.items[existingIdx].bungieIndex = bungieIndex
		}
		s.registerKeys(merged, existingIdx)
		return
	}

	idx := len(s.items)
	s.items = append(s.items, rankedSearchResult{
		result:      r,
		bungieIndex: bungieIndex,
	})
	s.registerKeys(r, idx)
}

func (s searchResultSet) ranked() ([]SearchResult, int) {
	type sortEntry struct {
		result       SearchResult
		bungieIndex  int
		tier         int
		displayLower string
		uniqueLower  string
	}
	ranked := make([]sortEntry, len(s.items))
	for i, item := range s.items {
		ranked[i] = sortEntry{
			result:       item.result,
			bungieIndex:  item.bungieIndex,
			tier:         rankTier(item.result, s.query),
			displayLower: strings.ToLower(item.result.DisplayName),
			uniqueLower:  strings.ToLower(item.result.UniqueName),
		}
	}

	slices.SortStableFunc(ranked, func(a, b sortEntry) int {
		if a.tier != b.tier {
			return a.tier - b.tier
		}
		if !a.result.IsRecorded && !b.result.IsRecorded {
			if a.bungieIndex != b.bungieIndex {
				return a.bungieIndex - b.bungieIndex
			}
		}
		if c := strings.Compare(a.displayLower, b.displayLower); c != 0 {
			return c
		}
		if c := strings.Compare(a.uniqueLower, b.uniqueLower); c != 0 {
			return c
		}
		return strings.Compare(a.result.PrimaryMembershipID, b.result.PrimaryMembershipID)
	})

	results := make([]SearchResult, 0, len(ranked))
	recordedCount := 0
	for _, item := range ranked {
		if item.result.IsRecorded {
			recordedCount++
		}
		results = append(results, item.result)
	}
	return results, recordedCount
}

func userToSearchResult(u domain.User) SearchResult {
	uniqueName := strings.TrimSpace(u.UniqueName)
	if uniqueName == "" {
		uniqueName = strings.TrimSpace(u.DisplayName)
	}
	return SearchResult{
		IsRecorded:            true,
		UserID:                u.ID,
		BungieNetMembershipID: u.MemberID,
		PrimaryMembershipID:   u.PrimaryMembershipID,
		PrimaryMembershipType: u.PrimaryMembershipType(),
		DisplayName:           u.DisplayName,
		UniqueName:            uniqueName,
		AlternateNames:        collectUserAlternateNames(u.Memberships),
		Characters:            u.Characters,
	}
}

func mergeSearchResults(a SearchResult, b SearchResult) SearchResult {
	out := a
	if b.IsRecorded {
		out.IsRecorded = true
	}
	if out.UserID == "" && b.UserID != "" {
		out.UserID = b.UserID
	}
	if len(out.Characters) == 0 && len(b.Characters) > 0 {
		out.Characters = b.Characters
	}
	if out.PrimaryMembershipID == "" && b.PrimaryMembershipID != "" {
		out.PrimaryMembershipID = b.PrimaryMembershipID
	}
	if out.PrimaryMembershipType == 0 && b.PrimaryMembershipType > 0 {
		out.PrimaryMembershipType = b.PrimaryMembershipType
	}
	if out.BungieNetMembershipID == "" && b.BungieNetMembershipID != "" {
		out.BungieNetMembershipID = b.BungieNetMembershipID
	}
	if out.IconPath == "" && b.IconPath != "" {
		out.IconPath = b.IconPath
	}
	if out.DisplayName == "" && b.DisplayName != "" {
		out.DisplayName = b.DisplayName
	}
	out.UniqueName = preferUniqueName(out.UniqueName, b.UniqueName)
	out.AlternateNames = mergeUniqueStrings(out.AlternateNames, b.AlternateNames)
	return out
}

func preferUniqueName(a string, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	aHasDisc := strings.Contains(a, "#")
	bHasDisc := strings.Contains(b, "#")
	if aHasDisc && !bHasDisc {
		return a
	}
	if bHasDisc && !aHasDisc {
		return b
	}
	if a != "" {
		return a
	}
	return b
}

func rankTier(r SearchResult, query string) int {
	if strings.EqualFold(r.UniqueName, query) {
		if r.IsRecorded {
			return 0
		}
		return 1
	}
	if r.IsRecorded && strings.EqualFold(r.DisplayName, query) {
		return 2
	}
	if r.IsRecorded {
		return 3
	}
	return 4
}

func collectUserAlternateNames(memberships []domain.Membership) []string {
	names := set.NewOrdered[string]()
	for _, m := range memberships {
		if name := strings.TrimSpace(m.DisplayName); name != "" {
			names.Add(name)
		}
	}
	return names.ToSlice()
}

func mergeUniqueStrings(a []string, b []string) []string {
	merged := set.NewOrdered[string]()
	for _, item := range a {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			merged.Add(trimmed)
		}
	}
	for _, item := range b {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			merged.Add(trimmed)
		}
	}
	return merged.ToSlice()
}

func toSearchResults(hits []domain.BungieUserSearchResult) []SearchResult {
	out := make([]SearchResult, 0, len(hits))
	for _, r := range hits {
		alt := r.AlternateNames
		if alt == nil {
			alt = []string{}
		}
		out = append(out, SearchResult{
			IsRecorded:            false,
			BungieNetMembershipID: r.BungieNetMembershipID,
			PrimaryMembershipID:   r.PrimaryMembershipID,
			PrimaryMembershipType: r.PrimaryMembershipType,
			DisplayName:           r.DisplayName,
			UniqueName:            r.UniqueName,
			IconPath:              r.IconPath,
			AlternateNames:        alt,
		})
	}
	return out
}
