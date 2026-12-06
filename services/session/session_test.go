package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/user"
	"oneTrick/ptr"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type lastSnapshotRecord struct {
	snapshotID string
	hash       string
	recordedAt time.Time
}

type memorySessionStore struct {
	mu                           sync.Mutex
	docs                         map[string]*api.Session
	updatedAt                    map[string]time.Time
	lastSnapshots                map[string]lastSnapshotRecord
	candidateOrder               []string
	getDocCalls                  atomic.Int32
	writes                       atomic.Int32
	lastSnapshotWriteHasDeadline atomic.Bool
	compEndWriteHasDeadline      atomic.Bool
}

var (
	_ TickStore                         = (*memorySessionStore)(nil)
	_ coresession.Store                 = (*memorySessionStore)(nil)
	_ coresession.CompFinalizationStore = (*memorySessionStore)(nil)
)

func newMemorySessionStore() *memorySessionStore {
	return &memorySessionStore{
		docs:          make(map[string]*api.Session),
		updatedAt:     make(map[string]time.Time),
		lastSnapshots: make(map[string]lastSnapshotRecord),
	}
}

func cloneSession(s *api.Session) api.Session {
	cp := *s
	if s.AggregateIDs != nil {
		cp.AggregateIDs = append([]string(nil), s.AggregateIDs...)
	}
	if s.CompTracking != nil {
		ctCopy := *s.CompTracking
		cp.CompTracking = &ctCopy
	}
	if s.Summary != nil {
		sumCopy := *s.Summary
		cp.Summary = &sumCopy
	}
	return cp
}

func apiSessionToDomain(s *api.Session) domain.Session {
	cp := cloneSession(s)
	out := domain.Session{
		ID:                 cp.ID,
		Name:               ptr.Deref(cp.Name),
		Description:        ptr.Deref(cp.Description),
		UserID:             cp.UserID,
		CharacterID:        cp.CharacterID,
		AggregateIDs:       cp.AggregateIDs,
		StartedAt:          cp.StartedAt,
		CompletedAt:        cp.CompletedAt,
		LastSeenActivityID: ptr.Deref(cp.LastSeenActivityID),
		LastSeenTimestamp:  cp.LastSeenTimestamp,
	}
	if cp.Status != nil {
		out.Status = domain.SessionStatus(*cp.Status)
	}
	if cp.StartedBy != nil {
		out.StartedBy = &domain.AuditField{
			ID:       cp.StartedBy.ID,
			Username: cp.StartedBy.Username,
		}
	}
	if cp.CompletedBy != nil {
		out.CompletedBy = &domain.AuditField{
			ID:       cp.CompletedBy.ID,
			Username: cp.CompletedBy.Username,
		}
	}
	if cp.CompTracking != nil {
		ct := &domain.CompTracking{
			Enabled:    cp.CompTracking.Enabled,
			PointDelta: cp.CompTracking.PointDelta,
		}
		if cp.CompTracking.Start != nil {
			ct.Start = &domain.CompRankSnapshot{
				Points:       cp.CompTracking.Start.Points,
				StepIndex:    cp.CompTracking.Start.StepIndex,
				DivisionName: ptr.Deref(cp.CompTracking.Start.DivisionName),
				Icon:         ptr.Deref(cp.CompTracking.Start.Icon),
				RecordedAt:   cp.CompTracking.Start.RecordedAt,
			}
		}
		if cp.CompTracking.End != nil {
			ct.End = &domain.CompRankSnapshot{
				Points:       cp.CompTracking.End.Points,
				StepIndex:    cp.CompTracking.End.StepIndex,
				DivisionName: ptr.Deref(cp.CompTracking.End.DivisionName),
				Icon:         ptr.Deref(cp.CompTracking.End.Icon),
				RecordedAt:   cp.CompTracking.End.RecordedAt,
			}
		}
		out.CompTracking = ct
	}
	if cp.Summary != nil {
		sum := &domain.SessionSummary{
			TotalMatches: ptr.Deref(cp.Summary.TotalMatches),
			Wins:         ptr.Deref(cp.Summary.Wins),
			Losses:       ptr.Deref(cp.Summary.Losses),
			Kills:        ptr.Deref(cp.Summary.Kills),
			Deaths:       ptr.Deref(cp.Summary.Deaths),
			Assists:      ptr.Deref(cp.Summary.Assists),
			WinRate:      ptr.Deref(cp.Summary.WinRate),
			KDRatio:      ptr.Deref(cp.Summary.KDRatio),
			KDARatio:     ptr.Deref(cp.Summary.KDARatio),
			ModesPlayed:  ptr.Deref(cp.Summary.ModesPlayed),
		}
		if cp.Summary.TopWeapons != nil {
			sum.TopWeapons = make([]domain.SessionWeaponSummary, 0, len(*cp.Summary.TopWeapons))
			for _, w := range *cp.Summary.TopWeapons {
				sum.TopWeapons = append(sum.TopWeapons, domain.SessionWeaponSummary{
					Name:  ptr.Deref(w.Name),
					Icon:  ptr.Deref(w.Icon),
					Kills: ptr.Deref(w.Kills),
				})
			}
		}
		if cp.Summary.Companions != nil {
			sum.Companions = make([]domain.SessionCompanion, 0, len(*cp.Summary.Companions))
			for _, c := range *cp.Summary.Companions {
				sc := domain.SessionCompanion{
					UserID:        c.UserID,
					DisplayName:   c.DisplayName,
					SharedMatches: c.SharedMatches,
					Wins:          c.Wins,
					Losses:        c.Losses,
					Sessions:      make([]domain.CompanionInstance, 0, len(c.Sessions)),
				}
				for _, cs := range c.Sessions {
					sc.Sessions = append(sc.Sessions, domain.CompanionInstance{
						SessionID:     cs.SessionID,
						CharacterID:   cs.CharacterID,
						Class:         ptr.Deref(cs.Class),
						EmblemURL:     ptr.Deref(cs.EmblemURL),
						SharedMatches: cs.SharedMatches,
					})
				}
				sum.Companions = append(sum.Companions, sc)
			}
		}
		out.Summary = sum
	}
	return out
}

func domainSummaryToAPI(sum *domain.SessionSummary) *api.SessionSummary {
	if sum == nil {
		return nil
	}
	topWeapons := make([]api.SessionWeaponSummary, 0, len(sum.TopWeapons))
	for _, w := range sum.TopWeapons {
		topWeapons = append(topWeapons, api.SessionWeaponSummary{
			Name:  ptr.NonEmpty(w.Name),
			Icon:  ptr.NonEmpty(w.Icon),
			Kills: new(w.Kills),
		})
	}
	companions := make([]api.SessionCompanion, 0, len(sum.Companions))
	for _, c := range sum.Companions {
		instances := make([]api.CompanionInstance, 0, len(c.Sessions))
		for _, cs := range c.Sessions {
			instances = append(instances, api.CompanionInstance{
				SessionID:     cs.SessionID,
				CharacterID:   cs.CharacterID,
				Class:         ptr.NonEmpty(cs.Class),
				EmblemURL:     ptr.NonEmpty(cs.EmblemURL),
				SharedMatches: cs.SharedMatches,
			})
		}
		companions = append(companions, api.SessionCompanion{
			UserID:        c.UserID,
			DisplayName:   c.DisplayName,
			SharedMatches: c.SharedMatches,
			Wins:          c.Wins,
			Losses:        c.Losses,
			Sessions:      instances,
		})
	}
	modes := sum.ModesPlayed
	if modes == nil {
		modes = []string{}
	}
	return &api.SessionSummary{
		TotalMatches: new(sum.TotalMatches),
		Wins:         new(sum.Wins),
		Losses:       new(sum.Losses),
		Kills:        new(sum.Kills),
		Deaths:       new(sum.Deaths),
		Assists:      new(sum.Assists),
		WinRate:      new(sum.WinRate),
		KDRatio:      new(sum.KDRatio),
		KDARatio:     new(sum.KDARatio),
		ModesPlayed:  &modes,
		TopWeapons:   &topWeapons,
		Companions:   &companions,
	}
}

func (m *memorySessionStore) Get(_ context.Context, sessionID string) (domain.Session, error) {
	m.getDocCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	return apiSessionToDomain(s), nil
}

func (m *memorySessionStore) GetWithMeta(_ context.Context, sessionID string) (domain.SessionWithMeta, error) {
	m.getDocCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.SessionWithMeta{}, domain.ErrSessionNotFound
	}
	var upd *time.Time
	if ts, exists := m.updatedAt[sessionID]; exists {
		t := ts
		upd = &t
	}
	rec := m.lastSnapshots[sessionID]
	return domain.SessionWithMeta{
		Session:                apiSessionToDomain(s),
		UpdatedAt:              upd,
		LastSnapshotID:         rec.snapshotID,
		LastSnapshotHash:       rec.hash,
		LastSnapshotRecordedAt: rec.recordedAt,
	}, nil
}

func (m *memorySessionStore) List(_ context.Context, _ coresession.ListFilter) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Session, 0, len(m.docs))
	for _, s := range m.docs {
		out = append(out, apiSessionToDomain(s))
	}
	return out, nil
}

func (m *memorySessionStore) GetTickCandidates(_ context.Context, completedSince time.Time) ([]domain.SessionWithMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	if len(m.candidateOrder) > 0 {
		ids = make([]string, 0, len(m.candidateOrder))
		for _, id := range m.candidateOrder {
			if _, ok := m.docs[id]; ok {
				ids = append(ids, id)
			}
		}
	} else {
		ids = make([]string, 0, len(m.docs))
		for id := range m.docs {
			ids = append(ids, id)
		}
		slices.Sort(ids)
	}

	out := make([]domain.SessionWithMeta, 0, len(ids))
	for _, id := range ids {
		s := m.docs[id]
		isPending := s.Status != nil && *s.Status == api.SessionPending
		isRecentCompleted := s.CompletedAt != nil && !s.CompletedAt.Before(completedSince)
		if !isPending && !isRecentCompleted {
			continue
		}
		var upd *time.Time
		if ts, ok := m.updatedAt[id]; ok {
			t := ts
			upd = &t
		}
		rec := m.lastSnapshots[id]
		out = append(out, domain.SessionWithMeta{
			Session:                apiSessionToDomain(s),
			UpdatedAt:              upd,
			LastSnapshotID:         rec.snapshotID,
			LastSnapshotHash:       rec.hash,
			LastSnapshotRecordedAt: rec.recordedAt,
		})
	}
	return out, nil
}

func (m *memorySessionStore) UpdateMetadata(_ context.Context, sessionID, name, description string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if name != "" {
		s.Name = new(name)
	}
	if description != "" {
		s.Description = new(description)
	}
	return nil
}

func (m *memorySessionStore) Complete(_ context.Context, sessionID string, completedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	s.CompletedAt = &completedAt
	s.Status = new(api.SessionComplete)
	return nil
}

func (m *memorySessionStore) EndSession(_ context.Context, sessionID string, completedBy domain.AuditField, completedAt time.Time, summary *domain.SessionSummary) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	cb := api.AuditField{
		ID:       completedBy.ID,
		Username: completedBy.Username,
	}
	s.CompletedBy = &cb
	s.Status = new(api.SessionComplete)
	s.CompletedAt = &completedAt
	if summary != nil {
		s.Summary = domainSummaryToAPI(summary)
	}
	m.updatedAt[sessionID] = completedAt
	return nil
}

func (m *memorySessionStore) UpdateSummary(_ context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	s.Summary = domainSummaryToAPI(summary)
	m.updatedAt[sessionID] = updatedAt
	return nil
}

func (m *memorySessionStore) UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error {
	_, hasDeadline := ctx.Deadline()
	m.compEndWriteHasDeadline.Store(hasDeadline)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if s.CompTracking == nil {
		s.CompTracking = &api.CompTracking{Enabled: true}
	}
	s.CompTracking.End = &api.CompRankSnapshot{
		Points:       end.Points,
		StepIndex:    end.StepIndex,
		DivisionName: ptr.NonEmpty(end.DivisionName),
		Icon:         ptr.NonEmpty(end.Icon),
		RecordedAt:   end.RecordedAt,
	}
	s.CompTracking.PointDelta = pointDelta
	return nil
}

func (m *memorySessionStore) SetLastActivity(_ context.Context, sessionID, activityID string, seenAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	s.LastSeenActivityID = new(activityID)
	s.LastSeenTimestamp = &seenAt
	m.updatedAt[sessionID] = seenAt
	return nil
}

func (m *memorySessionStore) TouchLastSeen(_ context.Context, sessionID string, seenAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	s.LastSeenTimestamp = &seenAt
	m.updatedAt[sessionID] = seenAt
	return nil
}

func (m *memorySessionStore) SetLastSnapshot(ctx context.Context, sessionID, snapshotID, snapshotHash string, recordedAt time.Time) error {
	_, hasDeadline := ctx.Deadline()
	m.lastSnapshotWriteHasDeadline.Store(hasDeadline)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	if _, ok := m.docs[sessionID]; !ok {
		return domain.ErrSessionNotFound
	}
	m.lastSnapshots[sessionID] = lastSnapshotRecord{
		snapshotID: snapshotID,
		hash:       snapshotHash,
		recordedAt: recordedAt,
	}
	return nil
}

func (m *memorySessionStore) Delete(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	delete(m.docs, sessionID)
	delete(m.updatedAt, sessionID)
	delete(m.lastSnapshots, sessionID)
	return nil
}

func (m *memorySessionStore) AddAggregateIDs(_ context.Context, sessionID string, aggregateIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	existing := make(map[string]struct{}, len(s.AggregateIDs))
	for _, id := range s.AggregateIDs {
		existing[id] = struct{}{}
	}
	for _, id := range aggregateIDs {
		if _, seen := existing[id]; !seen {
			s.AggregateIDs = append(s.AggregateIDs, id)
			existing[id] = struct{}{}
		}
	}
	return nil
}

func (m *memorySessionStore) ListCompletedInWindow(_ context.Context, since, until time.Time) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Session, 0)
	for _, s := range m.docs {
		if s.Status == nil || *s.Status != api.SessionComplete {
			continue
		}
		if s.CompletedAt == nil {
			continue
		}
		if s.CompletedAt.Before(since) || s.CompletedAt.After(until) {
			continue
		}
		out = append(out, apiSessionToDomain(s))
	}
	return out, nil
}

type fakeSessionUserService struct {
	user.Service
	u                       *domain.User
	users                   map[string]*domain.User
	getUserErr              error
	findByCharErr           error
	getPrimaryMembershipErr error
	getPrimaryMembershipFn  func(ctx context.Context, userID string) (int64, int64, error)
	membershipCalls         atomic.Int32
	userCalls               atomic.Int32
	findByCharCalls         atomic.Int32
}

func (f *fakeSessionUserService) FindByCharacterIDs(_ context.Context, characterIDs []string) ([]domain.User, error) {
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
	if len(wanted) == 0 {
		return []domain.User{}, nil
	}

	seen := make(map[string]struct{})
	out := make([]domain.User, 0)
	checkUser := func(u *domain.User) {
		if u == nil {
			return
		}
		if _, dup := seen[u.ID]; dup && u.ID != "" {
			return
		}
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
			if u.ID != "" {
				seen[u.ID] = struct{}{}
			}
			out = append(out, *u)
		}
	}
	if f.users != nil {
		for _, u := range f.users {
			checkUser(u)
		}
	} else {
		checkUser(f.u)
	}
	return out, nil
}

func (f *fakeSessionUserService) GetUser(_ context.Context, userID string) (domain.User, error) {
	f.userCalls.Add(1)
	if f.getUserErr != nil {
		return domain.User{}, f.getUserErr
	}
	if f.getPrimaryMembershipErr != nil {
		return domain.User{}, f.getPrimaryMembershipErr
	}
	if f.users != nil {
		if u, ok := f.users[userID]; ok && u != nil {
			return *u, nil
		}
		return domain.User{}, user.ErrNotFound
	}
	if f.u == nil {
		return domain.User{}, user.ErrNotFound
	}
	return *f.u, nil
}

