package session

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"oneTrick/core/domain"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lastSnapshotRecord struct {
	snapshotID string
	hash       string
	metaHash   string
	recordedAt time.Time
}

type fakeSessionStore struct {
	mu                           sync.Mutex
	docs                         map[string]domain.Session
	updatedAt                    map[string]time.Time
	lastSnapshots                map[string]lastSnapshotRecord
	getCalls                     atomic.Int32
	writes                       atomic.Int32
	lastListLimit                atomic.Int32
	lastListOffset               atomic.Int32
	lastCompletedWindowCount     atomic.Int32
	lastSnapshotWriteHasDeadline atomic.Bool
	compEndWriteHasDeadline      atomic.Bool
	unfilteredCompletedWindow    bool
	updateMetadataErr            error
	completeErr                  error
	deleteErr                    error
}

func newFakeSessionStore() *fakeSessionStore {
	return &fakeSessionStore{
		docs:          make(map[string]domain.Session),
		updatedAt:     make(map[string]time.Time),
		lastSnapshots: make(map[string]lastSnapshotRecord),
	}
}

func cloneDomainSession(s domain.Session) domain.Session {
	cp := s
	if s.AggregateIDs != nil {
		cp.AggregateIDs = slices.Clone(s.AggregateIDs)
	}
	if s.CompTracking != nil {
		ctCopy := *s.CompTracking
		if s.CompTracking.Start != nil {
			startCopy := *s.CompTracking.Start
			ctCopy.Start = &startCopy
		}
		if s.CompTracking.End != nil {
			endCopy := *s.CompTracking.End
			ctCopy.End = &endCopy
		}
		if s.CompTracking.PointDelta != nil {
			d := *s.CompTracking.PointDelta
			ctCopy.PointDelta = &d
		}
		cp.CompTracking = &ctCopy
	}
	if s.Summary != nil {
		sumCopy := *s.Summary
		sumCopy.ModesPlayed = slices.Clone(s.Summary.ModesPlayed)
		sumCopy.TopWeapons = slices.Clone(s.Summary.TopWeapons)
		sumCopy.Companions = slices.Clone(s.Summary.Companions)
		cp.Summary = &sumCopy
	}
	return cp
}

func (f *fakeSessionStore) Get(_ context.Context, sessionID string) (domain.Session, error) {
	f.getCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.docs[sessionID]
	if !ok {
		return domain.Session{}, ErrNotFound
	}
	return cloneDomainSession(s), nil
}

func (f *fakeSessionStore) GetWithMeta(_ context.Context, sessionID string) (domain.SessionWithMeta, error) {
	f.getCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.docs[sessionID]
	if !ok {
		return domain.SessionWithMeta{}, ErrNotFound
	}
	var upd *time.Time
	if ts, exists := f.updatedAt[sessionID]; exists {
		t := ts
		upd = &t
	}
	rec := f.lastSnapshots[sessionID]
	return domain.SessionWithMeta{
		Session:                cloneDomainSession(s),
		Revision:               f.updatedAt[sessionID],
		UpdatedAt:              upd,
		LastSnapshotID:         rec.snapshotID,
		LastSnapshotHash:       rec.hash,
		LastSnapshotMetaHash:   rec.metaHash,
		LastSnapshotRecordedAt: rec.recordedAt,
	}, nil
}

