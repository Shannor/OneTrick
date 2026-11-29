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

	clog.WithGroupFields(ctx, "userService.search", clog.Fields{
		"page":     page,
		"queryLen": len(trimmed),
	})

	if trimmed == "" || page < 0 {
		clog.WithGroupFields(ctx, "userService.search", clog.Fields{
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
		wg.Add(1)
		go func() {
			defer wg.Done()
			firestoreUsers, firestoreErr = s.store.FindByPrefix(ctx, qLower, trimmed)
		}()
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
		clog.WithGroupFields(ctx, "userService.search", clog.Fields{
			"bungieDegraded": true,
			"warning":        bungieErr.Error(),
		})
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

	recordedByPrimary := make(map[string]domain.User, len(firestoreUsers)+len(crossRefUsers))
	recordedByMember := make(map[string]domain.User, len(firestoreUsers)+len(crossRefUsers))
	indexUser := func(u domain.User) {
		if u.PrimaryMembershipID != "" {
			recordedByPrimary[u.PrimaryMembershipID] = u
		}
		if u.MemberID != "" {
			recordedByMember[u.MemberID] = u
		}
	}
	for _, u := range firestoreUsers {
		indexUser(u)
	}
	for _, u := range crossRefUsers {
		indexUser(u)
	}

	deduper := newSearchResultDeduper()

	for idx, hit := range bungieResults {
		matchedUser, matched := matchRecordedUser(hit, recordedByPrimary, recordedByMember)
		if matched {
			hit = mergeBungieWithUser(hit, matchedUser)
		}
		deduper.addOrMerge(hit, idx)
	}

	for _, u := range firestoreUsers {
		deduper.addOrMerge(userToSearchResult(u), -1)
	}

	ranked := deduper.items
	slices.SortStableFunc(ranked, func(a, b rankedSearchResult) int {
		ra := rankTier(a.result, trimmed)
		rb := rankTier(b.result, trimmed)
		if ra != rb {
			return ra - rb
		}
		if !a.result.IsRecorded && !b.result.IsRecorded {
			if a.bungieIndex != b.bungieIndex {
				return a.bungieIndex - b.bungieIndex
			}
		}
		if c := strings.Compare(strings.ToLower(a.result.DisplayName), strings.ToLower(b.result.DisplayName)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.result.UniqueName), strings.ToLower(b.result.UniqueName)); c != 0 {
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

	clog.WithGroupFields(ctx, "userService.search", clog.Fields{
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

type searchResultDeduper struct {
	items         []rankedSearchResult
	byUserID      map[string]int
	byPrimaryID   map[string]int
	byBungieNetID map[string]int
}

func newSearchResultDeduper() *searchResultDeduper {
	return &searchResultDeduper{
		items:         make([]rankedSearchResult, 0),
		byUserID:      make(map[string]int),
		byPrimaryID:   make(map[string]int),
		byBungieNetID: make(map[string]int),
	}
}

func (d *searchResultDeduper) findIndex(r SearchResult) (int, bool) {
	if r.UserID != "" {
		if idx, ok := d.byUserID[r.UserID]; ok {
			return idx, true
		}
	}
	if r.PrimaryMembershipID != "" {
		if idx, ok := d.byPrimaryID[r.PrimaryMembershipID]; ok {
			return idx, true
		}
	}
	if r.BungieNetMembershipID != "" {
		if idx, ok := d.byBungieNetID[r.BungieNetMembershipID]; ok {
			return idx, true
		}
	}
	return -1, false
}

func (d *searchResultDeduper) registerKeys(r SearchResult, idx int) {
	if r.UserID != "" {
		d.byUserID[r.UserID] = idx
	}
	if r.PrimaryMembershipID != "" {
		d.byPrimaryID[r.PrimaryMembershipID] = idx
	}
	if r.BungieNetMembershipID != "" {
		d.byBungieNetID[r.BungieNetMembershipID] = idx
	}
}

func (d *searchResultDeduper) addOrMerge(r SearchResult, bungieIndex int) {
	if r.AlternateNames == nil {
		r.AlternateNames = []string{}
	}
	if existingIdx, found := d.findIndex(r); found {
		merged := mergeSearchResults(d.items[existingIdx].result, r)
		d.items[existingIdx].result = merged
		if d.items[existingIdx].bungieIndex < 0 && bungieIndex >= 0 {
			d.items[existingIdx].bungieIndex = bungieIndex
		}
		d.registerKeys(merged, existingIdx)
		return
	}

	idx := len(d.items)
	d.items = append(d.items, rankedSearchResult{
		result:      r,
		bungieIndex: bungieIndex,
	})
	d.registerKeys(r, idx)
}

func matchRecordedUser(hit SearchResult, byPrimary map[string]domain.User, byMember map[string]domain.User) (domain.User, bool) {
	if hit.PrimaryMembershipID != "" {
		if u, ok := byPrimary[hit.PrimaryMembershipID]; ok {
			return u, true
		}
	}
	if hit.BungieNetMembershipID != "" {
		if u, ok := byMember[hit.BungieNetMembershipID]; ok {
			return u, true
		}
	}
	return domain.User{}, false
}

func userToSearchResult(u domain.User) SearchResult {
	chars := u.Characters
	if chars == nil {
		chars = []domain.Character{}
	}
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
		Characters:            chars,
	}
}

func mergeBungieWithUser(bungieHit SearchResult, u domain.User) SearchResult {
	return mergeSearchResults(bungieHit, userToSearchResult(u))
}

func mergeSearchResults(a SearchResult, b SearchResult) SearchResult {
	out := a
	if b.IsRecorded {
		out.IsRecorded = true
	}
	if out.UserID == "" && b.UserID != "" {
		out.UserID = b.UserID
	}
	if out.Characters == nil && b.Characters != nil {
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