func (f *fakeSessionUserService) GetPrimaryMembership(ctx context.Context, userID string) (int64, int64, error) {
	f.membershipCalls.Add(1)
	if f.getPrimaryMembershipFn != nil {
		return f.getPrimaryMembershipFn(ctx, userID)
	}
	if f.getPrimaryMembershipErr != nil {
		return 0, 0, f.getPrimaryMembershipErr
	}
	if f.users != nil {
		if u, ok := f.users[userID]; ok && u != nil {
			return u.PrimaryMembership()
		}
		return 0, 0, user.ErrNotFound
	}
	if f.u == nil {
		return 0, 0, user.ErrNotFound
	}
	return f.u.PrimaryMembership()
}

type fakeSessionD2Service struct {
	mu                sync.Mutex
	snapshots         []*api.CompRankSnapshot
	calls             atomic.Int32
	perfCalls         atomic.Int32
	perfCallsByAct    map[string]int
	perfCharIDsByAct  map[string][]string
	getCompRankFn     func(ctx context.Context, pmID, membershipType int64, characterID string) (*api.CompRankSnapshot, error)
	getActivityFn     func(ctx context.Context, membershipID string, membershipType int64, characterID string) ([]api.ActivityHistory, error)
	getPerformancesFn func(ctx context.Context, activityID string, characterIDs []string) (map[string]api.InstancePerformance, error)
	activitiesByChr   map[string][]api.ActivityHistory
	activityErrByCh   map[string]error
	perfsByAct        map[string]map[string]api.InstancePerformance
	perfErrByAct      map[string]error
}

func (f *fakeSessionD2Service) GetCompetitiveRank(ctx context.Context, pmID int64, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error) {
	idx := int(f.calls.Add(1)) - 1
	var (
		snap *api.CompRankSnapshot
		err  error
	)
	if f.getCompRankFn != nil {
		snap, err = f.getCompRankFn(ctx, pmID, membershipType, characterID)
	} else if idx < len(f.snapshots) {
		snap = f.snapshots[idx]
	} else if len(f.snapshots) > 0 {
		snap = f.snapshots[len(f.snapshots)-1]
	} else {
		return domain.CompRankSnapshot{}, false, fmt.Errorf("no snapshot configured")
	}
	if err != nil {
		return domain.CompRankSnapshot{}, false, err
	}
	if snap == nil {
		return domain.CompRankSnapshot{}, false, nil
	}
	return domain.CompRankSnapshot{
		Points:       snap.Points,
		StepIndex:    snap.StepIndex,
		DivisionName: ptr.Deref(snap.DivisionName),
		Icon:         ptr.Deref(snap.Icon),
		RecordedAt:   snap.RecordedAt,
	}, true, nil
}

func (f *fakeSessionD2Service) GetActivityHistory(ctx context.Context, membershipID string, membershipType int64, characterID string, _ domain.ActivityQueryMode, _ int64, _ int64) ([]domain.ActivityInfo, error) {
	var histories []api.ActivityHistory
	if f.getActivityFn != nil {
		var err error
		histories, err = f.getActivityFn(ctx, membershipID, membershipType, characterID)
		if err != nil {
			return nil, err
		}
	} else {
		if err, ok := f.activityErrByCh[characterID]; ok && err != nil {
			return nil, err
		}
		histories = f.activitiesByChr[characterID]
	}
	out := make([]domain.ActivityInfo, 0, len(histories))
	for _, h := range histories {
		info := domain.ActivityInfo{
			ReferenceID:  h.ReferenceID,
			ActivityHash: h.ActivityHash,
			InstanceID:   h.InstanceID,
			Location:     h.Location,
			Description:  h.Description,
			Activity:     h.Activity,
			ImageURL:     h.ImageURL,
			ActivityIcon: h.ActivityIcon,
			Period:       h.Period,
			Mode:         ptr.Deref(h.Mode),
			IsPrivate:    ptr.Deref(h.IsPrivate),
			HasIsPrivate: h.IsPrivate != nil,
		}
		if h.EstimatedGameMode != nil {
			info.EstimatedGameMode = string(*h.EstimatedGameMode)
		}
		out = append(out, info)
	}
	return out, nil
}

func (f *fakeSessionD2Service) GetPerformances(ctx context.Context, activityID string, characterIDs []string) (map[string]domain.Performance, error) {
	f.perfCalls.Add(1)
	f.mu.Lock()
	if f.perfCallsByAct == nil {
		f.perfCallsByAct = make(map[string]int)
	}
	f.perfCallsByAct[activityID]++
	if f.perfCharIDsByAct == nil {
		f.perfCharIDsByAct = make(map[string][]string)
	}
	f.perfCharIDsByAct[activityID] = append([]string(nil), characterIDs...)
	f.mu.Unlock()

	if f.getPerformancesFn != nil {
		raw, err := f.getPerformancesFn(ctx, activityID, characterIDs)
		if err != nil {
			return nil, err
		}
		out := make(map[string]domain.Performance, len(raw))
		for cid, perf := range raw {
			out[cid] = fromTestAPIPerformance(perf)
		}
		return out, nil
	}
	if err, ok := f.perfErrByAct[activityID]; ok && err != nil {
		return nil, err
	}
	all := f.perfsByAct[activityID]
	if len(characterIDs) == 0 {
		out := make(map[string]domain.Performance, len(all))
		for cid, perf := range all {
			out[cid] = fromTestAPIPerformance(perf)
		}
		return out, nil
	}
	filtered := make(map[string]domain.Performance, len(characterIDs))
	for _, cid := range characterIDs {
		if perf, ok := all[cid]; ok {
			filtered[cid] = fromTestAPIPerformance(perf)
		}
	}
	return filtered, nil
}

func fromTestAPIStatPair(p *api.StatsValuePair) domain.StatValuePair {
	if p == nil {
		return domain.StatValuePair{}
	}
	return domain.StatValuePair{
		Value:        ptr.Deref(p.Value),
		DisplayValue: ptr.Deref(p.DisplayValue),
		Present:      true,
	}
}

func fromTestAPIUniqueStats(vals *map[string]api.UniqueStatValue) map[string]domain.UniqueStatValue {
	if vals == nil {
		return nil
	}
	out := make(map[string]domain.UniqueStatValue, len(*vals))
	for k, v := range *vals {
		out[k] = domain.UniqueStatValue{
			Name: ptr.Deref(v.Name),
			Basic: domain.StatValuePair{
				Value:        ptr.Deref(v.Basic.Value),
				DisplayValue: ptr.Deref(v.Basic.DisplayValue),
				Present:      v.Basic.Value != nil || v.Basic.DisplayValue != nil,
			},
			PGA:        fromTestAPIStatPair(v.Pga),
			Weighted:   fromTestAPIStatPair(v.Weighted),
			ActivityID: v.ActivityID,
		}
	}
	return out
}

func fromTestAPIPerformance(perf api.InstancePerformance) domain.Performance {
	weapons := make(map[string]domain.WeaponMetrics, len(perf.Weapons))
	for k, w := range perf.Weapons {
		wm := domain.WeaponMetrics{
			ReferenceID:         ptr.Deref(w.ReferenceID),
			BucketHash:          ptr.Deref(w.BucketHash),
			ItemTypeDisplayName: ptr.Deref(w.ItemTypeDisplayName),
			Stats:               fromTestAPIUniqueStats(w.Stats),
		}
		if w.Display != nil {
			wm.HasDisplay = true
			wm.Display = domain.WeaponDisplay{
				Name:        w.Display.Name,
				Description: w.Display.Description,
				Icon:        ptr.Deref(w.Display.Icon),
				HasIcon:     w.Display.HasIcon,
			}
		}
		weapons[k] = wm
	}
	return domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills:      fromTestAPIStatPair(perf.PlayerStats.Kills),
			Assists:    fromTestAPIStatPair(perf.PlayerStats.Assists),
			Deaths:     fromTestAPIStatPair(perf.PlayerStats.Deaths),
			KD:         fromTestAPIStatPair(perf.PlayerStats.Kd),
			KDA:        fromTestAPIStatPair(perf.PlayerStats.Kda),
			Standing:   fromTestAPIStatPair(perf.PlayerStats.Standing),
			Team:       fromTestAPIStatPair(perf.PlayerStats.Team),
			FireteamID: fromTestAPIStatPair(perf.PlayerStats.FireTeamID),
			TimePlayed: fromTestAPIStatPair(perf.PlayerStats.TimePlayed),
		},
		Weapons: weapons,
		Extra:   fromTestAPIUniqueStats(perf.Extra),
	}
}

type fakeSessionSnapshotService struct {
	mu            sync.Mutex
	writes        atomic.Int32
	saveCalls     atomic.Int32
	getByIDsCalls atomic.Int32
	capturedIDs   []string
	byID          map[string]domain.CharacterSnapshot
	getByIDsErr   error
	saveErrByChar map[string]error
	checkInFn     func(userID, membershipID, characterID string, opts snapshot.SessionCheckInOptions) (snapshot.SessionCheckInResult, error)
	checkInCtxFn  func(ctx context.Context, userID, membershipID, characterID string, opts snapshot.SessionCheckInOptions) (snapshot.SessionCheckInResult, error)
	findBestFitFn func(userID, characterID string, period time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error)
}

func (f *fakeSessionSnapshotService) GetByIDs(_ context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	f.getByIDsCalls.Add(1)
	f.mu.Lock()
	f.capturedIDs = append([]string(nil), snapshotIDs...)
	f.mu.Unlock()
	if f.getByIDsErr != nil {
		return nil, f.getByIDsErr
	}
	out := make([]domain.CharacterSnapshot, 0, len(snapshotIDs))
	for _, id := range snapshotIDs {
		if f.byID != nil {
			if snap, ok := f.byID[id]; ok {
				out = append(out, snap)
				continue
			}
		}
		out = append(out, domain.CharacterSnapshot{ID: id})
	}
	return out, nil
}

func (f *fakeSessionSnapshotService) SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts snapshot.SessionCheckInOptions) (snapshot.SessionCheckInResult, error) {
	f.saveCalls.Add(1)
	if err, ok := f.saveErrByChar[characterID]; ok && err != nil {
		return snapshot.SessionCheckInResult{}, err
	}
	if f.checkInCtxFn != nil {
		res, err := f.checkInCtxFn(ctx, userID, membershipID, characterID, opts)
		if err == nil && res.HistoryRecorded {
			f.writes.Add(1)
		}
		return res, err
	}
	if f.checkInFn != nil {
		res, err := f.checkInFn(userID, membershipID, characterID, opts)
		if err == nil && res.HistoryRecorded {
			f.writes.Add(1)
		}
		return res, err
	}
	f.writes.Add(1)
	return snapshot.SessionCheckInResult{
		SnapshotID:      "snap-" + characterID,
		SnapshotHash:    "hash-" + characterID,
		HistoryRecorded: true,
		RecordedAt:      time.Now(),
	}, nil
}

func (f *fakeSessionSnapshotService) FindBestFit(_ context.Context, userID, characterID string, activityPeriod time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
	if f.findBestFitFn != nil {
		return f.findBestFitFn(userID, characterID, activityPeriod, weapons)
	}
	snapID := "snap-" + characterID
	return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
		CharacterID:     characterID,
		SnapshotID:      snapID,
		ConfidenceLevel: domain.ConfidenceHigh,
	}, nil
}

type fakeSessionAggregateService struct {
	mu            sync.Mutex
	writes        atomic.Int32
	getCalls      atomic.Int32
	stampCalls    atomic.Int32
	stampErrByAgg map[string]error
	byID          map[string]*api.Aggregate
	byActivity    map[string]*api.Aggregate
	seq           int
	nowFn         func() time.Time
}

var (
	_ sessionAggregateService    = (*fakeSessionAggregateService)(nil)
	_ coresession.AggregateStore = (*fakeSessionAggregateService)(nil)
)

func newFakeSessionAggregateService() *fakeSessionAggregateService {
	return &fakeSessionAggregateService{
		byID:       make(map[string]*api.Aggregate),
		byActivity: make(map[string]*api.Aggregate),
	}
}

func cloneAggregate(agg *api.Aggregate) api.Aggregate {
	cp := *agg
	cp.CharacterIds = slices.Clone(agg.CharacterIds)
	cp.SessionIds = slices.Clone(agg.SessionIds)
	cp.SnapshotIds = slices.Clone(agg.SnapshotIds)
	cp.SnapshotLinks = maps.Clone(agg.SnapshotLinks)
	cp.Performance = maps.Clone(agg.Performance)
	return cp
}

func (f *fakeSessionAggregateService) seed(agg api.Aggregate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := cloneAggregate(&agg)
	f.byID[agg.ID] = &cp
	f.byActivity[agg.ActivityID] = &cp
}

func (f *fakeSessionAggregateService) ListByIDs(ctx context.Context, IDs []string) ([]domain.Aggregate, error) {
	return f.GetByIDs(ctx, IDs)
}

func (f *fakeSessionAggregateService) GetByIDs(_ context.Context, IDs []string) ([]domain.Aggregate, error) {
	f.getCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(IDs))
	for _, id := range IDs {
		if agg, ok := f.byID[id]; ok {
			out = append(out, fromAPIAggregate(cloneAggregate(agg)))
		}
	}
	return out, nil
}

func (f *fakeSessionAggregateService) GetAll(_ context.Context) ([]domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(f.byID))
	for _, agg := range f.byID {
		out = append(out, fromAPIAggregate(cloneAggregate(agg)))
	}
	return out, nil
}

func (f *fakeSessionAggregateService) StampSnapshotLinkParticipants(_ context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error {
	f.stampCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.stampErrByAgg[aggregateID]; ok && err != nil {
		return err
	}
	agg, ok := f.byID[aggregateID]
	if !ok {
		return domain.ErrAggregateNotFound
	}
	f.writes.Add(1)
	updatedLinks := make(map[string]api.SnapshotLink, len(agg.SnapshotLinks))
	for k, v := range agg.SnapshotLinks {
		updatedLinks[k] = v
	}
	for charID, patch := range participants {
		link, exists := updatedLinks[charID]
		if !exists {
			continue
		}
		if patch.UserID != "" {
			link.UserID = new(patch.UserID)
		}
		if patch.DisplayName != "" {
			link.DisplayName = new(patch.DisplayName)
		}
		if patch.CharacterClass != "" {
			link.CharacterClass = new(patch.CharacterClass)
		}
		if patch.EmblemURL != "" {
			link.EmblemURL = new(patch.EmblemURL)
		}
		updatedLinks[charID] = link
	}
	agg.SnapshotLinks = updatedLinks
	return nil
}

func (f *fakeSessionAggregateService) GetByActivityIDs(_ context.Context, IDs []string) ([]domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(IDs))
	for _, id := range IDs {
		if agg, ok := f.byActivity[id]; ok {
			out = append(out, fromAPIAggregate(cloneAggregate(agg)))
		}
	}
	return out, nil
}