func (f *fakeSessionStore) List(_ context.Context, filter ListFilter) ([]domain.Session, error) {
	f.lastListLimit.Store(int32(filter.Limit))
	f.lastListOffset.Store(int32(filter.Offset))

	f.mu.Lock()
	out := make([]domain.Session, 0, len(f.docs))
	for _, s := range f.docs {
		if filter.UserID != "" && s.UserID != filter.UserID {
			continue
		}
		if filter.CharacterID != "" && s.CharacterID != filter.CharacterID {
			continue
		}
		if filter.Status != "" && s.Status != filter.Status {
			continue
		}
		out = append(out, cloneDomainSession(s))
	}
	f.mu.Unlock()

	slices.SortFunc(out, func(a, b domain.Session) int {
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})

	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return []domain.Session{}, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && filter.Limit < len(out) {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (f *fakeSessionStore) ListCompletedInWindow(_ context.Context, since, until time.Time) ([]domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Session, 0)
	for _, s := range f.docs {
		if s.Status != domain.SessionStatusComplete {
			continue
		}
		if !f.unfilteredCompletedWindow {
			if s.CompletedAt == nil || s.CompletedAt.Before(since) || s.CompletedAt.After(until) {
				continue
			}
		}
		out = append(out, cloneDomainSession(s))
	}
	f.lastCompletedWindowCount.Store(int32(len(out)))
	return out, nil
}

func (f *fakeSessionStore) UpdateMetadata(_ context.Context, sessionID string, input UpdateInput) error {
	if f.updateMetadataErr != nil {
		return f.updateMetadataErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.docs[sessionID]
	if !ok {
		return ErrNotFound
	}
	f.writes.Add(1)
	if input.Name != "" {
		s.Name = input.Name
	}
	if input.HasDescription {
		s.Description = input.Description
	}
	f.docs[sessionID] = s
	return nil
}

func (f *fakeSessionStore) Complete(_ context.Context, sessionID string, completedAt time.Time) error {
	if f.completeErr != nil {
		return f.completeErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.docs[sessionID]
	if !ok {
		return ErrNotFound
	}
	f.writes.Add(1)
	t := completedAt
	s.CompletedAt = &t
	s.Status = domain.SessionStatusComplete
	f.docs[sessionID] = s
	return nil
}

func (f *fakeSessionStore) UpdateSummary(_ context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.updateSummaryLocked(sessionID, summary, updatedAt)
}

func (f *fakeSessionStore) UpdateSummaryIfUnchanged(_ context.Context, sessionID string, summary *domain.SessionSummary, revision, updatedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.updatedAt[sessionID].Equal(revision) {
		return ErrSessionSummaryStale
	}
	return f.updateSummaryLocked(sessionID, summary, updatedAt)
}

func (f *fakeSessionStore) updateSummaryLocked(sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error {
	s, ok := f.docs[sessionID]
	if !ok {
		return ErrNotFound
	}
	f.writes.Add(1)
	if summary != nil {
		cp := *summary
		cp.ModesPlayed = slices.Clone(summary.ModesPlayed)
		cp.TopWeapons = slices.Clone(summary.TopWeapons)
		cp.Companions = slices.Clone(summary.Companions)
		s.Summary = &cp
	} else {
		s.Summary = nil
	}
	f.docs[sessionID] = s
	f.updatedAt[sessionID] = updatedAt
	return nil
}

func (f *fakeSessionStore) UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error {
	_, hasDeadline := ctx.Deadline()
	f.compEndWriteHasDeadline.Store(hasDeadline)
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.docs[sessionID]
	if !ok {
		return ErrNotFound
	}
	f.writes.Add(1)
	if s.CompTracking == nil {
		s.CompTracking = &domain.CompTracking{Enabled: true}
	}
	endCopy := end
	s.CompTracking.End = &endCopy
	if pointDelta != nil {
		d := *pointDelta
		s.CompTracking.PointDelta = &d
	} else {
		s.CompTracking.PointDelta = nil
	}
	f.docs[sessionID] = s
	return nil
}

func (f *fakeSessionStore) SetLastSnapshot(ctx context.Context, sessionID string, capture domain.SessionCheckInResult) error {
	_, hasDeadline := ctx.Deadline()
	f.lastSnapshotWriteHasDeadline.Store(hasDeadline)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.docs[sessionID]; !ok {
		return ErrNotFound
	}
	f.writes.Add(1)
	f.lastSnapshots[sessionID] = lastSnapshotRecord{
		snapshotID: capture.SnapshotID,
		hash:       capture.SnapshotHash,
		metaHash:   capture.SnapshotMetaHash,
		recordedAt: capture.RecordedAt,
	}
	return nil
}

func (f *fakeSessionStore) Delete(_ context.Context, sessionID string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes.Add(1)
	delete(f.docs, sessionID)
	delete(f.updatedAt, sessionID)
	delete(f.lastSnapshots, sessionID)
	return nil
}

type fakeAggregateStore struct {
	mu            sync.Mutex
	byID          map[string]domain.Aggregate
	listByIDCalls atomic.Int32
	listAllCalls  atomic.Int32
	stampCalls    atomic.Int32
	writes        atomic.Int32
	removeCalls   atomic.Int32
	stampErrByAgg map[string]error
	removeErr     error
}

func newFakeAggregateStore() *fakeAggregateStore {
	return &fakeAggregateStore{
		byID: make(map[string]domain.Aggregate),
	}
}

func (f *fakeAggregateStore) seed(agg domain.Aggregate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byID[agg.ID] = agg
}

func (f *fakeAggregateStore) ListByIDs(_ context.Context, ids []string) ([]domain.Aggregate, error) {
	f.listByIDCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(ids))
	for _, id := range ids {
		if agg, ok := f.byID[id]; ok {
			out = append(out, cloneDomainAggregate(agg))
		}
	}
	return out, nil
}

func (f *fakeAggregateStore) ListAll(_ context.Context) ([]domain.Aggregate, error) {
	f.listAllCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.byID))
	for id := range f.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]domain.Aggregate, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneDomainAggregate(f.byID[id]))
	}
	return out, nil
}