func (f *fakeSessionAggregateService) UpsertSessionActivity(_ context.Context, characterID string, history domain.ActivityInfo, domainLink domain.SnapshotLink, domainPerf domain.Performance) (domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes.Add(1)
	activityHistory := toAPIActivityHistory(history)
	link := toAPISnapshotLink(domainLink)
	performance := toAPIInstancePerformance(domainPerf)
	if existing, ok := f.byActivity[activityHistory.InstanceID]; ok {
		if existing.SnapshotLinks == nil {
			existing.SnapshotLinks = make(map[string]api.SnapshotLink)
		}
		if existing.Performance == nil {
			existing.Performance = make(map[string]api.InstancePerformance)
		}
		existing.SnapshotLinks[characterID] = link
		existing.Performance[characterID] = performance
		if link.SessionID != nil && !slices.Contains(existing.SessionIds, *link.SessionID) {
			existing.SessionIds = append(existing.SessionIds, *link.SessionID)
		}
		if link.SnapshotID != nil && *link.SnapshotID != "" && !slices.Contains(existing.SnapshotIds, *link.SnapshotID) {
			existing.SnapshotIds = append(existing.SnapshotIds, *link.SnapshotID)
		}
		if characterID != "" && !slices.Contains(existing.CharacterIds, characterID) {
			existing.CharacterIds = append(existing.CharacterIds, characterID)
		}
		return fromAPIAggregate(cloneAggregate(existing)), nil
	}

	f.seq++
	id := fmt.Sprintf("agg-%d", f.seq)
	var sessionIDs []string
	if link.SessionID != nil {
		sessionIDs = []string{*link.SessionID}
	}
	var snapshotIDs []string
	if link.SnapshotID != nil && *link.SnapshotID != "" {
		snapshotIDs = []string{*link.SnapshotID}
	}
	createdAt := time.Now()
	if f.nowFn != nil {
		createdAt = f.nowFn()
	}
	agg := &api.Aggregate{
		ID:              id,
		ActivityID:      activityHistory.InstanceID,
		ActivityDetails: activityHistory,
		CharacterIds:    []string{characterID},
		SessionIds:      sessionIDs,
		SnapshotIds:     snapshotIDs,
		SnapshotLinks:   map[string]api.SnapshotLink{characterID: link},
		Performance:     map[string]api.InstancePerformance{characterID: performance},
		CreatedAt:       createdAt,
	}
	f.byID[id] = agg
	f.byActivity[activityHistory.InstanceID] = agg
	return fromAPIAggregate(cloneAggregate(agg)), nil
}

func (f *fakeSessionAggregateService) RemoveSessionLinks(ctx context.Context, sessionID string) ([]string, error) {
	return f.RemoveSession(ctx, sessionID)
}

func (f *fakeSessionAggregateService) RemoveSession(_ context.Context, sessionID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	siblings := make([]string, 0)
	seen := make(map[string]struct{})
	for id, agg := range f.byID {
		if !slices.Contains(agg.SessionIds, sessionID) {
			continue
		}
		f.writes.Add(1)
		filteredSessions := make([]string, 0, len(agg.SessionIds))
		for _, sid := range agg.SessionIds {
			if sid != sessionID {
				filteredSessions = append(filteredSessions, sid)
			}
		}
		agg.SessionIds = filteredSessions

		for cid, link := range agg.SnapshotLinks {
			if link.SessionID != nil && *link.SessionID == sessionID {
				link.SessionID = nil
				agg.SnapshotLinks[cid] = link
			}
		}

		hasSnapshot := len(agg.SnapshotIds) > 0
		if !hasSnapshot {
			for _, link := range agg.SnapshotLinks {
				if link.SnapshotID != nil && *link.SnapshotID != "" {
					hasSnapshot = true
					break
				}
			}
		}
		if len(agg.SessionIds) == 0 && !hasSnapshot {
			delete(f.byID, id)
			delete(f.byActivity, agg.ActivityID)
			continue
		}
		for _, sid := range agg.SessionIds {
			if sid == "" || sid == sessionID {
				continue
			}
			if _, ok := seen[sid]; !ok {
				seen[sid] = struct{}{}
				siblings = append(siblings, sid)
			}
		}
	}
	slices.Sort(siblings)
	return siblings, nil
}

type fakeSessionManifestService struct {
	items      map[int64]domain.ItemManifest
	activities map[int64]domain.ActivityManifest
	modes      map[int64]domain.ActivityModeManifest
}

func (f *fakeSessionManifestService) GetItemsByIDs(_ context.Context, IDs []int64) (map[int64]domain.ItemManifest, error) {
	out := make(map[int64]domain.ItemManifest)
	for _, id := range IDs {
		if def, ok := f.items[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

func (f *fakeSessionManifestService) GetActivitiesByIDs(_ context.Context, IDs []int64) (map[int64]domain.ActivityManifest, error) {
	out := make(map[int64]domain.ActivityManifest)
	for _, id := range IDs {
		if def, ok := f.activities[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

func (f *fakeSessionManifestService) GetActivityModesByIDs(_ context.Context, IDs []int64) (map[int64]domain.ActivityModeManifest, error) {
	out := make(map[int64]domain.ActivityModeManifest)
	for _, id := range IDs {
		if def, ok := f.modes[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

type testEmptyCleaner struct {
	store *memorySessionStore
	nowFn func() time.Time
}

func (c *testEmptyCleaner) CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error) {
	now := time.Now()
	if c.nowFn != nil {
		now = c.nowFn()
	}
	windowEnd := now.Add(-completedGracePeriod)
	windowStart := now.Add(-coresession.EmptyCleanupLookback)
	sessions, err := c.store.ListCompletedInWindow(ctx, windowStart, windowEnd)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, ses := range sessions {
		if len(ses.AggregateIDs) != 0 {
			continue
		}
		if ses.CompletedAt == nil || ses.CompletedAt.Before(windowStart) || ses.CompletedAt.After(windowEnd) {
			continue
		}
		if !dryRun {
			if err := c.store.Delete(ctx, ses.ID); err != nil {
				return deleted, err
			}
		}
		deleted++
	}
	return deleted, nil
}

type service struct {
	store            *memorySessionStore
	aggregateService *fakeSessionAggregateService
	userService      *fakeSessionUserService
	compRanks        coresession.CompRankReader
	activityHistory  ActivityHistoryReader
	performances     ActivityPerformanceReader
	snapshotService  *fakeSessionSnapshotService
	manifestService  coresession.ManifestReader
	nowFn            func() time.Time
}

func (s *service) RunTick(ctx context.Context, opts TickOptions) (*api.SessionTickResponse, error) {
	var (
		tickStore TickStore
		coreStore coresession.Store
		compStore coresession.CompFinalizationStore
		aggSvc    sessionAggregateService
		aggStore  coresession.AggregateStore
		snapSvc   sessionSnapshotService
		snapRead  coresession.SnapshotReader
		tickUser  TickUserReader
		coreUser  coresession.UserReader
		compUser  coresession.CompUserReader
		cleaner   EmptySessionCleaner
	)
	if s.store != nil {
		tickStore = s.store
		coreStore = s.store
		compStore = s.store
		cleaner = &testEmptyCleaner{store: s.store, nowFn: s.nowFn}
	}
	if s.aggregateService != nil {
		aggSvc = s.aggregateService
		aggStore = s.aggregateService
	}
	if s.snapshotService != nil {
		snapSvc = s.snapshotService
		snapRead = s.snapshotService
	}
	if s.userService != nil {
		tickUser = s.userService
		coreUser = s.userService
		compUser = s.userService
	}
	var summaries SummaryUpdater
	if coreStore != nil {
		summaries = coresession.NewService(coreStore, aggStore, snapRead, coreUser, s.compRanks, s.manifestService, nil)
	}
	var compFinalizer CompFinalizer
	if compStore != nil && compUser != nil && s.compRanks != nil {
		compFinalizer = coresession.NewCompFinalizationWorkflow(compStore, compUser, s.compRanks)
	}
	t := &ticker{
		store:            tickStore,
		aggregateService: aggSvc,
		userService:      tickUser,
		activityHistory:  s.activityHistory,
		performances:     s.performances,
		snapshotService:  snapSvc,
		summaries:        summaries,
		compFinalizer:    compFinalizer,
		cleaner:          cleaner,
		nowFn:            s.nowFn,
	}
	return t.RunTick(ctx, opts)
}

func statVal(v float64) *api.StatsValuePair {
	return &api.StatsValuePair{Value: new(v)}
}

func weaponMetrics(refID int64, kills float64, fallbackName, fallbackIcon string) api.WeaponInstanceMetrics {
	stats := map[string]api.UniqueStatValue{
		"uniqueWeaponKills": {
			Name:  new("uniqueWeaponKills"),
			Basic: api.StatsValuePair{Value: new(kills)},
		},
	}
	var disp *api.Display
	if fallbackName != "" || fallbackIcon != "" {
		disp = &api.Display{Name: fallbackName}
		if fallbackIcon != "" {
			disp.Icon = new(fallbackIcon)
		}
	}
	return api.WeaponInstanceMetrics{
		ReferenceID: new(refID),
		Stats:       &stats,
		Display:     disp,
	}
}

func assertAllWarningsAreStrings(t *testing.T, attrs []slog.Attr) {
	t.Helper()
	var walk func(list []slog.Attr)
	walk = func(list []slog.Attr) {
		for _, a := range list {
			if a.Key == "warning" && a.Value.Kind() != slog.KindString {
				t.Errorf("expected warning attribute to be a plain string, got kind=%v val=%v", a.Value.Kind(), a.Value.Any())
			}
			if a.Value.Kind() == slog.KindGroup {
				walk(a.Value.Group())
			}
		}
	}
	walk(attrs)
}

func findIntAttr(attrs []slog.Attr, key string) (int64, bool) {
	var walk func([]slog.Attr) (int64, bool)
	walk = func(list []slog.Attr) (int64, bool) {
		for _, a := range list {
			if a.Key == key && a.Value.Kind() == slog.KindInt64 {
				return a.Value.Int64(), true
			}
			if a.Value.Kind() == slog.KindGroup {
				if v, ok := walk(a.Value.Group()); ok {
					return v, true
				}
			}
		}
		return 0, false
	}
	return walk(attrs)
}

func findStringAttr(attrs []slog.Attr, key string) (string, bool) {
	var walk func([]slog.Attr) (string, bool)
	walk = func(list []slog.Attr) (string, bool) {
		for _, a := range list {
			if a.Key == key && a.Value.Kind() == slog.KindString {
				return a.Value.String(), true
			}
			if a.Value.Kind() == slog.KindGroup {
				if v, ok := walk(a.Value.Group()); ok {
					return v, true
				}
			}
		}
		return "", false
	}
	return walk(attrs)
}

func findBoolAttr(attrs []slog.Attr, key string) (bool, bool) {
	var walk func([]slog.Attr) (bool, bool)
	walk = func(list []slog.Attr) (bool, bool) {
		for _, a := range list {
			if a.Key == key && a.Value.Kind() == slog.KindBool {
				return a.Value.Bool(), true
			}
			if a.Value.Kind() == slog.KindGroup {
				if v, ok := walk(a.Value.Group()); ok {
					return v, true
				}
			}
		}
		return false, false
	}
	return walk(attrs)
}
func TestSessionService_RunTickScaffolding(t *testing.T) {
	svc := &service{
		store: newMemorySessionStore(),
	}
	ctx := clog.NewContext(context.Background())

	res, err := svc.RunTick(ctx, TickOptions{DryRun: true, SkipSave: true})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil SessionTickResponse")
	}
	if !res.DryRun {
		t.Fatalf("expected DryRun=true in response, got %+v", res)
	}
	if res.DurationMs < 0 {
		t.Fatalf("expected non-negative DurationMs, got %d", res.DurationMs)
	}
}
func TestRunTick_ActiveSessionHappyPathAndSkipSave(t *testing.T) {
	now := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)
	startedAt := now.Add(-30 * time.Minute)

	store := newMemorySessionStore()
	store.docs["ses-active"] = &api.Session{
		ID:          "ses-active",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   startedAt,
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.seed(api.Aggregate{
		ID:         "agg-existing",
		ActivityID: "act-already-linked",
		SnapshotLinks: map[string]api.SnapshotLink{
			"char-1": {SessionID: new("ses-active")},
		},
	})

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-priv", Activity: "Private Rumble", Location: "Burnout", IsPrivate: new(true), Period: now.Add(-1 * time.Minute)},
				{InstanceID: "act-new", Activity: "Control", Mode: new("Control"), Location: "Javelin-4", IsPrivate: new(false), Period: now.Add(-5 * time.Minute)},
				{InstanceID: "act-already-linked", Activity: "Control", Mode: new("Control"), Period: now.Add(-10 * time.Minute)},
				{InstanceID: "act-too-old", Activity: "Control", Mode: new("Control"), Period: startedAt.Add(-20 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-new": {
				"char-1": {
					PlayerStats: api.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(12),
						Deaths:   statVal(4),
						Assists:  statVal(2),
					},
					Weapons: map[string]api.WeaponInstanceMetrics{
						"1001": weaponMetrics(1001, 12, "Rose", "/img/rose.png"),
					},
				},
			},
		},
	}

	snapSvc := &fakeSessionSnapshotService{}
	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	resp, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if resp.TotalSessions != 1 || resp.SessionsProcessed != 1 || resp.LoadoutsSaved != 1 || resp.ActivitiesFoundTotal != 2 || resp.AggregatesAddedTotal != 1 || resp.ErrorsTotal != 0 {
		t.Fatalf("unexpected RunTick response: %+v", resp)
	}

	updated := store.docs["ses-active"]
	if updated.LastSeenActivityID == nil || *updated.LastSeenActivityID != "act-new" {
		t.Fatalf("expected LastSeenActivityID='act-new', got %v", updated.LastSeenActivityID)
	}
	if updated.LastSeenTimestamp == nil || !updated.LastSeenTimestamp.Equal(now) {
		t.Fatalf("expected LastSeenTimestamp=%v, got %v", now, updated.LastSeenTimestamp)
	}
	if len(updated.AggregateIDs) != 1 {
		t.Fatalf("expected 1 linked aggregate ID, got %v", updated.AggregateIDs)
	}
	if updated.Summary == nil || *updated.Summary.TotalMatches != 1 || *updated.Summary.Kills != 12 {
		t.Fatalf("expected persisted session summary, got %+v", updated.Summary)
	}

	// Second tick with SkipSave: true and a newer activity should skip snapshot.Save.
	d2Svc.activitiesByChr["char-1"] = append([]api.ActivityHistory{
		{InstanceID: "act-new-2", Activity: "Control", Mode: new("Control"), Period: now.Add(-1 * time.Minute)},
	}, d2Svc.activitiesByChr["char-1"]...)
	d2Svc.perfsByAct["act-new-2"] = d2Svc.perfsByAct["act-new"]
	snapSvc.saveCalls.Store(0)

	resp2, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("RunTick(SkipSave=true) failed: %v", err)
	}
	if snapSvc.saveCalls.Load() != 0 || resp2.LoadoutsSaved != 0 {
		t.Fatalf("expected 0 loadout saves when SkipSave=true, got calls=%d resp=%d", snapSvc.saveCalls.Load(), resp2.LoadoutsSaved)
	}
	if resp2.SessionsProcessed != 1 || resp2.AggregatesAddedTotal != 1 {
		t.Fatalf("expected activity to still link with SkipSave=true, got %+v", resp2)
	}
}

func TestRunTick_DryRunPerformsZeroWrites(t *testing.T) {
	now := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)
	staleTime := now.Add(-3 * time.Hour)
	recentComplete := now.Add(-5 * time.Minute)
	oldComplete := now.Add(-1 * time.Hour)

	store := newMemorySessionStore()
	store.docs["ses-active"] = &api.Session{
		ID:          "ses-active",
		UserID:      "user-1",
		CharacterID: "char-active",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-stale-ended"] = &api.Session{
		ID:                "ses-stale-ended",
		UserID:            "user-1",
		CharacterID:       "char-stale-1",
		StartedAt:         now.Add(-4 * time.Hour),
		LastSeenTimestamp: &staleTime,
		AggregateIDs:      []string{"agg-old"},
		CompTracking:      &api.CompTracking{Enabled: true, Start: &api.CompRankSnapshot{Points: 5000}},
		Status:            new(api.SessionPending),
	}
	store.docs["ses-stale-deleted"] = &api.Session{
		ID:                "ses-stale-deleted",
		UserID:            "user-1",
		CharacterID:       "char-stale-2",
		StartedAt:         now.Add(-4 * time.Hour),
		LastSeenTimestamp: &staleTime,
		Status:            new(api.SessionPending),
	}
	store.docs["ses-inactive"] = &api.Session{
		ID:          "ses-inactive",
		UserID:      "user-1",
		CharacterID: "char-inactive",
		StartedAt:   now.Add(-3 * time.Hour),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-recent-complete"] = &api.Session{
		ID:           "ses-recent-complete",
		UserID:       "user-1",
		CharacterID:  "char-comp",
		StartedAt:    now.Add(-1 * time.Hour),
		CompletedAt:  &recentComplete,
		AggregateIDs: []string{"agg-comp"},
		CompTracking: &api.CompTracking{Enabled: true, Start: &api.CompRankSnapshot{Points: 5200}},
		Status:       new(api.SessionComplete),
	}
	store.docs["ses-old-empty-complete"] = &api.Session{
		ID:          "ses-old-empty-complete",
		UserID:      "user-1",
		CharacterID: "char-old",
		StartedAt:   now.Add(-2 * time.Hour),
		CompletedAt: &oldComplete,
		Status:      new(api.SessionComplete),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-active": {
				{InstanceID: "act-dry-1", Activity: "Control", Period: now.Add(-5 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-dry-1": {
				"char-active": {PlayerStats: api.PlayerStats{Kills: statVal(10)}},
			},
		},
	}
	snapSvc := &fakeSessionSnapshotService{}
	aggSvc := newFakeSessionAggregateService()

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	resp, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{DryRun: true})
	if err != nil {
		t.Fatalf("RunTick(DryRun=true) failed: %v", err)
	}

	if store.writes.Load() != 0 || snapSvc.writes.Load() != 0 || aggSvc.writes.Load() != 0 {
		t.Fatalf("expected 0 writes in DryRun, got store=%d snap=%d agg=%d", store.writes.Load(), snapSvc.writes.Load(), aggSvc.writes.Load())
	}
	if !resp.DryRun {
		t.Fatal("expected resp.DryRun == true")
	}
	if resp.TotalSessions != 5 {
		t.Fatalf("expected 5 tick candidates (excluding old complete), got %d", resp.TotalSessions)
	}
	if resp.SessionsProcessed != 1 || resp.SessionsStaleEnded != 1 || resp.SessionsStaleDeleted != 1 || resp.SessionsInactiveDeleted != 1 || resp.SessionsSkipped != 1 {
		t.Fatalf("unexpected session outcome counts: %+v", resp)
	}
	if resp.ActivitiesFoundTotal != 1 || resp.AggregatesAddedTotal != 1 || resp.EmptySessionsCleaned != 1 {
		t.Fatalf("unexpected activity/cleanup counts: %+v", resp)
	}
	if resp.LoadoutsSaved != 0 || resp.CompFinalizedCount != 0 || resp.ErrorsTotal != 0 {
		t.Fatalf("expected 0 loadouts/comp/errors in dryRun, got %+v", resp)
	}
}

func TestRunTick_RecentlyCompletedLateActivityAndInProcessCompFinalize(t *testing.T) {
	now := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)
	completedAt := now.Add(-5 * time.Minute)

	store := newMemorySessionStore()
	store.docs["ses-comp"] = &api.Session{
		ID:                 "ses-comp",
		UserID:             "user-1",
		CharacterID:        "char-1",
		StartedAt:          now.Add(-45 * time.Minute),
		CompletedAt:        &completedAt,
		LastSeenActivityID: new("act-prev"),
		Status:             new(api.SessionComplete),
		CompTracking: &api.CompTracking{
			Enabled: true,
			Start:   &api.CompRankSnapshot{Points: 5800},
		},
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		snapshots: []*api.CompRankSnapshot{
			{Points: 6050, DivisionName: new("Platinum II")},
		},
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-late", Activity: "Competitive", Mode: new("Competitive"), Period: now.Add(-6 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-late": {
				"char-1": {
					PlayerStats: api.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(14),
						Deaths:   statVal(7),
						Assists:  statVal(4),
					},
				},
			},
		},
	}

	snapSvc := &fakeSessionSnapshotService{}
	svc := &service{
		store:            store,
		aggregateService: newFakeSessionAggregateService(),
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	resp, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if resp.SessionsProcessed != 1 || resp.AggregatesAddedTotal != 1 || resp.CompFinalizedCount != 1 || resp.LoadoutsSaved != 0 || resp.ErrorsTotal != 0 {
		t.Fatalf("unexpected RunTick response: %+v", resp)
	}
	if snapSvc.saveCalls.Load() != 0 {
		t.Fatalf("expected 0 snapshot Save calls for already-completed session, got %d", snapSvc.saveCalls.Load())
	}

	ses := store.docs["ses-comp"]
	if ses.LastSeenActivityID == nil || *ses.LastSeenActivityID != "act-prev" {
		t.Fatalf("expected completed session LastSeenActivityID to remain 'act-prev', got %v", ses.LastSeenActivityID)
	}
	if ses.Summary == nil || *ses.Summary.TotalMatches != 1 {
		t.Fatalf("expected recomputed summary on completed session, got %+v", ses.Summary)
	}
	if ses.CompTracking == nil || ses.CompTracking.End == nil || ses.CompTracking.End.Points != 6050 {
		t.Fatalf("expected in-process comp finalization end=6050, got %+v", ses.CompTracking)
	}
	if ses.CompTracking.PointDelta == nil || *ses.CompTracking.PointDelta != 250 {
		t.Fatalf("expected PointDelta=250, got %+v", ses.CompTracking.PointDelta)
	}
}

func TestRunTick_StaleAndInactiveLifecycle(t *testing.T) {
	now := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)
	staleTime := now.Add(-3 * time.Hour)

	store := newMemorySessionStore()
	store.docs["ses-1-stale-end"] = &api.Session{
		ID:                "ses-1-stale-end",
		UserID:            "user-1",
		CharacterID:       "char-1",
		StartedAt:         now.Add(-4 * time.Hour),
		LastSeenTimestamp: &staleTime,
		AggregateIDs:      []string{"agg-1"},
		Status:            new(api.SessionPending),
		CompTracking: &api.CompTracking{
			Enabled: true,
			Start:   &api.CompRankSnapshot{Points: 4000},
		},
	}
	store.docs["ses-2-stale-del"] = &api.Session{
		ID:                "ses-2-stale-del",
		UserID:            "user-1",
		CharacterID:       "char-2",
		StartedAt:         now.Add(-4 * time.Hour),
		LastSeenTimestamp: &staleTime,
		Status:            new(api.SessionPending),
	}
	store.docs["ses-3-inactive-del"] = &api.Session{
		ID:          "ses-3-inactive-del",
		UserID:      "user-1",
		CharacterID: "char-3",
		StartedAt:   now.Add(-3 * time.Hour),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-4-inactive-with-aggs"] = &api.Session{
		ID:           "ses-4-inactive-with-aggs",
		UserID:       "user-1",
		CharacterID:  "char-3b",
		StartedAt:    now.Add(-3 * time.Hour),
		AggregateIDs: []string{"agg-1"},
		Status:       new(api.SessionPending),
		CompTracking: &api.CompTracking{
			Enabled: true,
			Start:   &api.CompRankSnapshot{Points: 4500},
		},
	}
	store.docs["ses-5-seen-skip"] = &api.Session{
		ID:                 "ses-5-seen-skip",
		UserID:             "user-1",
		CharacterID:        "char-4",
		StartedAt:          now.Add(-30 * time.Minute),
		LastSeenActivityID: new("act-same"),
		Status:             new(api.SessionPending),
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.seed(api.Aggregate{
		ID:         "agg-1",
		ActivityID: "act-1",
		ActivityDetails: api.ActivityHistory{
			InstanceID: "act-1",
			Mode:       new("Competitive"),
		},
		Performance: map[string]api.InstancePerformance{
			"char-1": {PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(8), Deaths: statVal(4)}},
		},
	})

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		snapshots: []*api.CompRankSnapshot{{Points: 4120}, {Points: 4600}},
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-4": {
				{InstanceID: "act-same", Activity: "Control", Period: now.Add(-10 * time.Minute)},
			},
		},
		activityErrByCh: map[string]error{
			// Expiring sessions must still expire cleanly even if Bungie activity/loadout calls would error.
			"char-2": errors.New("no activities found"),
			"char-3": errors.New("no activities found"),
		},
	}
	snapSvc := &fakeSessionSnapshotService{
		saveErrByChar: map[string]error{
			"char-1": errors.New("bungie 503"),
			"char-3": errors.New("bungie 503"),
		},
	}

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	resp, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if resp.SessionsStaleEnded != 2 || resp.SessionsStaleDeleted != 1 || resp.SessionsInactiveDeleted != 1 || resp.SessionsSkipped != 1 || resp.CompFinalizedCount != 2 || resp.LoadoutsSaved != 1 || resp.ErrorsTotal != 0 {
		t.Fatalf("unexpected RunTick counts: %+v", resp)
	}
	if snapSvc.saveCalls.Load() != 1 {
		t.Fatalf("expected Save called only for active non-expiring session (1), got %d", snapSvc.saveCalls.Load())
	}

	ended := store.docs["ses-1-stale-end"]
	if ended == nil || ended.Status == nil || *ended.Status != api.SessionComplete {
		t.Fatalf("expected ses-1-stale-end to be completed, got %+v", ended)
	}
	if ended.CompletedBy == nil || ended.CompletedBy.ID != "system" {
		t.Fatalf("expected CompletedBy system, got %+v", ended.CompletedBy)
	}
	if ended.Summary == nil || *ended.Summary.TotalMatches != 1 {
		t.Fatalf("expected summary computed on auto-end, got %+v", ended.Summary)
	}
	if ended.CompTracking == nil || ended.CompTracking.End == nil || *ended.CompTracking.PointDelta != 120 {
		t.Fatalf("expected comp finalized on auto-end with delta=120, got %+v", ended.CompTracking)
	}
	endedInactive := store.docs["ses-4-inactive-with-aggs"]
	if endedInactive == nil || endedInactive.Status == nil || *endedInactive.Status != api.SessionComplete {
		t.Fatalf("expected inactive session with aggregates to be completed rather than deleted, got %+v", endedInactive)
	}
	if endedInactive.CompTracking == nil || endedInactive.CompTracking.End == nil || *endedInactive.CompTracking.PointDelta != 100 {
		t.Fatalf("expected comp finalized on ended inactive session with delta=100, got %+v", endedInactive.CompTracking)
	}
	if _, exists := store.docs["ses-2-stale-del"]; exists {
		t.Fatal("expected stale session with 0 aggregates to be deleted")
	}
	if _, exists := store.docs["ses-3-inactive-del"]; exists {
		t.Fatal("expected inactive session with 0 aggregates to be deleted")
	}
}

func TestRunTick_MissingPerformanceWarningAndPartialFailureResilience(t *testing.T) {
	now := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)

	store := newMemorySessionStore()
	store.docs["ses-1-missing-perf"] = &api.Session{
		ID:          "ses-1-missing-perf",
		UserID:      "user-ok",
		CharacterID: "char-missing-perf",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-2-bad-user"] = &api.Session{
		ID:          "ses-2-bad-user",
		UserID:      "user-missing",
		CharacterID: "char-bad-user",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-3-save-fail"] = &api.Session{
		ID:          "ses-3-save-fail",
		UserID:      "user-ok",
		CharacterID: "char-save-fail",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-4-healthy"] = &api.Session{
		ID:          "ses-4-healthy",
		UserID:      "user-ok",
		CharacterID: "char-healthy",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		users: map[string]*domain.User{
			"user-ok": {
				ID:                  "user-ok",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		},
	}
	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-missing-perf": {
				{InstanceID: "act-no-char", Activity: "Control", Period: now.Add(-5 * time.Minute)},
			},
			"char-healthy": {
				{InstanceID: "act-healthy", Activity: "Control", Mode: new("Control"), Period: now.Add(-5 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-no-char": {
				"other-character": {PlayerStats: api.PlayerStats{Kills: statVal(5)}},
			},
			"act-healthy": {
				"char-healthy": {
					PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(9), Deaths: statVal(3)},
					Weapons: map[string]api.WeaponInstanceMetrics{
						"1001": weaponMetrics(1001, 9, "Rose", "/img/rose.png"),
					},
				},
			},
		},
	}
	snapSvc := &fakeSessionSnapshotService{
		saveErrByChar: map[string]error{
			"char-save-fail": errors.New("bungie timeout"),
		},
	}

	svc := &service{
		store:            store,
		aggregateService: newFakeSessionAggregateService(),
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	ctx := clog.NewContext(context.Background())
	resp, err := svc.RunTick(ctx, TickOptions{})
	if err != nil {
		t.Fatalf("RunTick should return response despite per-session errors, got err: %v", err)
	}

	if resp.TotalSessions != 4 {
		t.Fatalf("expected TotalSessions=4, got %d", resp.TotalSessions)
	}
	if resp.SessionsSkipped != 1 || resp.SessionsErrored != 1 || resp.LoadoutsFailed != 1 || resp.LoadoutsSaved != 2 || resp.SessionsProcessed != 1 || resp.AggregatesAddedTotal != 1 || resp.ErrorsTotal != 2 {
		t.Fatalf("unexpected RunTick counts: %+v", resp)
	}

	bag := clog.BagFromContext(ctx)
	if !bag.HasWarning() {
		t.Fatal("expected canonical FieldBag warning to propagate from missing performance entry")
	}
	assertAllWarningsAreStrings(t, bag.Attrs())
}