func (f *fakeAggregateStore) StampSnapshotLinkParticipants(_ context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error {
	f.stampCalls.Add(1)
	if f.stampErrByAgg != nil {
		if err, ok := f.stampErrByAgg[aggregateID]; ok {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	agg, ok := f.byID[aggregateID]
	if !ok {
		return domain.ErrAggregateNotFound
	}
	f.writes.Add(1)
	if agg.SnapshotLinks == nil {
		agg.SnapshotLinks = make(map[string]domain.SnapshotLink)
	} else {
		agg.SnapshotLinks = maps.Clone(agg.SnapshotLinks)
	}
	for charID, p := range participants {
		link := agg.SnapshotLinks[charID]
		if p.UserID != "" {
			link.UserID = p.UserID
		}
		if p.DisplayName != "" {
			link.DisplayName = p.DisplayName
		}
		if p.CharacterClass != "" {
			link.CharacterClass = p.CharacterClass
		}
		if p.EmblemURL != "" {
			link.EmblemURL = p.EmblemURL
		}
		agg.SnapshotLinks[charID] = link
	}
	f.byID[aggregateID] = agg
	return nil
}

func (f *fakeAggregateStore) RemoveSessionLinks(_ context.Context, sessionID string) ([]string, error) {
	f.removeCalls.Add(1)
	if f.removeErr != nil {
		return nil, f.removeErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var siblings []string
	seen := make(map[string]struct{})
	ids := make([]string, 0, len(f.byID))
	for id := range f.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		agg := f.byID[id]
		if !slices.Contains(agg.SessionIDs, sessionID) {
			continue
		}
		plan := agg.DetachSession(sessionID)
		if plan.Cleaned.IsOrphaned() {
			delete(f.byID, id)
			f.writes.Add(1)
			continue
		}
		f.byID[id] = plan.Cleaned
		f.writes.Add(1)
		for _, sib := range plan.SurvivingSessionIDs {
			if _, ok := seen[sib]; !ok {
				seen[sib] = struct{}{}
				siblings = append(siblings, sib)
			}
		}
	}
	return siblings, nil
}

func cloneDomainAggregate(a domain.Aggregate) domain.Aggregate {
	cp := a
	cp.SessionIDs = slices.Clone(a.SessionIDs)
	cp.SnapshotIDs = slices.Clone(a.SnapshotIDs)
	cp.CharacterIDs = slices.Clone(a.CharacterIDs)
	if a.SnapshotLinks != nil {
		cp.SnapshotLinks = maps.Clone(a.SnapshotLinks)
	}
	if a.Performance != nil {
		cp.Performance = maps.Clone(a.Performance)
	}
	return cp
}

type fakeUserReader struct {
	mu              sync.Mutex
	users           map[string]domain.User
	getUserErr      error
	findByCharErr   error
	getUserCalls    atomic.Int32
	findByCharCalls atomic.Int32
}

func (f *fakeUserReader) GetUser(_ context.Context, lookupID string) (domain.User, error) {
	f.getUserCalls.Add(1)
	if f.getUserErr != nil {
		return domain.User{}, f.getUserErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[lookupID]; ok {
		return u, nil
	}
	return domain.User{}, domain.ErrUserNotFound
}

func (f *fakeUserReader) FindByCharacterIDs(_ context.Context, characterIDs []string) ([]domain.User, error) {
	f.findByCharCalls.Add(1)
	if f.findByCharErr != nil {
		return nil, f.findByCharErr
	}
	wanted := make(map[string]struct{}, len(characterIDs))
	for _, cid := range characterIDs {
		if cid != "" {
			wanted[cid] = struct{}{}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.User, 0)
	for _, u := range f.users {
		matched := false
		for _, cid := range u.CharacterIDs {
			if _, ok := wanted[cid]; ok {
				matched = true
				break
			}
		}
		if !matched {
			for _, ch := range u.Characters {
				if _, ok := wanted[ch.ID]; ok {
					matched = true
					break
				}
			}
		}
		if matched {
			out = append(out, u)
		}
	}
	return out, nil
}

type fakeSnapshotReader struct {
	mu            sync.Mutex
	byID          map[string]domain.CharacterSnapshot
	getByIDsCalls atomic.Int32
	capturedIDs   []string
	err           error
}

func (f *fakeSnapshotReader) GetByIDs(_ context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	f.getByIDsCalls.Add(1)
	f.mu.Lock()
	f.capturedIDs = slices.Clone(snapshotIDs)
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make([]domain.CharacterSnapshot, 0, len(snapshotIDs))
	for _, id := range snapshotIDs {
		if snap, ok := f.byID[id]; ok {
			out = append(out, snap)
			continue
		}
		out = append(out, domain.CharacterSnapshot{ID: id})
	}
	return out, nil
}

type fakeManifestReader struct {
	getItemsErr error
	itemBatches [][]int64
	items       map[int64]domain.ItemManifest
	activities  map[int64]domain.ActivityManifest
	modes       map[int64]domain.ActivityModeManifest
}

func (f *fakeManifestReader) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	f.itemBatches = append(f.itemBatches, slices.Clone(ids))
	if f.getItemsErr != nil {
		return nil, f.getItemsErr
	}
	out := make(map[int64]domain.ItemManifest, len(ids))
	for _, id := range ids {
		if def, ok := f.items[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

func (f *fakeManifestReader) GetActivitiesByIDs(_ context.Context, ids []int64) (map[int64]domain.ActivityManifest, error) {
	out := make(map[int64]domain.ActivityManifest, len(ids))
	for _, id := range ids {
		if def, ok := f.activities[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

func (f *fakeManifestReader) GetActivityModesByIDs(_ context.Context, ids []int64) (map[int64]domain.ActivityModeManifest, error) {
	out := make(map[int64]domain.ActivityModeManifest, len(ids))
	for _, id := range ids {
		if def, ok := f.modes[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

type fakeCompRankReader struct {
	calls atomic.Int32
	fn    func(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error)
}

func (f *fakeCompRankReader) GetCompetitiveRank(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, primaryMembershipID, membershipType, characterID)
	}
	return domain.CompRankSnapshot{}, false, nil
}

type fakeLoadoutCheckInRecorder struct {
	calls atomic.Int32
	fn    func(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error)
}

func (f *fakeLoadoutCheckInRecorder) SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, userID, membershipID, characterID, opts)
	}
	return domain.SessionCheckInResult{}, nil
}

func statVal(v float64) domain.StatValuePair {
	return domain.StatValuePair{Value: v, Present: true}
}

func statPair(v float64, display string) domain.StatValuePair {
	return domain.StatValuePair{Value: v, DisplayValue: display, Present: true}
}

func weaponMetrics(refID int64, kills float64, name, icon string) domain.WeaponMetrics {
	wm := domain.WeaponMetrics{
		ReferenceID: refID,
		Stats: map[string]domain.UniqueStatValue{
			"uniqueWeaponKills": {
				Basic: statVal(kills),
			},
		},
	}
	if name != "" || icon != "" {
		wm.HasDisplay = true
		wm.Display = domain.WeaponDisplay{
			Name:    name,
			Icon:    icon,
			HasIcon: icon != "",
		}
	}
	return wm
}

func makeCompanionPerf(standing, team, fireteamID float64, fireteamDisplay string) domain.Performance {
	ps := domain.PlayerStats{
		Standing: statVal(standing),
		Kills:    statVal(10),
		Deaths:   statVal(5),
		Assists:  statVal(3),
	}
	if team >= 0 {
		ps.Team = statVal(team)
	}
	if fireteamID >= 0 {
		ps.FireteamID = statPair(fireteamID, fireteamDisplay)
	}
	return domain.Performance{
		PlayerStats: ps,
		Weapons: map[string]domain.WeaponMetrics{
			"1001": weaponMetrics(1001, 5, "Rose", "/img/rose.png"),
		},
	}
}

func findBoolAttr(attrs []slog.Attr, key string) (bool, bool) {
	for _, a := range attrs {
		if a.Key == key && a.Value.Kind() == slog.KindBool {
			return a.Value.Bool(), true
		}
		if a.Value.Kind() == slog.KindGroup {
			if v, ok := findBoolAttr(a.Value.Group(), key); ok {
				return v, true
			}
		}
	}
	return false, false
}

func findStringAttr(attrs []slog.Attr, key string) (string, bool) {
	for _, a := range attrs {
		if a.Key == key && a.Value.Kind() == slog.KindString {
			return a.Value.String(), true
		}
		if a.Value.Kind() == slog.KindGroup {
			if v, ok := findStringAttr(a.Value.Group(), key); ok {
				return v, true
			}
		}
	}
	return "", false
}

func findIntAttr(attrs []slog.Attr, key string) (int64, bool) {
	for _, a := range attrs {
		if a.Key == key && a.Value.Kind() == slog.KindInt64 {
			return a.Value.Int64(), true
		}
		if a.Value.Kind() == slog.KindGroup {
			if v, ok := findIntAttr(a.Value.Group(), key); ok {
				return v, true
			}
		}
	}
	return 0, false
}

func waitFinalizeDone(t *testing.T, ch <-chan context.Context) context.Context {
	t.Helper()
	select {
	case bgCtx := <-ch:
		return bgCtx
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for detached Complete finalization to finish")
		return nil
	}
}