func TestRunTick_SnapshotHistoryThrottling(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)
	now := t0

	store := newMemorySessionStore()
	store.docs["ses-throttle"] = &api.Session{
		ID:          "ses-throttle",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   t0,
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}

	currentHash := "hash-loadout-a"
	currentSnapID := "snap-a"
	var seenOpts []snapshot.SessionCheckInOptions

	snapSvc := &fakeSessionSnapshotService{
		checkInFn: func(_, _, _ string, opts snapshot.SessionCheckInOptions) (snapshot.SessionCheckInResult, error) {
			seenOpts = append(seenOpts, opts)
			if opts.LastSnapshotID != "" &&
				opts.LastSnapshotHash == currentHash &&
				!opts.LastSnapshotRecordedAt.IsZero() &&
				now.Sub(opts.LastSnapshotRecordedAt) < opts.HeartbeatInterval {
				return snapshot.SessionCheckInResult{
					SnapshotID:      opts.LastSnapshotID,
					SnapshotHash:    currentHash,
					HistoryRecorded: false,
					RecordedAt:      opts.LastSnapshotRecordedAt,
				}, nil
			}
			return snapshot.SessionCheckInResult{
				SnapshotID:      currentSnapID,
				SnapshotHash:    currentHash,
				HistoryRecorded: true,
				RecordedAt:      now,
			}, nil
		},
	}

	svc := &service{
		store:            store,
		aggregateService: newFakeSessionAggregateService(),
		userService:      uSvc,
		compRanks:        &fakeSessionD2Service{},
		activityHistory:  &fakeSessionD2Service{},
		performances:     &fakeSessionD2Service{},
		snapshotService:  snapSvc,
		manifestService:  &fakeSessionManifestService{},
		nowFn:            func() time.Time { return now },
	}

	// Tick 1 (t=0m): initial session check-in records history and persists last-snapshot metadata.
	ctx1 := clog.NewContext(context.Background())
	resp1, err := svc.RunTick(ctx1, TickOptions{})
	if err != nil {
		t.Fatalf("Tick 1 failed: %v", err)
	}
	if resp1.LoadoutsSaved != 1 || snapSvc.writes.Load() != 1 || store.writes.Load() != 1 {
		t.Fatalf("Tick 1 expected 1 loadout save & 1 store write, got resp=%+v snapWrites=%d storeWrites=%d", resp1, snapSvc.writes.Load(), store.writes.Load())
	}
	if v, ok := findIntAttr(clog.BagFromContext(ctx1).Attrs(), "loadoutsThrottled"); !ok || v != 0 {
		t.Fatalf("Tick 1 expected loadoutsThrottled=0 in wide event, got ok=%v v=%d", ok, v)
	}
	if seenOpts[0].HeartbeatInterval != snapshotHeartbeatPeriod || seenOpts[0].LastSnapshotHash != "" {
		t.Fatalf("Tick 1 unexpected checkIn options: %+v", seenOpts[0])
	}
	if rec := store.lastSnapshots["ses-throttle"]; rec.snapshotID != "snap-a" || rec.hash != "hash-loadout-a" || !rec.recordedAt.Equal(t0) {
		t.Fatalf("Tick 1 expected persisted lastSnapshot metadata, got %+v", rec)
	}

	// Tick 2 (t=10m, unchanged loadout): skips history, skips session store writes, and logs loadoutsThrottled=1.
	now = t0.Add(10 * time.Minute)
	ctx2 := clog.NewContext(context.Background())
	resp2, err := svc.RunTick(ctx2, TickOptions{})
	if err != nil {
		t.Fatalf("Tick 2 failed: %v", err)
	}
	if resp2.LoadoutsSaved != 0 || snapSvc.writes.Load() != 1 || store.writes.Load() != 1 {
		t.Fatalf("Tick 2 expected throttled skip (0 new writes), got resp=%+v snapWrites=%d storeWrites=%d", resp2, snapSvc.writes.Load(), store.writes.Load())
	}
	if v, ok := findIntAttr(clog.BagFromContext(ctx2).Attrs(), "loadoutsThrottled"); !ok || v != 1 {
		t.Fatalf("Tick 2 expected loadoutsThrottled=1 in wide event, got ok=%v v=%d", ok, v)
	}
	if seenOpts[1].LastSnapshotID != "snap-a" || seenOpts[1].LastSnapshotHash != "hash-loadout-a" || !seenOpts[1].LastSnapshotRecordedAt.Equal(t0) {
		t.Fatalf("Tick 2 expected prior snapshot metadata passed in, got %+v", seenOpts[1])
	}

	// Tick 3 (t=15m, loadout hash changes): immediately records new history and updates metadata.
	now = t0.Add(15 * time.Minute)
	currentHash = "hash-loadout-b"
	currentSnapID = "snap-b"
	resp3, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{})
	if err != nil {
		t.Fatalf("Tick 3 failed: %v", err)
	}
	if resp3.LoadoutsSaved != 1 || snapSvc.writes.Load() != 2 || store.writes.Load() != 2 {
		t.Fatalf("Tick 3 expected immediate save on hash change, got resp=%+v snapWrites=%d storeWrites=%d", resp3, snapSvc.writes.Load(), store.writes.Load())
	}
	if rec := store.lastSnapshots["ses-throttle"]; rec.snapshotID != "snap-b" || rec.hash != "hash-loadout-b" || !rec.recordedAt.Equal(now) {
		t.Fatalf("Tick 3 expected updated lastSnapshot metadata, got %+v", rec)
	}

	// Tick 4 (t=44m58s, 29m58s after Tick 3): 28m cushion absorbs cron dispatch jitter so Tick 6 emits heartbeat.
	now = t0.Add(45*time.Minute - 2*time.Second)
	ctx4 := clog.NewContext(context.Background())
	resp4, err := svc.RunTick(ctx4, TickOptions{})
	if err != nil {
		t.Fatalf("Tick 4 failed: %v", err)
	}
	if resp4.LoadoutsSaved != 1 || snapSvc.writes.Load() != 3 || store.writes.Load() != 3 {
		t.Fatalf("Tick 4 expected heartbeat save with cron jitter cushion, got resp=%+v snapWrites=%d storeWrites=%d", resp4, snapSvc.writes.Load(), store.writes.Load())
	}
	if v, ok := findIntAttr(clog.BagFromContext(ctx4).Attrs(), "loadoutsThrottled"); !ok || v != 0 {
		t.Fatalf("Tick 4 expected loadoutsThrottled=0 on heartbeat tick, got ok=%v v=%d", ok, v)
	}
	if rec := store.lastSnapshots["ses-throttle"]; !rec.recordedAt.Equal(now) {
		t.Fatalf("Tick 4 expected updated recordedAt=%v, got %+v", now, rec)
	}
}
func TestRunTick_CompletedSessionRefreshesIncompletePGCR(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 4, 0, 5, 0, time.UTC)
	now := t0
	completedAt := t0.Add(-40 * time.Second)

	store := newMemorySessionStore()
	store.docs["ses-completed"] = &api.Session{
		ID:          "ses-completed",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   t0.Add(-45 * time.Minute),
		CompletedAt: &completedAt,
		Status:      new(api.SessionComplete),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-17289048887", Activity: "Competitive", Mode: new("Zone Control"), Period: t0.Add(-15 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-17289048887": {
				// Tick 1: Bungie PGCR returned entry.Values before entry.Extended (extra/weapons) was ready.
				"char-1": {
					PlayerStats: api.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(20),
						Deaths:   statVal(8),
						Assists:  statVal(4),
					},
				},
			},
		},
	}

	snapSvc := &fakeSessionSnapshotService{
		findBestFitFn: func(_, characterID string, _ time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
			if len(weapons) == 0 {
				return nil, domain.SnapshotLink{
					CharacterID:      characterID,
					ConfidenceLevel:  domain.ConfidenceNoMatch,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        now,
				}, nil
			}
			snapID := "snap-expected"
			return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
				CharacterID:      characterID,
				SnapshotID:       snapID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			}, nil
		},
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.nowFn = func() time.Time { return now }

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	// Tick 1: persists match immediately with noMatch and logs warning.
	ctx1 := clog.NewContext(context.Background())
	resp1, err := svc.RunTick(ctx1, TickOptions{})
	if err != nil {
		t.Fatalf("Tick 1 failed: %v", err)
	}
	if resp1.SessionsProcessed != 1 || resp1.AggregatesAddedTotal != 1 || resp1.ErrorsTotal != 0 {
		t.Fatalf("Tick 1 unexpected response: %+v", resp1)
	}
	if !clog.BagFromContext(ctx1).HasWarning() {
		t.Fatal("Tick 1 expected incomplete_pgcr_extended warning")
	}
	assertAllWarningsAreStrings(t, clog.BagFromContext(ctx1).Attrs())

	aggAfterTick1 := aggSvc.byActivity["act-17289048887"]
	if aggAfterTick1 == nil {
		t.Fatal("Tick 1 expected aggregate to be created")
	}
	if aggAfterTick1.SnapshotLinks["char-1"].SnapshotID != nil || aggAfterTick1.SnapshotLinks["char-1"].ConfidenceLevel != api.NoMatchConfidenceLevel {
		t.Fatalf("Tick 1 expected noMatch without snapshot, got %+v", aggAfterTick1.SnapshotLinks["char-1"])
	}

	// Tick 2 (+5m, within 15m completed grace window): Bungie PGCR extended stats & weapons are now populated.
	now = t0.Add(5 * time.Minute)
	extraStats := map[string]api.UniqueStatValue{
		"precisionKills": {Basic: api.StatsValuePair{Value: new(float64(9))}},
	}
	d2Svc.perfsByAct["act-17289048887"] = map[string]api.InstancePerformance{
		"char-1": {
			PlayerStats: api.PlayerStats{
				Standing: statVal(0),
				Kills:    statVal(20),
				Deaths:   statVal(8),
				Assists:  statVal(4),
			},
			Extra: &extraStats,
			Weapons: map[string]api.WeaponInstanceMetrics{
				"2819552809": weaponMetrics(2819552809, 11, "Energy Pulse", "/img/pulse.png"),
				"1432682459": weaponMetrics(1432682459, 7, "Kinetic Shotgun", "/img/shotty.png"),
			},
		},
	}

	ctx2 := clog.NewContext(context.Background())
	resp2, err := svc.RunTick(ctx2, TickOptions{})
	if err != nil {
		t.Fatalf("Tick 2 failed: %v", err)
	}
	if resp2.SessionsProcessed != 1 || resp2.AggregatesAddedTotal != 0 || resp2.ErrorsTotal != 0 {
		t.Fatalf("Tick 2 unexpected response (expected refresh with 0 newly added aggregates): %+v", resp2)
	}
	if v, ok := findIntAttr(clog.BagFromContext(ctx2).Attrs(), "aggregatesRefreshed"); !ok || v != 1 {
		t.Fatalf("Tick 2 expected aggregatesRefreshed=1, got ok=%v v=%d", ok, v)
	}

	aggAfterTick2 := aggSvc.byActivity["act-17289048887"]
	link := aggAfterTick2.SnapshotLinks["char-1"]
	if link.SnapshotID == nil || *link.SnapshotID != "snap-expected" || link.ConfidenceLevel != api.HighConfidenceLevel {
		t.Fatalf("Tick 2 expected refreshed High confidence link to snap-expected, got %+v", link)
	}
	if !slices.Contains(aggAfterTick2.SnapshotIds, "snap-expected") {
		t.Fatalf("Tick 2 expected snapshotIds to contain snap-expected, got %v", aggAfterTick2.SnapshotIds)
	}
	if len(aggAfterTick2.Performance["char-1"].Weapons) != 2 || aggAfterTick2.Performance["char-1"].Extra == nil {
		t.Fatalf("Tick 2 expected refreshed weapons and extra stats, got %+v", aggAfterTick2.Performance["char-1"])
	}

	ses := store.docs["ses-completed"]
	if len(ses.AggregateIDs) != 1 {
		t.Fatalf("Tick 2 must not duplicate AggregateIDs on refresh, got %v", ses.AggregateIDs)
	}
	if ses.Summary == nil || *ses.Summary.TotalMatches != 1 || *ses.Summary.Kills != 20 {
		t.Fatalf("Tick 2 expected recomputed summary without double-counting, got %+v", ses.Summary)
	}
	if ses.Summary.TopWeapons == nil || len(*ses.Summary.TopWeapons) != 2 {
		t.Fatalf("Tick 2 expected TopWeapons populated after refresh, got %+v", ses.Summary.TopWeapons)
	}

	// Tick 3 (+10m): already refreshed and complete, so it must be skipped with zero PGCR calls or writes.
	now = t0.Add(10 * time.Minute)
	d2Svc.perfCalls.Store(0)
	writesBeforeTick3 := aggSvc.writes.Load()

	resp3, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{})
	if err != nil {
		t.Fatalf("Tick 3 failed: %v", err)
	}
	if resp3.SessionsSkipped != 1 || resp3.SessionsProcessed != 0 || d2Svc.perfCalls.Load() != 0 || aggSvc.writes.Load() != writesBeforeTick3 {
		t.Fatalf("Tick 3 expected clean skip with 0 PGCR calls/writes, got resp=%+v perfCalls=%d writes=%d->%d", resp3, d2Svc.perfCalls.Load(), writesBeforeTick3, aggSvc.writes.Load())
	}
}

func TestRunTick_ActiveSessionIncompletePGCRRetryAndWindowExpiry(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 5, 0, 0, 0, time.UTC)
	now := t0

	store := newMemorySessionStore()
	store.docs["ses-active"] = &api.Session{
		ID:          "ses-active",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   t0.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-inc", Activity: "Control", Mode: new("Control"), Period: t0.Add(-5 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-inc": {
				"char-1": {
					PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(15), Deaths: statVal(5)},
				},
			},
		},
	}

	snapSvc := &fakeSessionSnapshotService{
		findBestFitFn: func(_, characterID string, _ time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
			if len(weapons) == 0 {
				return nil, domain.SnapshotLink{
					CharacterID:      characterID,
					ConfidenceLevel:  domain.ConfidenceNoMatch,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        now,
				}, nil
			}
			snapID := "snap-active"
			return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
				CharacterID:      characterID,
				SnapshotID:       snapID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			}, nil
		},
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.nowFn = func() time.Time { return now }

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	// Tick 1 (t=0): incomplete PGCR saved, but LastSeenActivityID is NOT advanced yet.
	resp1, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("Tick 1 failed: %v", err)
	}
	if resp1.SessionsProcessed != 1 || resp1.AggregatesAddedTotal != 1 {
		t.Fatalf("Tick 1 unexpected response: %+v", resp1)
	}
	if store.docs["ses-active"].LastSeenActivityID != nil {
		t.Fatalf("Tick 1 should hold LastSeenActivityID while PGCR is incomplete, got %v", *store.docs["ses-active"].LastSeenActivityID)
	}
	if ts := store.docs["ses-active"].LastSeenTimestamp; ts == nil || !ts.Equal(t0) {
		t.Fatalf("Tick 1 expected LastSeenTimestamp=%v even while holding LastSeenActivityID, got %v", t0, ts)
	}

	// Tick 2 (t=5m): Bungie STILL returns incomplete PGCR -> no redundant aggregate write, LastSeenActivityID still held.
	now = t0.Add(5 * time.Minute)
	aggWritesBeforeTick2 := aggSvc.writes.Load()
	resp2, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("Tick 2 failed: %v", err)
	}
	if resp2.SessionsSkipped != 1 || resp2.SessionsProcessed != 0 || aggSvc.writes.Load() != aggWritesBeforeTick2 {
		t.Fatalf("Tick 2 expected skip with no aggregate rewrite, got resp=%+v aggWrites=%d->%d", resp2, aggWritesBeforeTick2, aggSvc.writes.Load())
	}
	if store.docs["ses-active"].LastSeenActivityID != nil {
		t.Fatalf("Tick 2 should continue holding LastSeenActivityID while still incomplete, got %v", *store.docs["ses-active"].LastSeenActivityID)
	}

	// Tick 3 (t=10m): Bungie returns complete PGCR -> refreshes aggregate AND advances LastSeenActivityID.
	now = t0.Add(10 * time.Minute)
	extraStats := map[string]api.UniqueStatValue{
		"precisionKills": {Basic: api.StatsValuePair{Value: new(float64(6))}},
	}
	d2Svc.perfsByAct["act-inc"] = map[string]api.InstancePerformance{
		"char-1": {
			PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(15), Deaths: statVal(5)},
			Extra:       &extraStats,
			Weapons: map[string]api.WeaponInstanceMetrics{
				"1001": weaponMetrics(1001, 15, "Rose", "/img/rose.png"),
			},
		},
	}

	resp3, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("Tick 3 failed: %v", err)
	}
	if resp3.SessionsProcessed != 1 || resp3.AggregatesAddedTotal != 0 {
		t.Fatalf("Tick 3 unexpected response: %+v", resp3)
	}
	ses := store.docs["ses-active"]
	if ses.LastSeenActivityID == nil || *ses.LastSeenActivityID != "act-inc" {
		t.Fatalf("Tick 3 expected LastSeenActivityID to advance to 'act-inc', got %v", ses.LastSeenActivityID)
	}
	if len(ses.AggregateIDs) != 1 || ses.Summary == nil || ses.Summary.TopWeapons == nil || len(*ses.Summary.TopWeapons) != 1 {
		t.Fatalf("Tick 3 expected deduplicated AggregateIDs and populated TopWeapons, got aggs=%v summary=%+v", ses.AggregateIDs, ses.Summary)
	}
}

func TestRunTick_PendingRetryUpdatesLastSeenAndPreventsPrematureExpiry(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 5, 30, 0, 0, time.UTC)

	tests := []struct {
		name             string
		setupSession     func(store *memorySessionStore, aggSvc *fakeSessionAggregateService)
		wantHeldActivity *string
		activities       []api.ActivityHistory
	}{
		{
			name: "inactive session near cutoff does not expire after partial PGCR",
			setupSession: func(store *memorySessionStore, _ *fakeSessionAggregateService) {
				store.docs["ses-near-cutoff"] = &api.Session{
					ID:          "ses-near-cutoff",
					UserID:      "user-1",
					CharacterID: "char-1",
					StartedAt:   t0.Add(-118 * time.Minute),
					Status:      new(api.SessionPending),
				}
			},
			wantHeldActivity: nil,
			activities: []api.ActivityHistory{
				{InstanceID: "act-inc", Activity: "Control", Mode: new("Control"), Period: t0.Add(-2 * time.Minute)},
			},
		},
		{
			name: "stale session near cutoff refreshes lastSeenTimestamp while holding cursor",
			setupSession: func(store *memorySessionStore, aggSvc *fakeSessionAggregateService) {
				prevSeen := t0.Add(-118 * time.Minute)
				store.docs["ses-near-cutoff"] = &api.Session{
					ID:                 "ses-near-cutoff",
					UserID:             "user-1",
					CharacterID:        "char-1",
					StartedAt:          t0.Add(-150 * time.Minute),
					LastSeenActivityID: new("act-prev"),
					LastSeenTimestamp:  &prevSeen,
					AggregateIDs:       []string{"agg-prev"},
					Status:             new(api.SessionPending),
				}
				store.updatedAt["ses-near-cutoff"] = prevSeen
				aggSvc.seed(api.Aggregate{
					ID:         "agg-prev",
					ActivityID: "act-prev",
					CreatedAt:  prevSeen,
					Performance: map[string]api.InstancePerformance{
						"char-1": {
							PlayerStats: api.PlayerStats{Kills: statVal(10), Deaths: statVal(5)},
							Extra:       &map[string]api.UniqueStatValue{},
						},
					},
				})
			},
			wantHeldActivity: new("act-prev"),
			activities: []api.ActivityHistory{
				{InstanceID: "act-inc", Activity: "Control", Mode: new("Control"), Period: t0.Add(-2 * time.Minute)},
				{InstanceID: "act-prev", Activity: "Control", Mode: new("Control"), Period: t0.Add(-120 * time.Minute)},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := t0
			store := newMemorySessionStore()
			aggSvc := newFakeSessionAggregateService()
			aggSvc.nowFn = func() time.Time { return now }
			tc.setupSession(store, aggSvc)

			uSvc := &fakeSessionUserService{
				u: &domain.User{
					ID:                  "user-1",
					PrimaryMembershipID: "12345",
					Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
				},
			}
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]api.ActivityHistory{
					"char-1": tc.activities,
				},
				perfsByAct: map[string]map[string]api.InstancePerformance{
					"act-inc": {
						"char-1": {PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(12), Deaths: statVal(4)}},
					},
				},
			}
			snapSvc := &fakeSessionSnapshotService{
				findBestFitFn: func(_, characterID string, _ time.Time, _ map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
					return nil, domain.SnapshotLink{
						CharacterID:      characterID,
						ConfidenceLevel:  domain.ConfidenceNoMatch,
						ConfidenceSource: domain.ConfidenceSourceSystem,
						CreatedAt:        now,
					}, nil
				},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      uSvc,
				compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
				snapshotService: snapSvc,
				manifestService: &fakeSessionManifestService{},
				nowFn:           func() time.Time { return now },
			}

			// Tick 1 (t=0, 118m since start/lastSeen): partial PGCR saves aggregate and bumps LastSeenTimestamp, holding LastSeenActivityID.
			resp1, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
			if err != nil {
				t.Fatalf("Tick 1 failed: %v", err)
			}
			if resp1.SessionsProcessed != 1 || resp1.AggregatesAddedTotal != 1 {
				t.Fatalf("Tick 1 unexpected response: %+v", resp1)
			}
			ses := store.docs["ses-near-cutoff"]
			if ses.LastSeenTimestamp == nil || !ses.LastSeenTimestamp.Equal(t0) {
				t.Fatalf("Tick 1 expected LastSeenTimestamp=%v, got %v", t0, ses.LastSeenTimestamp)
			}
			if (tc.wantHeldActivity == nil) != (ses.LastSeenActivityID == nil) ||
				(tc.wantHeldActivity != nil && *ses.LastSeenActivityID != *tc.wantHeldActivity) {
				t.Fatalf("Tick 1 expected LastSeenActivityID=%v, got %v", tc.wantHeldActivity, ses.LastSeenActivityID)
			}

			// Tick 2 (t=5m, 123m since original start/lastSeen > 2h CutOffDuration): session must stay active rather than expiring.
			now = t0.Add(5 * time.Minute)
			resp2, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
			if err != nil {
				t.Fatalf("Tick 2 failed: %v", err)
			}
			if resp2.SessionsStaleEnded != 0 || resp2.SessionsInactiveDeleted != 0 || resp2.SessionsStaleDeleted != 0 {
				t.Fatalf("Tick 2 prematurely expired active session: %+v", resp2)
			}
			if ses.Status == nil || *ses.Status != api.SessionPending {
				t.Fatalf("Tick 2 expected session to remain pending, got %v", ses.Status)
			}
		})
	}
}

func TestRunTick_IncompletePGCRStopsRetryingAfterWindow(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)
	now := t0

	store := newMemorySessionStore()
	store.docs["ses-expired-retry"] = &api.Session{
		ID:           "ses-expired-retry",
		UserID:       "user-1",
		CharacterID:  "char-1",
		StartedAt:    t0.Add(-40 * time.Minute),
		AggregateIDs: []string{"agg-old-inc"},
		Status:       new(api.SessionPending),
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.seed(api.Aggregate{
		ID:         "agg-old-inc",
		ActivityID: "act-old-inc",
		CreatedAt:  t0.Add(-35 * time.Minute),
		SnapshotLinks: map[string]api.SnapshotLink{
			"char-1": {
				CharacterID:      "char-1",
				SessionID:        new("ses-expired-retry"),
				ConfidenceLevel:  api.NoMatchConfidenceLevel,
				ConfidenceSource: api.SystemConfidenceSource,
				CreatedAt:        t0.Add(-35 * time.Minute),
			},
		},
		Performance: map[string]api.InstancePerformance{
			"char-1": {PlayerStats: api.PlayerStats{Kills: statVal(10)}},
		},
	})

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-old-inc", Activity: "Control", Period: t0.Add(-36 * time.Minute)},
			},
		},
	}

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: &fakeSessionSnapshotService{},
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	resp, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if resp.SessionsSkipped != 1 || d2Svc.perfCalls.Load() != 0 {
		t.Fatalf("expected expired retry window to skip without GetPerformances, got resp=%+v perfCalls=%d", resp, d2Svc.perfCalls.Load())
	}
	if got := store.docs["ses-expired-retry"].LastSeenActivityID; got == nil || *got != "act-old-inc" {
		t.Fatalf("expected LastSeenActivityID to advance once retry window expired, got %v", got)
	}

	// Verify guardrails: manual links and complete 0-kill matches (Extra != nil) do not trigger refresh.
	extra := map[string]api.UniqueStatValue{}
	manualAgg := &api.Aggregate{
		CreatedAt: now.Add(-5 * time.Minute),
		SnapshotLinks: map[string]api.SnapshotLink{
			"char-1": {
				SessionID:        new("ses-1"),
				ConfidenceSource: api.UserConfidenceSource,
				CreatedAt:        now.Add(-5 * time.Minute),
			},
		},
		Performance: map[string]api.InstancePerformance{
			"char-1": {PlayerStats: api.PlayerStats{Kills: statVal(10)}},
		},
	}
	if needsPerformanceRefresh(manualAgg, "char-1", now) {
		t.Fatal("expected manual confidence link not to trigger refresh")
	}

	zeroKillCompleteAgg := &api.Aggregate{
		CreatedAt: now.Add(-5 * time.Minute),
		SnapshotLinks: map[string]api.SnapshotLink{
			"char-1": {
				SessionID:        new("ses-1"),
				ConfidenceSource: api.SystemConfidenceSource,
				CreatedAt:        now.Add(-5 * time.Minute),
			},
		},
		Performance: map[string]api.InstancePerformance{
			"char-1": {
				PlayerStats: api.PlayerStats{Kills: statVal(0)},
				Extra:       &extra,
			},
		},
	}
	if needsPerformanceRefresh(zeroKillCompleteAgg, "char-1", now) {
		t.Fatal("expected complete 0-kill match with Extra != nil not to trigger refresh")
	}
}

func TestRunTick_DryRunIncompletePGCRParity(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 6, 30, 0, 0, time.UTC)

	store := newMemorySessionStore()
	store.docs["ses-dry"] = &api.Session{
		ID:           "ses-dry",
		UserID:       "user-1",
		CharacterID:  "char-1",
		StartedAt:    t0.Add(-20 * time.Minute),
		AggregateIDs: []string{"agg-inc"},
		Status:       new(api.SessionPending),
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.seed(api.Aggregate{
		ID:         "agg-inc",
		ActivityID: "act-inc",
		CreatedAt:  t0.Add(-5 * time.Minute),
		SnapshotLinks: map[string]api.SnapshotLink{
			"char-1": {
				CharacterID:      "char-1",
				SessionID:        new("ses-dry"),
				ConfidenceLevel:  api.NoMatchConfidenceLevel,
				ConfidenceSource: api.SystemConfidenceSource,
				CreatedAt:        t0.Add(-5 * time.Minute),
			},
		},
		Performance: map[string]api.InstancePerformance{
			"char-1": {PlayerStats: api.PlayerStats{Kills: statVal(12), Deaths: statVal(4)}},
		},
	})

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "12345",
			Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-inc", Activity: "Control", Period: t0.Add(-6 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-inc": {
				"char-1": {PlayerStats: api.PlayerStats{Kills: statVal(12), Deaths: statVal(4)}},
			},
		},
	}
	snapSvc := &fakeSessionSnapshotService{}

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return t0 },
	}

	// Dry-run while PGCR is still incomplete: matches live tick (skipped, 0 refreshed, warning emitted, 0 DB writes).
	ctx1 := clog.NewContext(context.Background())
	resp1, err := svc.RunTick(ctx1, TickOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run Tick 1 failed: %v", err)
	}
	if resp1.SessionsSkipped != 1 || resp1.SessionsProcessed != 0 || resp1.AggregatesAddedTotal != 0 {
		t.Fatalf("dry-run Tick 1 expected skip on still-incomplete PGCR, got %+v", resp1)
	}
	if got, ok := findIntAttr(clog.BagFromContext(ctx1).Attrs(), "aggregatesRefreshed"); !ok || got != 0 {
		t.Fatalf("dry-run Tick 1 expected aggregatesRefreshed=0, got %d (found=%v)", got, ok)
	}
	if !clog.BagFromContext(ctx1).HasWarning() {
		t.Fatal("dry-run Tick 1 expected incomplete_pgcr_extended warning")
	}
	if store.writes.Load() != 0 || aggSvc.writes.Load() != 0 || snapSvc.writes.Load() != 0 {
		t.Fatalf("dry-run Tick 1 must perform zero writes, got store=%d agg=%d snap=%d", store.writes.Load(), aggSvc.writes.Load(), snapSvc.writes.Load())
	}

	// Dry-run once PGCR is complete: reports processed + refreshed with still zero DB writes.
	extra := map[string]api.UniqueStatValue{
		"precisionKills": {Basic: api.StatsValuePair{Value: new(float64(5))}},
	}
	d2Svc.perfsByAct["act-inc"] = map[string]api.InstancePerformance{
		"char-1": {
			PlayerStats: api.PlayerStats{Kills: statVal(12), Deaths: statVal(4)},
			Extra:       &extra,
			Weapons: map[string]api.WeaponInstanceMetrics{
				"1001": weaponMetrics(1001, 12, "Rose", "/img/rose.png"),
			},
		},
	}

	ctx2 := clog.NewContext(context.Background())
	resp2, err := svc.RunTick(ctx2, TickOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run Tick 2 failed: %v", err)
	}
	if resp2.SessionsProcessed != 1 || resp2.SessionsSkipped != 0 {
		t.Fatalf("dry-run Tick 2 expected processed on complete PGCR, got %+v", resp2)
	}
	if got, ok := findIntAttr(clog.BagFromContext(ctx2).Attrs(), "aggregatesRefreshed"); !ok || got != 1 {
		t.Fatalf("dry-run Tick 2 expected aggregatesRefreshed=1, got %d (found=%v)", got, ok)
	}
	if store.writes.Load() != 0 || aggSvc.writes.Load() != 0 || snapSvc.writes.Load() != 0 {
		t.Fatalf("dry-run Tick 2 must perform zero writes, got store=%d agg=%d snap=%d", store.writes.Load(), aggSvc.writes.Load(), snapSvc.writes.Load())
	}
}
func TestRunTick_FireteamSharedActivityDeduplicatesPGCRAndStampsParticipantMetadata(t *testing.T) {
	now := time.Date(2026, 6, 1, 18, 0, 0, 0, time.UTC)
	matchTime := now.Add(-5 * time.Minute)
	soloTime := now.Add(-10 * time.Minute)

	store := newMemorySessionStore()
	store.docs["ses-1"] = &api.Session{
		ID:          "ses-1",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   now.Add(-30 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-2"] = &api.Session{
		ID:          "ses-2",
		UserID:      "user-2",
		CharacterID: "char-2",
		StartedAt:   now.Add(-30 * time.Minute),
		Status:      new(api.SessionPending),
	}
	store.docs["ses-3"] = &api.Session{
		ID:          "ses-3",
		UserID:      "user-3",
		CharacterID: "char-3",
		StartedAt:   now.Add(-30 * time.Minute),
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		users: map[string]*domain.User{
			"user-1": {
				ID:                  "user-1",
				DisplayName:         "Weegee",
				PrimaryMembershipID: "10001",
				Memberships:         []domain.Membership{{ID: "10001", Type: 3}},
				Characters: []domain.Character{
					{ID: "char-1", Class: "Hunter", EmblemURL: "https://www.bungie.net/emblem-1.jpg"},
				},
			},
			"user-2": {
				ID:                  "user-2",
				DisplayName:         "Maverick",
				PrimaryMembershipID: "10002",
				Memberships:         []domain.Membership{{ID: "10002", Type: 3}},
				Characters: []domain.Character{
					{ID: "char-2", Class: "Titan", EmblemURL: "https://www.bungie.net/emblem-2.jpg"},
				},
			},
			"user-3": {
				ID:                  "user-3",
				DisplayName:         "Nova",
				PrimaryMembershipID: "10003",
				Memberships:         []domain.Membership{{ID: "10003", Type: 2}},
				Characters: []domain.Character{
					{ID: "char-3", Class: "Warlock", EmblemURL: "https://www.bungie.net/emblem-3.jpg"},
				},
			},
		},
	}

	sharedActivity := api.ActivityHistory{
		InstanceID: "act-shared",
		Activity:   "Trials of Osiris",
		Mode:       new("Trials of Osiris"),
		Period:     matchTime,
	}
	soloActivity := api.ActivityHistory{
		InstanceID: "act-solo-1",
		Activity:   "Control",
		Mode:       new("Control"),
		Period:     soloTime,
	}

	makePerf := func(kills float64) api.InstancePerformance {
		return api.InstancePerformance{
			PlayerStats: api.PlayerStats{
				Standing:   statVal(0),
				Kills:      statVal(kills),
				Deaths:     statVal(4),
				Team:       statVal(17),
				FireTeamID: statVal(424242),
			},
			Weapons: map[string]api.WeaponInstanceMetrics{
				"1001": weaponMetrics(1001, kills, "Rose", "/img/rose.png"),
			},
		}
	}

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {sharedActivity, soloActivity},
			"char-2": {sharedActivity},
			"char-3": {sharedActivity},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-shared": {
				"char-1": makePerf(12),
				"char-2": makePerf(9),
				"char-3": makePerf(7),
			},
			"act-solo-1": {
				"char-1": makePerf(15),
			},
		},
	}
	aggSvc := newFakeSessionAggregateService()
	snapSvc := &fakeSessionSnapshotService{}

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	ctx := clog.NewContext(context.Background())
	resp, err := svc.RunTick(ctx, TickOptions{SkipSave: true})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}

	if resp.SessionsProcessed != 3 || resp.ErrorsTotal != 0 {
		t.Fatalf("expected 3 sessions processed with 0 errors, got %+v", resp)
	}
	if d2Svc.perfCallsByAct["act-shared"] != 1 {
		t.Fatalf("expected act-shared PGCR to be fetched once across 3 fireteam sessions, got %d", d2Svc.perfCallsByAct["act-shared"])
	}
	if d2Svc.perfCallsByAct["act-solo-1"] != 1 || d2Svc.perfCalls.Load() != 2 {
		t.Fatalf("expected 1 fetch for act-solo-1 and 2 total PGCR fetches, got solo=%d total=%d", d2Svc.perfCallsByAct["act-solo-1"], d2Svc.perfCalls.Load())
	}
	for _, wantChar := range []string{"char-1", "char-2", "char-3"} {
		if !slices.Contains(d2Svc.perfCharIDsByAct["act-shared"], wantChar) {
			t.Fatalf("expected GetPerformances for act-shared to request %s, got %v", wantChar, d2Svc.perfCharIDsByAct["act-shared"])
		}
	}
	if uSvc.userCalls.Load() != 3 || uSvc.membershipCalls.Load() != 0 {
		t.Fatalf("expected 3 GetUser calls (1 per user) and 0 GetPrimaryMembership calls, got userCalls=%d membershipCalls=%d",
			uSvc.userCalls.Load(), uSvc.membershipCalls.Load())
	}

	if hits, ok := findIntAttr(clog.BagFromContext(ctx).Attrs(), "pgcrCacheHits"); !ok || hits != 2 {
		t.Fatalf("expected pgcrCacheHits=2 in canonical log, got %d (found=%v)", hits, ok)
	}

	sharedAgg, ok := aggSvc.byActivity["act-shared"]
	if !ok {
		t.Fatal("expected aggregate to be written for act-shared")
	}
	if len(sharedAgg.SnapshotLinks) != 3 {
		t.Fatalf("expected 3 SnapshotLinks on shared aggregate, got %d", len(sharedAgg.SnapshotLinks))
	}

	type wantMeta struct {
		sessionID   string
		userID      string
		displayName string
		class       string
		emblemURL   string
	}
	expected := map[string]wantMeta{
		"char-1": {sessionID: "ses-1", userID: "user-1", displayName: "Weegee", class: "Hunter", emblemURL: "https://www.bungie.net/emblem-1.jpg"},
		"char-2": {sessionID: "ses-2", userID: "user-2", displayName: "Maverick", class: "Titan", emblemURL: "https://www.bungie.net/emblem-2.jpg"},
		"char-3": {sessionID: "ses-3", userID: "user-3", displayName: "Nova", class: "Warlock", emblemURL: "https://www.bungie.net/emblem-3.jpg"},
	}

	for charID, want := range expected {
		link, exists := sharedAgg.SnapshotLinks[charID]
		if !exists {
			t.Fatalf("missing SnapshotLink for %s", charID)
		}
		if link.SessionID == nil || *link.SessionID != want.sessionID {
			t.Errorf("%s: expected SessionID=%q, got %v", charID, want.sessionID, link.SessionID)
		}
		if link.UserID == nil || *link.UserID != want.userID {
			t.Errorf("%s: expected UserID=%q, got %v", charID, want.userID, link.UserID)
		}
		if link.DisplayName == nil || *link.DisplayName != want.displayName {
			t.Errorf("%s: expected DisplayName=%q, got %v", charID, want.displayName, link.DisplayName)
		}
		if link.CharacterClass == nil || *link.CharacterClass != want.class {
			t.Errorf("%s: expected CharacterClass=%q, got %v", charID, want.class, link.CharacterClass)
		}
		if link.EmblemURL == nil || *link.EmblemURL != want.emblemURL {
			t.Errorf("%s: expected EmblemURL=%q, got %v", charID, want.emblemURL, link.EmblemURL)
		}
	}
}

func TestRunTick_ParticipantMetadataOmitsEmptyFieldsAndReusesUserReadWithinTick(t *testing.T) {
	now := time.Date(2026, 6, 1, 19, 0, 0, 0, time.UTC)
	completedAt := now.Add(-5 * time.Minute)

	store := newMemorySessionStore()
	store.docs["ses-a"] = &api.Session{
		ID:          "ses-a",
		UserID:      "user-swap",
		CharacterID: "char-hunter",
		StartedAt:   now.Add(-30 * time.Minute),
		CompletedAt: &completedAt,
		Status:      new(api.SessionComplete),
	}
	store.docs["ses-b"] = &api.Session{
		ID:          "ses-b",
		UserID:      "user-swap",
		CharacterID: "char-unlisted",
		StartedAt:   now.Add(-15 * time.Minute),
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		users: map[string]*domain.User{
			"user-swap": {
				ID:                  "user-swap",
				DisplayName:         "Switcher",
				PrimaryMembershipID: "20001",
				Memberships:         []domain.Membership{{ID: "20001", Type: 3}},
				Characters: []domain.Character{
					{ID: "char-hunter", Class: "Hunter", EmblemURL: "https://www.bungie.net/hunter.jpg"},
				},
			},
		},
	}

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-hunter": {
				{InstanceID: "act-a", Activity: "Control", Mode: new("Control"), Period: now.Add(-10 * time.Minute)},
			},
			"char-unlisted": {
				{InstanceID: "act-b", Activity: "Control", Mode: new("Control"), Period: now.Add(-2 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-a": {
				"char-hunter": {
					PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(10), Deaths: statVal(5)},
					Weapons:     map[string]api.WeaponInstanceMetrics{"1001": weaponMetrics(1001, 10, "Rose", "/img/rose.png")},
				},
			},
			"act-b": {
				"char-unlisted": {
					PlayerStats: api.PlayerStats{Standing: statVal(1), Kills: statVal(8), Deaths: statVal(8)},
					Weapons:     map[string]api.WeaponInstanceMetrics{"1001": weaponMetrics(1001, 8, "Rose", "/img/rose.png")},
				},
			},
		},
	}

	aggSvc := newFakeSessionAggregateService()
	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: &fakeSessionSnapshotService{},
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	if _, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true}); err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}

	if uSvc.userCalls.Load() != 1 {
		t.Fatalf("expected GetUser to be memoized to 1 call for same user across 2 sessions in one tick, got %d", uSvc.userCalls.Load())
	}

	linkA := aggSvc.byActivity["act-a"].SnapshotLinks["char-hunter"]
	if linkA.UserID == nil || *linkA.UserID != "user-swap" ||
		linkA.DisplayName == nil || *linkA.DisplayName != "Switcher" ||
		linkA.CharacterClass == nil || *linkA.CharacterClass != "Hunter" ||
		linkA.EmblemURL == nil || *linkA.EmblemURL != "https://www.bungie.net/hunter.jpg" {
		t.Fatalf("unexpected stamped metadata for char-hunter: %+v", linkA)
	}

	linkB := aggSvc.byActivity["act-b"].SnapshotLinks["char-unlisted"]
	if linkB.UserID == nil || *linkB.UserID != "user-swap" || linkB.DisplayName == nil || *linkB.DisplayName != "Switcher" {
		t.Fatalf("expected userId and displayName stamped for char-unlisted, got %+v", linkB)
	}
	if linkB.CharacterClass != nil || linkB.EmblemURL != nil {
		t.Fatalf("expected nil CharacterClass and EmblemURL when character missing from user doc, got class=%v emblem=%v", linkB.CharacterClass, linkB.EmblemURL)
	}
}

func TestRunTick_PGCRCacheScopedPerTick(t *testing.T) {
	now := time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC)

	store := newMemorySessionStore()
	store.docs["ses-retry"] = &api.Session{
		ID:          "ses-retry",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   now.Add(-20 * time.Minute),
		Status:      new(api.SessionPending),
	}

	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			DisplayName:         "Weegee",
			PrimaryMembershipID: "10001",
			Memberships:         []domain.Membership{{ID: "10001", Type: 3}},
			Characters: []domain.Character{
				{ID: "char-1", Class: "Hunter", EmblemURL: "https://www.bungie.net/emblem-1.jpg"},
			},
		},
	}

	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]api.ActivityHistory{
			"char-1": {
				{InstanceID: "act-retry", Activity: "Control", Mode: new("Control"), Period: now.Add(-5 * time.Minute)},
			},
		},
		perfsByAct: map[string]map[string]api.InstancePerformance{
			"act-retry": {
				"char-1": {PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(11), Deaths: statVal(5)}},
			},
		},
	}

	aggSvc := newFakeSessionAggregateService()
	aggSvc.nowFn = func() time.Time { return now }
	snapSvc := &fakeSessionSnapshotService{
		findBestFitFn: func(_, characterID string, _ time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
			if len(weapons) == 0 {
				return nil, domain.SnapshotLink{
					CharacterID:      characterID,
					ConfidenceLevel:  domain.ConfidenceNoMatch,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        now,
				}, nil
			}
			snapID := "snap-1"
			return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
				CharacterID:      characterID,
				SnapshotID:       snapID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			}, nil
		},
	}

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
		snapshotService: snapSvc,
		manifestService: &fakeSessionManifestService{},
		nowFn:           func() time.Time { return now },
	}

	if _, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true}); err != nil {
		t.Fatalf("Tick 1 failed: %v", err)
	}
	if d2Svc.perfCalls.Load() != 1 {
		t.Fatalf("expected 1 PGCR call on Tick 1, got %d", d2Svc.perfCalls.Load())
	}

	// Simulate Bungie populating extended weapon stats before Tick 2.
	d2Svc.perfsByAct["act-retry"]["char-1"] = api.InstancePerformance{
		PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(11), Deaths: statVal(5)},
		Weapons:     map[string]api.WeaponInstanceMetrics{"1001": weaponMetrics(1001, 11, "Rose", "/img/rose.png")},
	}
	now = now.Add(5 * time.Minute)

	if _, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true}); err != nil {
		t.Fatalf("Tick 2 failed: %v", err)
	}
	if d2Svc.perfCalls.Load() != 2 {
		t.Fatalf("expected Tick 2 to fetch fresh PGCR (not reuse Tick 1 cache), got %d calls", d2Svc.perfCalls.Load())
	}
	refreshedLink := aggSvc.byActivity["act-retry"].SnapshotLinks["char-1"]
	if refreshedLink.SnapshotID == nil || *refreshedLink.SnapshotID != "snap-1" {
		t.Fatalf("expected refreshed SnapshotID=snap-1, got %+v", refreshedLink)
	}
	if refreshedLink.UserID == nil || *refreshedLink.UserID != "user-1" ||
		refreshedLink.DisplayName == nil || *refreshedLink.DisplayName != "Weegee" ||
		refreshedLink.CharacterClass == nil || *refreshedLink.CharacterClass != "Hunter" ||
		refreshedLink.EmblemURL == nil || *refreshedLink.EmblemURL != "https://www.bungie.net/emblem-1.jpg" {
		t.Fatalf("expected refreshed link to retain stamped participant metadata, got %+v", refreshedLink)
	}
}

func TestRunTick_CandidateCharacterIDsExcludesExpiredAndGetUserGuardsAndAliases(t *testing.T) {
	now := time.Date(2026, 6, 1, 21, 0, 0, 0, time.UTC)
	staleLastSeen := now.Add(-CutOffDuration - 10*time.Minute)
	completedAt := now.Add(-5 * time.Minute)

	t.Run("excludes stale and inactive candidates from GetPerformances filter", func(t *testing.T) {
		store := newMemorySessionStore()
		store.docs["ses-active"] = &api.Session{
			ID:          "ses-active",
			UserID:      "user-1",
			CharacterID: "char-active",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      new(api.SessionPending),
		}
		store.docs["ses-completed-recent"] = &api.Session{
			ID:          "ses-completed-recent",
			UserID:      "user-2",
			CharacterID: "char-completed",
			StartedAt:   now.Add(-25 * time.Minute),
			CompletedAt: &completedAt,
			Status:      new(api.SessionComplete),
		}
		store.docs["ses-stale"] = &api.Session{
			ID:                "ses-stale",
			UserID:            "user-3",
			CharacterID:       "char-stale",
			StartedAt:         now.Add(-3 * time.Hour),
			LastSeenTimestamp: &staleLastSeen,
			Status:            new(api.SessionPending),
		}
		store.docs["ses-inactive"] = &api.Session{
			ID:          "ses-inactive",
			UserID:      "user-4",
			CharacterID: "char-inactive",
			StartedAt:   now.Add(-CutOffDuration - 5*time.Minute),
			Status:      new(api.SessionPending),
		}

		uSvc := &fakeSessionUserService{
			users: map[string]*domain.User{
				"user-1": {ID: "user-1", DisplayName: "One", PrimaryMembershipID: "1001", Memberships: []domain.Membership{{ID: "1001", Type: 3}}},
				"user-2": {ID: "user-2", DisplayName: "Two", PrimaryMembershipID: "1002", Memberships: []domain.Membership{{ID: "1002", Type: 3}}},
			},
		}
		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]api.ActivityHistory{
				"char-active": {
					{InstanceID: "act-1", Activity: "Control", Mode: new("Control"), Period: now.Add(-5 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]api.InstancePerformance{
				"act-1": {
					"char-active": {
						PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(10), Deaths: statVal(5)},
						Weapons:     map[string]api.WeaponInstanceMetrics{"1001": weaponMetrics(1001, 10, "Rose", "/img/rose.png")},
					},
				},
			},
		}

		svc := &service{
			store:            store,
			aggregateService: newFakeSessionAggregateService(),
			userService:      uSvc,
			compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
			snapshotService: &fakeSessionSnapshotService{},
			manifestService: &fakeSessionManifestService{},
			nowFn:           func() time.Time { return now },
		}

		if _, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true}); err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}

		requested := d2Svc.perfCharIDsByAct["act-1"]
		if !slices.Contains(requested, "char-active") || !slices.Contains(requested, "char-completed") {
			t.Fatalf("expected active and recent completed characters in filter, got %v", requested)
		}
		if slices.Contains(requested, "char-stale") || slices.Contains(requested, "char-inactive") {
			t.Fatalf("expected stale and inactive characters excluded from filter, got %v", requested)
		}
	})

	t.Run("getUser short-circuits empty userID and caches canonical u.ID", func(t *testing.T) {
		canonicalUser := &domain.User{
			ID:                  "doc-user-1",
			PrimaryMembershipID: "4611686018400001",
			DisplayName:         "Weegee",
			Memberships:         []domain.Membership{{ID: "4611686018400001", Type: 3}},
		}
		uSvc := &fakeSessionUserService{
			users: map[string]*domain.User{
				"4611686018400001": canonicalUser,
				"doc-user-1":       canonicalUser,
			},
		}
		runner := newTickRunner(&ticker{userService: uSvc, nowFn: func() time.Time { return now }}, TickOptions{})

		if _, err := runner.getUser(context.Background(), ""); !errors.Is(err, user.ErrNotFound) {
			t.Fatalf("expected user.ErrNotFound for empty userID, got %v", err)
		}
		if uSvc.userCalls.Load() != 0 {
			t.Fatalf("expected 0 GetUser calls for empty userID, got %d", uSvc.userCalls.Load())
		}

		first, err := runner.getUser(context.Background(), "4611686018400001")
		if err != nil || first.ID != "doc-user-1" {
			t.Fatalf("unexpected first lookup result: user=%+v err=%v", first, err)
		}
		second, err := runner.getUser(context.Background(), "doc-user-1")
		if err != nil || second.ID != first.ID || second.DisplayName != first.DisplayName {
			t.Fatalf("expected canonical ID cache hit, got user=%+v err=%v", second, err)
		}
		if uSvc.userCalls.Load() != 1 {
			t.Fatalf("expected 1 GetUser call across lookup alias + canonical ID, got %d", uSvc.userCalls.Load())
		}
	})
}

func TestRunTick_ConcurrentCandidateProcessingBoundedWallClockAndRaceSafety(t *testing.T) {
	now := time.Date(2026, 6, 2, 18, 0, 0, 0, time.UTC)
	callLatency := 25 * time.Millisecond

	recordPeak := func(cur, peak *atomic.Int32) func() {
		n := cur.Add(1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		return func() { cur.Add(-1) }
	}

	t.Run("processes 24 candidate sessions concurrently within default cap and preserves invariants", func(t *testing.T) {
		store := newMemorySessionStore()
		aggSvc := newFakeSessionAggregateService()
		aggSvc.nowFn = func() time.Time { return now }

		aggSvc.seed(api.Aggregate{
			ID:              "agg-seed-comp",
			ActivityID:      "act-seed-comp",
			ActivityDetails: api.ActivityHistory{InstanceID: "act-seed-comp", Activity: "Control", Mode: new("Control"), Period: now.Add(-15 * time.Minute)},
			CharacterIds:    []string{"char-comp-grace"},
			SessionIds:      []string{"ses-comp-grace"},
			Performance: map[string]api.InstancePerformance{
				"char-comp-grace": {PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(12), Deaths: statVal(6)}},
			},
		})
		aggSvc.seed(api.Aggregate{
			ID:              "agg-seed-stale",
			ActivityID:      "act-seed-stale",
			ActivityDetails: api.ActivityHistory{InstanceID: "act-seed-stale", Activity: "Control", Mode: new("Control"), Period: now.Add(-2 * time.Hour)},
			CharacterIds:    []string{"char-stale"},
			SessionIds:      []string{"ses-stale-comp"},
			Performance: map[string]api.InstancePerformance{
				"char-stale": {PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(9), Deaths: statVal(7)}},
			},
		})

		users := make(map[string]*domain.User)
		activitiesByChr := make(map[string][]api.ActivityHistory)
		perfsByAct := make(map[string]map[string]api.InstancePerformance)

		addUser := func(uid, pmID, charID string) {
			if existing, ok := users[uid]; ok {
				existing.CharacterIDs = append(existing.CharacterIDs, charID)
				existing.Characters = append(existing.Characters, domain.Character{ID: charID, Class: "Hunter"})
				return
			}
			users[uid] = &domain.User{
				ID:                  uid,
				DisplayName:         "Player-" + uid,
				PrimaryMembershipID: pmID,
				Memberships:         []domain.Membership{{ID: pmID, Type: 3}},
				CharacterIDs:        []string{charID},
				Characters:          []domain.Character{{ID: charID, Class: "Hunter"}},
			}
		}

		completePerf := func(kills float64) api.InstancePerformance {
			return api.InstancePerformance{
				PlayerStats: api.PlayerStats{Standing: statVal(0), Kills: statVal(kills), Assists: statVal(4), Deaths: statVal(5)},
				Weapons:     map[string]api.WeaponInstanceMetrics{"1001": weaponMetrics(1001, kills, "Rose", "/img/rose.png")},
			}
		}

		for i := 1; i <= 14; i++ {
			sid := fmt.Sprintf("ses-solo-%02d", i)
			uid := fmt.Sprintf("user-solo-%02d", i)
			cid := fmt.Sprintf("char-solo-%02d", i)
			aid := fmt.Sprintf("act-solo-%02d", i)
			pmID := strconv.Itoa(7000 + i)

			store.docs[sid] = &api.Session{
				ID:          sid,
				UserID:      uid,
				CharacterID: cid,
				StartedAt:   now.Add(-30 * time.Minute),
				Status:      new(api.SessionPending),
			}
			addUser(uid, pmID, cid)
			activitiesByChr[cid] = []api.ActivityHistory{
				{InstanceID: aid, Activity: "Control", Mode: new("Control"), Period: now.Add(-5 * time.Minute)},
			}
			perfsByAct[aid] = map[string]api.InstancePerformance{cid: completePerf(float64(10 + i))}
		}

		perfsByAct["act-fireteam"] = make(map[string]api.InstancePerformance, 3)
		for i := 1; i <= 3; i++ {
			sid := fmt.Sprintf("ses-ft-%d", i)
			uid := fmt.Sprintf("user-ft-%d", i)
			cid := fmt.Sprintf("char-ft-%d", i)
			pmID := strconv.Itoa(8000 + i)

			store.docs[sid] = &api.Session{
				ID:          sid,
				UserID:      uid,
				CharacterID: cid,
				StartedAt:   now.Add(-25 * time.Minute),
				Status:      new(api.SessionPending),
			}
			addUser(uid, pmID, cid)
			activitiesByChr[cid] = []api.ActivityHistory{
				{InstanceID: "act-fireteam", Activity: "Trials", Mode: new("TrialsOfOsiris"), Period: now.Add(-4 * time.Minute)},
			}
			perfsByAct["act-fireteam"][cid] = completePerf(float64(8 + i))
		}

		for i := 1; i <= 2; i++ {
			sid := fmt.Sprintf("ses-multi-%d", i)
			cid := fmt.Sprintf("char-multi-%d", i)
			aid := fmt.Sprintf("act-multi-%d", i)

			store.docs[sid] = &api.Session{
				ID:          sid,
				UserID:      "user-shared",
				CharacterID: cid,
				StartedAt:   now.Add(-20 * time.Minute),
				Status:      new(api.SessionPending),
			}
			addUser("user-shared", "9001", cid)
			activitiesByChr[cid] = []api.ActivityHistory{
				{InstanceID: aid, Activity: "Rumble", Mode: new("Rumble"), Period: now.Add(-3 * time.Minute)},
			}
			perfsByAct[aid] = map[string]api.InstancePerformance{cid: completePerf(float64(15 + i))}
		}

		store.docs["ses-warn"] = &api.Session{
			ID:          "ses-warn",
			UserID:      "user-warn",
			CharacterID: "char-warn",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      new(api.SessionPending),
		}
		addUser("user-warn", "9101", "char-warn")
		activitiesByChr["char-warn"] = []api.ActivityHistory{
			{InstanceID: "act-warn", Activity: "Control", Mode: new("Control"), Period: now.Add(-2 * time.Minute)},
		}
		perfsByAct["act-warn"] = map[string]api.InstancePerformance{}

		store.docs["ses-err"] = &api.Session{
			ID:          "ses-err",
			UserID:      "user-err",
			CharacterID: "char-err",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      new(api.SessionPending),
		}
		addUser("user-err", "9201", "char-err")

		completedAt := now.Add(-3 * time.Minute)
		store.docs["ses-comp-grace"] = &api.Session{
			ID:           "ses-comp-grace",
			UserID:       "user-comp-grace",
			CharacterID:  "char-comp-grace",
			StartedAt:    now.Add(-40 * time.Minute),
			CompletedAt:  &completedAt,
			Status:       new(api.SessionComplete),
			AggregateIDs: []string{"agg-seed-comp"},
			CompTracking: &api.CompTracking{
				Enabled: true,
				Start:   &api.CompRankSnapshot{Points: 5000},
			},
		}
		addUser("user-comp-grace", "9301", "char-comp-grace")

		staleSeen := now.Add(-CutOffDuration - 10*time.Minute)
		store.docs["ses-stale-comp"] = &api.Session{
			ID:                "ses-stale-comp",
			UserID:            "user-stale",
			CharacterID:       "char-stale",
			StartedAt:         now.Add(-3 * time.Hour),
			LastSeenTimestamp: &staleSeen,
			Status:            new(api.SessionPending),
			AggregateIDs:      []string{"agg-seed-stale"},
			CompTracking: &api.CompTracking{
				Enabled: true,
				Start:   &api.CompRankSnapshot{Points: 4200},
			},
		}
		addUser("user-stale", "9401", "char-stale")

		store.docs["ses-inactive"] = &api.Session{
			ID:          "ses-inactive",
			UserID:      "user-inactive",
			CharacterID: "char-inactive",
			StartedAt:   now.Add(-CutOffDuration - 5*time.Minute),
			Status:      new(api.SessionPending),
		}
		addUser("user-inactive", "9501", "char-inactive")

		var inFlight, peakInFlight atomic.Int32

		uSvc := &fakeSessionUserService{
			users: users,
			getPrimaryMembershipFn: func(_ context.Context, userID string) (int64, int64, error) {
				u, ok := users[userID]
				if !ok {
					return 0, 0, user.ErrNotFound
				}
				return u.PrimaryMembership()
			},
		}

		snapSvc := &fakeSessionSnapshotService{
			checkInCtxFn: func(_ context.Context, _, _, characterID string, _ snapshot.SessionCheckInOptions) (snapshot.SessionCheckInResult, error) {
				done := recordPeak(&inFlight, &peakInFlight)
				defer done()
				time.Sleep(callLatency)
				return snapshot.SessionCheckInResult{
					SnapshotID:      "snap-" + characterID,
					SnapshotHash:    "hash-" + characterID,
					HistoryRecorded: true,
					RecordedAt:      now,
				}, nil
			},
		}

		d2Svc := &fakeSessionD2Service{
			getActivityFn: func(_ context.Context, _ string, _ int64, characterID string) ([]api.ActivityHistory, error) {
				done := recordPeak(&inFlight, &peakInFlight)
				defer done()
				time.Sleep(callLatency)
				if characterID == "char-err" {
					return nil, errors.New("bungie 503 activity history")
				}
				return activitiesByChr[characterID], nil
			},
			getPerformancesFn: func(_ context.Context, activityID string, characterIDs []string) (map[string]api.InstancePerformance, error) {
				done := recordPeak(&inFlight, &peakInFlight)
				defer done()
				time.Sleep(callLatency)
				all := perfsByAct[activityID]
				filtered := make(map[string]api.InstancePerformance, len(characterIDs))
				for _, cid := range characterIDs {
					if perf, ok := all[cid]; ok {
						filtered[cid] = perf
					}
				}
				return filtered, nil
			},
			getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*api.CompRankSnapshot, error) {
				return &api.CompRankSnapshot{Points: 5150}, nil
			},
		}

		svc := &service{
			store:            store,
			aggregateService: aggSvc,
			userService:      uSvc,
			compRanks:        d2Svc,
			activityHistory:  d2Svc,
			performances:     d2Svc,
			snapshotService:  snapSvc,
			manifestService:  &fakeSessionManifestService{},
			nowFn:            func() time.Time { return now },
		}

		ctx := clog.NewContext(context.Background())
		start := time.Now()
		resp, err := svc.RunTick(ctx, TickOptions{})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}

		// Sequential minimum across 21 check-ins + 22 activity calls + 18 PGCR calls at 25ms each is >1.5s.
		if elapsed >= 950*time.Millisecond {
			t.Fatalf("expected concurrent RunTick to finish well below sequential floor (<950ms), took %v", elapsed)
		}
		if gotPeak := peakInFlight.Load(); gotPeak < 2 || gotPeak > defaultTickConcurrency {
			t.Fatalf("expected peak concurrent workers in [2, %d], got %d", defaultTickConcurrency, gotPeak)
		}

		if resp.TotalSessions != 24 {
			t.Fatalf("TotalSessions = %d, want 24", resp.TotalSessions)
		}
		if resp.SessionsProcessed != 19 {
			t.Fatalf("SessionsProcessed = %d, want 19", resp.SessionsProcessed)
		}
		if resp.SessionsSkipped != 2 {
			t.Fatalf("SessionsSkipped = %d, want 2", resp.SessionsSkipped)
		}
		if resp.SessionsErrored != 1 || resp.ErrorsTotal != 1 {
			t.Fatalf("SessionsErrored=%d ErrorsTotal=%d, want 1/1", resp.SessionsErrored, resp.ErrorsTotal)
		}
		if resp.SessionsStaleEnded != 1 {
			t.Fatalf("SessionsStaleEnded = %d, want 1", resp.SessionsStaleEnded)
		}
		if resp.SessionsInactiveDeleted != 1 {
			t.Fatalf("SessionsInactiveDeleted = %d, want 1", resp.SessionsInactiveDeleted)
		}
		if resp.LoadoutsSaved != 21 {
			t.Fatalf("LoadoutsSaved = %d, want 21", resp.LoadoutsSaved)
		}
		if resp.ActivitiesFoundTotal != 20 {
			t.Fatalf("ActivitiesFoundTotal = %d, want 20", resp.ActivitiesFoundTotal)
		}
		if resp.AggregatesAddedTotal != 19 {
			t.Fatalf("AggregatesAddedTotal = %d, want 19", resp.AggregatesAddedTotal)
		}
		if resp.CompFinalizedCount != 2 {
			t.Fatalf("CompFinalizedCount = %d, want 2", resp.CompFinalizedCount)
		}

		if got := d2Svc.perfCallsByAct["act-fireteam"]; got != 1 {
			t.Fatalf("expected 1 GetPerformances call for shared fireteam match, got %d", got)
		}
		ftAggs, err := aggSvc.GetByActivityIDs(context.Background(), []string{"act-fireteam"})
		if err != nil || len(ftAggs) != 1 {
			t.Fatalf("expected 1 shared fireteam aggregate, got len=%d err=%v", len(ftAggs), err)
		}
		if len(ftAggs[0].SnapshotLinks) != 3 || len(ftAggs[0].SessionIDs) != 3 {
			t.Fatalf("expected all 3 fireteam members persisted without overwrite, got links=%d sessions=%v", len(ftAggs[0].SnapshotLinks), ftAggs[0].SessionIDs)
		}

		if gotUsers := uSvc.userCalls.Load(); gotUsers != 23 {
			t.Fatalf("expected 23 GetUser calls (21 coalesced across 22 active sessions + 2 comp finalizations), got %d", gotUsers)
		}

		bag := clog.BagFromContext(ctx)
		if bag == nil {
			t.Fatal("expected clog FieldBag on context")
		}
		if !bag.HasWarning() {
			t.Fatal("expected child missing_performance warning to roll up and mark parent bag HasWarning()=true")
		}
		attrs := bag.Attrs()
		assertAllWarningsAreStrings(t, attrs)

		if conc, ok := findIntAttr(attrs, "concurrency"); !ok || conc != defaultTickConcurrency {
			t.Fatalf("expected sessionService.runTick.concurrency=%d, got %d (ok=%v)", defaultTickConcurrency, conc, ok)
		}
		if hits, ok := findIntAttr(attrs, "pgcrCacheHits"); !ok || hits != 2 {
			t.Fatalf("expected pgcrCacheHits=2, got %d (ok=%v)", hits, ok)
		}
		if summaries, ok := findIntAttr(attrs, "summariesUpdated"); !ok || summaries != 19 {
			t.Fatalf("expected summariesUpdated=19, got %d (ok=%v)", summaries, ok)
		}
		if _, ok := findIntAttr(attrs, "wallDurationMs"); !ok {
			t.Fatal("expected wallDurationMs recorded by concurrent LoopRollupWithOptions")
		}
	})

	t.Run("honors custom MaxConcurrency cap", func(t *testing.T) {
		store := newMemorySessionStore()
		users := make(map[string]*domain.User, 10)
		for i := 1; i <= 10; i++ {
			sid := fmt.Sprintf("ses-cap-%02d", i)
			uid := fmt.Sprintf("user-cap-%02d", i)
			cid := fmt.Sprintf("char-cap-%02d", i)
			pmID := strconv.Itoa(6000 + i)
			store.docs[sid] = &api.Session{
				ID:          sid,
				UserID:      uid,
				CharacterID: cid,
				StartedAt:   now.Add(-15 * time.Minute),
				Status:      new(api.SessionPending),
			}
			users[uid] = &domain.User{
				ID:                  uid,
				PrimaryMembershipID: pmID,
				Memberships:         []domain.Membership{{ID: pmID, Type: 3}},
			}
		}

		var inFlight, peakInFlight atomic.Int32
		d2Svc := &fakeSessionD2Service{
			getActivityFn: func(_ context.Context, _ string, _ int64, _ string) ([]api.ActivityHistory, error) {
				done := recordPeak(&inFlight, &peakInFlight)
				defer done()
				time.Sleep(20 * time.Millisecond)
				return nil, nil
			},
		}
		svc := &service{
			store:            store,
			aggregateService: newFakeSessionAggregateService(),
			userService:      &fakeSessionUserService{users: users},
			compRanks:        d2Svc,
			activityHistory:  d2Svc,
			performances:     d2Svc,
			snapshotService:  &fakeSessionSnapshotService{},
			manifestService:  &fakeSessionManifestService{},
			nowFn:            func() time.Time { return now },
		}

		if _, err := svc.RunTick(clog.NewContext(context.Background()), TickOptions{SkipSave: true, MaxConcurrency: 3}); err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}
		if gotPeak := peakInFlight.Load(); gotPeak < 2 || gotPeak > 3 {
			t.Fatalf("expected peak concurrent workers in [2, 3], got %d", gotPeak)
		}
	})
}
