package ticker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	coresession "oneTrick/core/session"
	"oneTrick/utils"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type lastSnapshotRecord struct {
	snapshotID string
	hash       string
	metaHash   string
	recordedAt time.Time
}

type memorySessionStore struct {
	autoCompErr                  error
	createHandoverErr            error
	finalizeWriteErr             error
	beforeCreateHandover         func(sourceSessionID string)
	beforeFinalizeWrite          func(sourceSessionID string)
	mu                           sync.Mutex
	docs                         map[string]*domain.Session
	revisions                    map[string]time.Time
	revSeq                       int64
	updatedAt                    map[string]time.Time
	lastSnapshots                map[string]lastSnapshotRecord
	stagedHandovers              map[string]domain.StagedHandover
	nextHandoverSeq              int
	candidateOrder               []string
	getDocCalls                  atomic.Int32
	writes                       atomic.Int32
	lastSnapshotWriteHasDeadline atomic.Bool
	compEndWriteHasDeadline      atomic.Bool
}

var (
	_ SessionTickStore                  = (*memorySessionStore)(nil)
	_ SessionMaintenanceStore           = (*memorySessionStore)(nil)
	_ coresession.Store                 = (*memorySessionStore)(nil)
	_ coresession.CompFinalizationStore = (*memorySessionStore)(nil)
)

func newMemorySessionStore() *memorySessionStore {
	return &memorySessionStore{
		docs:            make(map[string]*domain.Session),
		revisions:       make(map[string]time.Time),
		updatedAt:       make(map[string]time.Time),
		lastSnapshots:   make(map[string]lastSnapshotRecord),
		stagedHandovers: make(map[string]domain.StagedHandover),
	}
}

func (m *memorySessionStore) revisionLocked(sessionID string) time.Time {
	if m.revisions == nil {
		m.revisions = make(map[string]time.Time)
	}
	if rev, ok := m.revisions[sessionID]; ok && !rev.IsZero() {
		return rev
	}
	return m.bumpRevisionLocked(sessionID)
}

func (m *memorySessionStore) bumpRevisionLocked(sessionID string) time.Time {
	if m.revisions == nil {
		m.revisions = make(map[string]time.Time)
	}
	m.revSeq++
	rev := time.Unix(1_700_000_000, m.revSeq).UTC()
	m.revisions[sessionID] = rev
	return rev
}

func cloneSession(s *domain.Session) domain.Session {
	cp := *s
	if s.AggregateIDs != nil {
		cp.AggregateIDs = append([]string(nil), s.AggregateIDs...)
	}
	if s.CompTracking != nil {
		ctCopy := *s.CompTracking
		ctCopy.Start = s.CompTracking.Start.Clone()
		ctCopy.End = s.CompTracking.End.Clone()
		if s.CompTracking.PointDelta != nil {
			ctCopy.PointDelta = new(*s.CompTracking.PointDelta)
		}
		cp.CompTracking = &ctCopy
	}
	if s.Summary != nil {
		sumCopy := *s.Summary
		cp.Summary = &sumCopy
	}
	return cp
}

func (m *memorySessionStore) Get(_ context.Context, sessionID string) (domain.Session, error) {
	m.getDocCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	return cloneSession(s), nil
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
	var stagedPtr *domain.StagedHandover
	if staged, hasStaged := m.stagedHandovers[sessionID]; hasStaged {
		stagedPtr = staged.Clone()
	}
	return domain.SessionWithMeta{
		Revision:               m.revisionLocked(sessionID),
		Session:                cloneSession(s),
		UpdatedAt:              upd,
		LastSnapshotID:         rec.snapshotID,
		LastSnapshotHash:       rec.hash,
		LastSnapshotMetaHash:   rec.metaHash,
		LastSnapshotRecordedAt: rec.recordedAt,
		StagedHandover:         stagedPtr,
	}, nil
}

func (m *memorySessionStore) List(_ context.Context, _ coresession.ListFilter) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Session, 0, len(m.docs))
	for _, s := range m.docs {
		out = append(out, cloneSession(s))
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
		isPending := s.Status == domain.SessionStatusPending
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
		var stagedPtr *domain.StagedHandover
		if staged, hasStaged := m.stagedHandovers[id]; hasStaged {
			stagedPtr = staged.Clone()
		}
		out = append(out, domain.SessionWithMeta{
			Revision:               m.revisionLocked(id),
			Session:                cloneSession(s),
			UpdatedAt:              upd,
			LastSnapshotID:         rec.snapshotID,
			LastSnapshotHash:       rec.hash,
			LastSnapshotMetaHash:   rec.metaHash,
			LastSnapshotRecordedAt: rec.recordedAt,
			StagedHandover:         stagedPtr,
		})
	}
	return out, nil
}

func (m *memorySessionStore) UpdateMetadata(_ context.Context, sessionID string, input coresession.UpdateInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if input.Name != "" {
		s.Name = input.Name
	}
	if input.HasDescription {
		s.Description = input.Description
	}
	m.bumpRevisionLocked(sessionID)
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
	s.Status = domain.SessionStatusComplete
	delete(m.stagedHandovers, sessionID)
	m.bumpRevisionLocked(sessionID)
	return nil
}

func (m *memorySessionStore) EndSession(_ context.Context, sessionID string, completedBy domain.AuditField, completedAt time.Time, summary *domain.SessionSummary) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.endSessionLocked(sessionID, time.Time{}, completedBy, completedAt, summary, nil, nil)
}

func (m *memorySessionStore) EndSessionIfUnchanged(
	_ context.Context,
	sessionID string,
	revision time.Time,
	completedBy domain.AuditField,
	completedAt time.Time,
	summary *domain.SessionSummary,
	compEnd *domain.CompRankSnapshot,
	compPointDelta *int,
) error {
	if m.beforeFinalizeWrite != nil {
		m.beforeFinalizeWrite(sessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.finalizeWriteErr != nil {
		return m.finalizeWriteErr
	}
	if revision.IsZero() {
		return domain.ErrSessionRevisionConflict
	}
	return m.endSessionLocked(sessionID, revision, completedBy, completedAt, summary, compEnd, compPointDelta)
}

func (m *memorySessionStore) endSessionLocked(
	sessionID string,
	expectedRevision time.Time,
	completedBy domain.AuditField,
	completedAt time.Time,
	summary *domain.SessionSummary,
	compEnd *domain.CompRankSnapshot,
	compPointDelta *int,
) error {
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if !expectedRevision.IsZero() && !m.revisionLocked(sessionID).Equal(expectedRevision) {
		return domain.ErrSessionRevisionConflict
	}
	m.writes.Add(1)
	s.CompletedBy = &completedBy
	s.Status = domain.SessionStatusComplete
	s.CompletedAt = &completedAt
	if summary != nil {
		s.Summary = new(*summary)
	}
	if compEnd != nil {
		if s.CompTracking == nil {
			s.CompTracking = &domain.CompTracking{Enabled: true}
		}
		s.CompTracking.End = compEnd.Clone()
		if compPointDelta != nil {
			s.CompTracking.PointDelta = new(*compPointDelta)
		}
	}
	m.updatedAt[sessionID] = completedAt
	delete(m.stagedHandovers, sessionID)
	m.bumpRevisionLocked(sessionID)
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
	s.Summary = summary
	m.updatedAt[sessionID] = updatedAt
	m.bumpRevisionLocked(sessionID)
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
		s.CompTracking = &domain.CompTracking{Enabled: true}
	}
	s.CompTracking.End = &end
	s.CompTracking.PointDelta = pointDelta
	m.bumpRevisionLocked(sessionID)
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
	s.LastSeenActivityID = activityID
	s.LastSeenTimestamp = &seenAt
	m.updatedAt[sessionID] = seenAt
	m.bumpRevisionLocked(sessionID)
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
	m.bumpRevisionLocked(sessionID)
	return nil
}

func (m *memorySessionStore) SetLastSnapshot(ctx context.Context, sessionID string, capture domain.SessionCheckInResult) error {
	_, hasDeadline := ctx.Deadline()
	m.lastSnapshotWriteHasDeadline.Store(hasDeadline)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	if _, ok := m.docs[sessionID]; !ok {
		return domain.ErrSessionNotFound
	}
	m.lastSnapshots[sessionID] = lastSnapshotRecord{
		snapshotID: capture.SnapshotID,
		hash:       capture.SnapshotHash,
		metaHash:   capture.SnapshotMetaHash,
		recordedAt: capture.RecordedAt,
	}
	m.bumpRevisionLocked(sessionID)
	return nil
}

func (m *memorySessionStore) SetStagedHandover(_ context.Context, sessionID string, staged *domain.StagedHandover) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setStagedHandoverLocked(sessionID, staged, time.Time{})
}

func (m *memorySessionStore) SetStagedHandoverIfUnchanged(_ context.Context, sessionID string, staged *domain.StagedHandover, revision time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision.IsZero() {
		return domain.ErrSessionRevisionConflict
	}
	return m.setStagedHandoverLocked(sessionID, staged, revision)
}

func (m *memorySessionStore) setStagedHandoverLocked(sessionID string, staged *domain.StagedHandover, expectedRevision time.Time) error {
	if _, ok := m.docs[sessionID]; !ok {
		return domain.ErrSessionNotFound
	}
	if !expectedRevision.IsZero() && !m.revisionLocked(sessionID).Equal(expectedRevision) {
		return domain.ErrSessionRevisionConflict
	}
	m.writes.Add(1)
	if staged == nil {
		delete(m.stagedHandovers, sessionID)
	} else {
		if m.stagedHandovers == nil {
			m.stagedHandovers = make(map[string]domain.StagedHandover)
		}
		m.stagedHandovers[sessionID] = *staged.Clone()
	}
	m.bumpRevisionLocked(sessionID)
	return nil
}

func (m *memorySessionStore) CreateHandoverSession(
	_ context.Context,
	sourceSessionID string,
	sourceRevision time.Time,
	target domain.Session,
	initialSnapshot *domain.SessionCheckInResult,
	sourceStaged domain.StagedHandover,
) (domain.Session, bool, error) {
	if m.beforeCreateHandover != nil {
		m.beforeCreateHandover(sourceSessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createHandoverErr != nil {
		return domain.Session{}, false, m.createHandoverErr
	}
	if sourceRevision.IsZero() {
		return domain.Session{}, false, domain.ErrSessionRevisionConflict
	}
	if _, ok := m.docs[sourceSessionID]; !ok {
		return domain.Session{}, false, domain.ErrSessionNotFound
	}
	if !m.revisionLocked(sourceSessionID).Equal(sourceRevision) {
		return domain.Session{}, false, domain.ErrSessionRevisionConflict
	}

	var existing domain.Session
	for _, cur := range m.docs {
		if cur.ID == sourceSessionID || cur.Key() != target.Key() || !cur.IsPending() {
			continue
		}
		if existing.ID == "" || cur.IsNewerThan(existing) {
			existing = cloneSession(cur)
		}
	}
	if existing.ID != "" {
		return existing, false, nil
	}

	m.writes.Add(1)
	m.nextHandoverSeq++
	created := cloneSession(&target)
	created.ID = cmp.Or(created.ID, fmt.Sprintf("ses-handover-%d", m.nextHandoverSeq))
	created.AggregateIDs = created.NormalizedAggregateIDs()
	m.docs[created.ID] = &created
	m.bumpRevisionLocked(created.ID)
	if initialSnapshot != nil && initialSnapshot.SnapshotID != "" {
		m.lastSnapshots[created.ID] = lastSnapshotRecord{
			snapshotID: initialSnapshot.SnapshotID,
			hash:       initialSnapshot.SnapshotHash,
			metaHash:   initialSnapshot.SnapshotMetaHash,
			recordedAt: initialSnapshot.RecordedAt,
		}
	}

	if m.stagedHandovers == nil {
		m.stagedHandovers = make(map[string]domain.StagedHandover)
	}
	staged := sourceStaged
	staged.TargetSessionID = created.ID
	m.stagedHandovers[sourceSessionID] = staged
	m.bumpRevisionLocked(sourceSessionID)
	return cloneSession(&created), true, nil
}

func (m *memorySessionStore) Delete(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writes.Add(1)
	m.deleteLocked(sessionID)
	return nil
}

func (m *memorySessionStore) DeleteIfUnchanged(_ context.Context, sessionID string, revision time.Time) error {
	if m.beforeFinalizeWrite != nil {
		m.beforeFinalizeWrite(sessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.finalizeWriteErr != nil {
		return m.finalizeWriteErr
	}
	if revision.IsZero() {
		return domain.ErrSessionRevisionConflict
	}
	if _, ok := m.docs[sessionID]; !ok {
		return domain.ErrSessionNotFound
	}
	if !m.revisionLocked(sessionID).Equal(revision) {
		return domain.ErrSessionRevisionConflict
	}
	m.writes.Add(1)
	m.deleteLocked(sessionID)
	return nil
}

func (m *memorySessionStore) deleteLocked(sessionID string) {
	delete(m.docs, sessionID)
	delete(m.revisions, sessionID)
	delete(m.updatedAt, sessionID)
	delete(m.lastSnapshots, sessionID)
	delete(m.stagedHandovers, sessionID)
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
	m.bumpRevisionLocked(sessionID)
	return nil
}

func (m *memorySessionStore) EnableCompTrackingAuto(_ context.Context, sessionID string, start *domain.CompRankSnapshot, matchPeriod, completedSince time.Time, aggregateIDs []string) (domain.Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.docs[sessionID]
	if !ok {
		return domain.Session{}, false, domain.ErrSessionNotFound
	}
	if m.autoCompErr != nil {
		return domain.Session{}, false, m.autoCompErr
	}
	m.writes.Add(1)
	if !s.AllowsCompActivation(matchPeriod, completedSince) {
		return domain.Session{}, false, errors.New("session is not active")
	}
	s.AggregateIDs = utils.UnionNonZero(s.AggregateIDs, aggregateIDs)
	if s.TracksComp() {
		m.bumpRevisionLocked(sessionID)
		return cloneSession(s), false, nil
	}
	s.CompTracking = &domain.CompTracking{Enabled: true, AutoTriggered: true, Start: start}
	if s.IsCompleted() && start != nil {
		s.CompTracking.End = start
		s.CompTracking.PointDelta = new(0)
	}
	m.bumpRevisionLocked(sessionID)
	return cloneSession(s), true, nil
}

func (m *memorySessionStore) ListCompletedInWindow(_ context.Context, since, until time.Time) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Session, 0)
	for _, s := range m.docs {
		if s.Status != domain.SessionStatusComplete {
			continue
		}
		if s.CompletedAt == nil {
			continue
		}
		if s.CompletedAt.Before(since) || s.CompletedAt.After(until) {
			continue
		}
		out = append(out, cloneSession(s))
	}
	return out, nil
}

type fakeSessionUserService struct {
	mu                      sync.Mutex
	u                       *domain.User
	users                   map[string]*domain.User
	getUserErr              error
	findByCharErr           error
	updateCharsErr          error
	getPrimaryMembershipErr error
	getPrimaryMembershipFn  func(ctx context.Context, userID string) (int64, int64, error)
	membershipCalls         atomic.Int32
	userCalls               atomic.Int32
	findByCharCalls         atomic.Int32
	updateCharsCalls        atomic.Int32
}

func (f *fakeSessionUserService) FindByCharacterIDs(_ context.Context, characterIDs []string) ([]domain.User, error) {
	f.findByCharCalls.Add(1)
	if f.findByCharErr != nil {
		return nil, f.findByCharErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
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
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.users != nil {
		if u, ok := f.users[userID]; ok && u != nil {
			cp := *u
			cp.Characters = slices.Clone(u.Characters)
			cp.CharacterIDs = slices.Clone(u.CharacterIDs)
			return cp, nil
		}
		return domain.User{}, domain.ErrUserNotFound
	}
	if f.u == nil {
		return domain.User{}, domain.ErrUserNotFound
	}
	cp := *f.u
	cp.Characters = slices.Clone(f.u.Characters)
	cp.CharacterIDs = slices.Clone(f.u.CharacterIDs)
	return cp, nil
}

func (f *fakeSessionUserService) UpdateCharactersIfUnchanged(
	_ context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []domain.Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	f.updateCharsCalls.Add(1)
	if f.updateCharsErr != nil {
		return false, f.updateCharsErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var target *domain.User
	if f.users != nil {
		target = f.users[userID]
	} else if f.u != nil && (f.u.ID == userID || f.u.ID == "") {
		target = f.u
	}
	if target == nil {
		return false, domain.ErrUserNotFound
	}
	storedAt := target.LastUpdatedCharacters.UTC().Truncate(time.Microsecond)
	expectedAt := expectedUpdatedAt.UTC().Truncate(time.Microsecond)
	if !storedAt.Equal(expectedAt) || (!observedAt.IsZero() && observedAt.UTC().Before(storedAt)) {
		return false, nil
	}
	target.Characters = slices.Clone(characters)
	target.CharacterIDs = slices.Clone(characterIDs)
	target.LastUpdatedCharacters = observedAt.UTC()
	return true, nil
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
		return 0, 0, domain.ErrUserNotFound
	}
	if f.u == nil {
		return 0, 0, domain.ErrUserNotFound
	}
	return f.u.PrimaryMembership()
}

type fakeSessionD2Service struct {
	mu                sync.Mutex
	snapshots         []*domain.CompRankSnapshot
	calls             atomic.Int32
	perfCalls         atomic.Int32
	perfCallsByAct    map[string]int
	perfCharIDsByAct  map[string][]string
	getCompRankFn     func(ctx context.Context, pmID, membershipType int64, characterID string) (*domain.CompRankSnapshot, error)
	getActivityFn     func(ctx context.Context, membershipID string, membershipType int64, characterID string) ([]domain.ActivityInfo, error)
	getPerformancesFn func(ctx context.Context, activityID string, characterIDs []string) (map[string]domain.Performance, error)
	activitiesByChr   map[string][]domain.ActivityInfo
	activityErrByCh   map[string]error
	perfsByAct        map[string]map[string]domain.Performance
	perfErrByAct      map[string]error
}

func (f *fakeSessionD2Service) GetCompetitiveRank(ctx context.Context, pmID int64, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error) {
	idx := int(f.calls.Add(1)) - 1
	var (
		snap *domain.CompRankSnapshot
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
	return *snap, true, nil
}

func (f *fakeSessionD2Service) GetActivityHistory(ctx context.Context, membershipID string, membershipType int64, characterID string, _ domain.ActivityQueryMode, _ int64, _ int64) ([]domain.ActivityInfo, error) {
	var histories []domain.ActivityInfo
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
	return histories, nil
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
		return f.getPerformancesFn(ctx, activityID, characterIDs)
	}
	if err, ok := f.perfErrByAct[activityID]; ok && err != nil {
		return nil, err
	}
	all := f.perfsByAct[activityID]
	if len(characterIDs) == 0 {
		return maps.Clone(all), nil
	}
	filtered := make(map[string]domain.Performance, len(characterIDs))
	for _, cid := range characterIDs {
		if perf, ok := all[cid]; ok {
			filtered[cid] = perf
		}
	}
	return filtered, nil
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
	checkInFn     func(userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error)
	checkInCtxFn  func(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error)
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

func (f *fakeSessionSnapshotService) SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
	f.saveCalls.Add(1)
	if err, ok := f.saveErrByChar[characterID]; ok && err != nil {
		return domain.SessionCheckInResult{}, err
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
	return domain.SessionCheckInResult{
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
	mu         sync.Mutex
	writes     atomic.Int32
	getCalls   atomic.Int32
	byID       map[string]*domain.Aggregate
	byActivity map[string]*domain.Aggregate
	seq        int
}

var (
	_ ActivityLinker             = (*fakeSessionAggregateService)(nil)
	_ coresession.AggregateStore = (*fakeSessionAggregateService)(nil)
)

func newFakeSessionAggregateService() *fakeSessionAggregateService {
	return &fakeSessionAggregateService{
		byID:       make(map[string]*domain.Aggregate),
		byActivity: make(map[string]*domain.Aggregate),
	}
}

func cloneAggregate(agg *domain.Aggregate) domain.Aggregate {
	cp := *agg
	cp.CharacterIDs = slices.Clone(agg.CharacterIDs)
	cp.SessionIDs = slices.Clone(agg.SessionIDs)
	cp.SnapshotIDs = slices.Clone(agg.SnapshotIDs)
	cp.SnapshotLinks = maps.Clone(agg.SnapshotLinks)
	cp.Performance = maps.Clone(agg.Performance)
	return cp
}

func (f *fakeSessionAggregateService) seed(agg domain.Aggregate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := cloneAggregate(&agg)
	f.byID[agg.ID] = &cp
	f.byActivity[agg.ActivityID] = &cp
}

func (f *fakeSessionAggregateService) ListByIDs(_ context.Context, IDs []string) ([]domain.Aggregate, error) {
	f.getCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(IDs))
	for _, id := range IDs {
		if agg, ok := f.byID[id]; ok {
			out = append(out, cloneAggregate(agg))
		}
	}
	return out, nil
}

func (f *fakeSessionAggregateService) ListBySessionID(_ context.Context, sessionID string) ([]domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Aggregate
	for _, agg := range f.byID {
		if slices.Contains(agg.SessionIDs, sessionID) {
			out = append(out, cloneAggregate(agg))
		}
	}
	return out, nil
}

func (f *fakeSessionAggregateService) GetByActivityIDs(_ context.Context, IDs []string) ([]domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(IDs))
	for _, id := range IDs {
		if agg, ok := f.byActivity[id]; ok {
			out = append(out, cloneAggregate(agg))
		}
	}
	return out, nil
}

func (f *fakeSessionAggregateService) UpsertSessionActivity(_ context.Context, characterID string, history domain.ActivityInfo, link domain.SnapshotLink, performance domain.Performance) (domain.Aggregate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes.Add(1)
	if existing, ok := f.byActivity[history.InstanceID]; ok {
		if existing.SnapshotLinks == nil {
			existing.SnapshotLinks = make(map[string]domain.SnapshotLink)
		}
		if existing.Performance == nil {
			existing.Performance = make(map[string]domain.Performance)
		}
		existing.SnapshotLinks[characterID] = link
		existing.Performance[characterID] = performance
		if link.SessionID != "" && !slices.Contains(existing.SessionIDs, link.SessionID) {
			existing.SessionIDs = append(existing.SessionIDs, link.SessionID)
		}
		if link.SnapshotID != "" && !slices.Contains(existing.SnapshotIDs, link.SnapshotID) {
			existing.SnapshotIDs = append(existing.SnapshotIDs, link.SnapshotID)
		}
		if characterID != "" && !slices.Contains(existing.CharacterIDs, characterID) {
			existing.CharacterIDs = append(existing.CharacterIDs, characterID)
		}
		return cloneAggregate(existing), nil
	}

	f.seq++
	id := fmt.Sprintf("agg-%d", f.seq)
	var sessionIDs []string
	if link.SessionID != "" {
		sessionIDs = []string{link.SessionID}
	}
	var snapshotIDs []string
	if link.SnapshotID != "" {
		snapshotIDs = []string{link.SnapshotID}
	}
	createdAt := time.Now()
	agg := &domain.Aggregate{
		ID:              id,
		ActivityID:      history.InstanceID,
		ActivityDetails: history,
		CharacterIDs:    []string{characterID},
		SessionIDs:      sessionIDs,
		SnapshotIDs:     snapshotIDs,
		SnapshotLinks:   map[string]domain.SnapshotLink{characterID: link},
		Performance:     map[string]domain.Performance{characterID: performance},
		CreatedAt:       createdAt,
	}
	f.byID[id] = agg
	f.byActivity[history.InstanceID] = agg
	return cloneAggregate(agg), nil
}

func (f *fakeSessionAggregateService) RemoveSessionLinks(_ context.Context, sessionID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	siblings := make([]string, 0)
	seen := make(map[string]struct{})
	for id, agg := range f.byID {
		if !slices.Contains(agg.SessionIDs, sessionID) {
			continue
		}
		f.writes.Add(1)
		filteredSessions := make([]string, 0, len(agg.SessionIDs))
		for _, sid := range agg.SessionIDs {
			if sid != sessionID {
				filteredSessions = append(filteredSessions, sid)
			}
		}
		agg.SessionIDs = filteredSessions

		for cid, link := range agg.SnapshotLinks {
			if link.SessionID != "" && link.SessionID == sessionID {
				link.SessionID = ""
				agg.SnapshotLinks[cid] = link
			}
		}

		hasSnapshot := len(agg.SnapshotIDs) > 0
		if !hasSnapshot {
			for _, link := range agg.SnapshotLinks {
				if link.SnapshotID != "" {
					hasSnapshot = true
					break
				}
			}
		}
		if len(agg.SessionIDs) == 0 && !hasSnapshot {
			delete(f.byID, id)
			delete(f.byActivity, agg.ActivityID)
			continue
		}
		for _, sid := range agg.SessionIDs {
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
}

func (c *testEmptyCleaner) CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error) {
	now := time.Now()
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
	performances     CarnageReportGateway
	snapshotService  *fakeSessionSnapshotService
	manifestService  coresession.ManifestReader
	liveProfiles     LiveProfileReader
}

func (s *service) Run(ctx context.Context, opts Options) (Result, error) {
	var (
		tickStore   SessionTickStore
		maintenance SessionMaintenanceStore
		coreStore   coresession.Store
		compStore   coresession.CompFinalizationStore
		aggSvc      ActivityLinker
		aggReader   AggregateTickStore
		aggStore    coresession.AggregateStore
		snapSvc     SnapshotTracker
		snapRead    coresession.SnapshotReader
		tickUser    UserReader
		coreUser    coresession.UserReader
		compUser    coresession.CompUserReader
		cleaner     EmptySessionCleaner
	)
	if s.store != nil {
		tickStore = s.store
		maintenance = s.store
		coreStore = s.store
		compStore = s.store
		cleaner = &testEmptyCleaner{store: s.store}
	}
	if s.aggregateService != nil {
		aggSvc = s.aggregateService
		aggReader = s.aggregateService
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
	var summaries SummaryComputer
	if coreStore != nil {
		summaries = coresession.NewService(coreStore, aggStore, snapRead, coreUser, s.manifestService)
	}
	var compFinalizer CompFinalizer
	if compStore != nil && compUser != nil && s.compRanks != nil {
		compFinalizer = coresession.NewCompFinalizationWorkflow(compStore, compUser, s.compRanks)
	}
	t := NewTickWorkflow(tickStore, maintenance, aggReader, aggSvc, tickUser, s.activityHistory, s.performances, snapSvc, summaries, s.compRanks, compFinalizer, cleaner, nil, s.liveProfiles)
	return t.Run(ctx, opts)
}

func statVal(v float64) domain.StatValuePair {
	return domain.StatValuePair{Value: v, Present: true}
}

func weaponMetrics(refID int64, kills float64, fallbackName, fallbackIcon string) domain.WeaponMetrics {
	return domain.WeaponMetrics{
		ReferenceID: refID,
		HasDisplay:  fallbackName != "" || fallbackIcon != "",
		Display:     domain.WeaponDisplay{Name: fallbackName, Icon: fallbackIcon},
		Stats: map[string]domain.UniqueStatValue{
			"uniqueWeaponKills": {Name: "uniqueWeaponKills", Basic: statVal(kills)},
		},
	}
}

func assertWarningCode(t *testing.T, attrs []slog.Attr, code string) {
	t.Helper()
	var output bytes.Buffer
	slog.New(clog.NewJSONHandler(&output, nil)).LogAttrs(t.Context(), slog.LevelWarn, "tick", attrs...)
	if !bytes.Contains(output.Bytes(), []byte(`"code":"`+code+`"`)) {
		t.Errorf("expected warning code %q in tick log: %s", code, &output)
	}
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
func TestRunTickScaffolding(t *testing.T) {
	svc := &service{
		store: newMemorySessionStore(),
	}
	ctx := clog.NewContext(t.Context())

	res, err := svc.Run(ctx, Options{DryRun: true, SkipSave: true})
	if err != nil {
		t.Fatalf("RunTick failed: %v", err)
	}
	if !res.DryRun {
		t.Fatalf("expected DryRun=true in response, got %+v", res)
	}
	if res.DurationMs < 0 {
		t.Fatalf("expected non-negative DurationMs, got %d", res.DurationMs)
	}
}
func TestRunTick_ActiveSessionHappyPathAndSkipSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		startedAt := now.Add(-30 * time.Minute)

		store := newMemorySessionStore()
		store.docs["ses-active"] = &domain.Session{
			ID:          "ses-active",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   startedAt,
			Status:      domain.SessionStatusPending,
		}

		uSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  "user-1",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		}

		aggSvc := newFakeSessionAggregateService()
		aggSvc.seed(domain.Aggregate{
			ID:         "agg-existing",
			ActivityID: "act-already-linked",
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {SessionID: "ses-active"},
			},
		})

		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-priv", Activity: "Private Rumble", Location: "Burnout", IsPrivate: true, HasIsPrivate: true, Period: now.Add(-1 * time.Minute)},
					{InstanceID: "act-new", Activity: "Control", Mode: "Control", Location: "Javelin-4", IsPrivate: false, HasIsPrivate: true, Period: now.Add(-5 * time.Minute)},
					{InstanceID: "act-already-linked", Activity: "Control", Mode: "Control", Period: now.Add(-10 * time.Minute)},
					{InstanceID: "act-too-old", Activity: "Control", Mode: "Control", Period: startedAt.Add(-20 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-new": {
					"char-1": {
						PlayerStats: domain.PlayerStats{
							Standing: statVal(0),
							Kills:    statVal(12),
							Deaths:   statVal(4),
							Assists:  statVal(2),
						},
						Weapons: map[string]domain.WeaponMetrics{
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
		}

		resp, err := svc.Run(clog.NewContext(t.Context()), Options{})
		if err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}
		if resp.TotalSessions != 1 || resp.SessionsProcessed != 1 || resp.LoadoutsSaved != 1 || resp.ActivitiesFoundTotal != 2 || resp.AggregatesAddedTotal != 1 || resp.ErrorsTotal != 0 {
			t.Fatalf("unexpected RunTick response: %+v", resp)
		}

		updated := store.docs["ses-active"]
		if updated.LastSeenActivityID != "act-new" {
			t.Fatalf("expected LastSeenActivityID='act-new', got %v", updated.LastSeenActivityID)
		}
		if updated.LastSeenTimestamp == nil || !updated.LastSeenTimestamp.Equal(now) {
			t.Fatalf("expected LastSeenTimestamp=%v, got %v", now, updated.LastSeenTimestamp)
		}
		if len(updated.AggregateIDs) != 1 {
			t.Fatalf("expected 1 linked aggregate ID, got %v", updated.AggregateIDs)
		}
		if updated.Summary == nil || updated.Summary.TotalMatches != 1 || updated.Summary.Kills != 12 {
			t.Fatalf("expected persisted session summary, got %+v", updated.Summary)
		}

		// Second tick with SkipSave: true and a newer activity should skip snapshot.Save.
		d2Svc.activitiesByChr["char-1"] = append([]domain.ActivityInfo{
			{InstanceID: "act-new-2", Activity: "Control", Mode: "Control", Period: now.Add(-1 * time.Minute)},
		}, d2Svc.activitiesByChr["char-1"]...)
		d2Svc.perfsByAct["act-new-2"] = d2Svc.perfsByAct["act-new"]
		snapSvc.saveCalls.Store(0)

		resp2, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
		if err != nil {
			t.Fatalf("RunTick(SkipSave=true) failed: %v", err)
		}
		if snapSvc.saveCalls.Load() != 0 || resp2.LoadoutsSaved != 0 {
			t.Fatalf("expected 0 loadout saves when SkipSave=true, got calls=%d resp=%d", snapSvc.saveCalls.Load(), resp2.LoadoutsSaved)
		}
		if resp2.SessionsProcessed != 1 || resp2.AggregatesAddedTotal != 1 {
			t.Fatalf("expected activity to still link with SkipSave=true, got %+v", resp2)
		}
	})
}

func TestRunTick_DryRunPerformsZeroWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		staleTime := now.Add(-3 * time.Hour)
		recentComplete := now.Add(-5 * time.Minute)
		oldComplete := now.Add(-1 * time.Hour)

		store := newMemorySessionStore()
		store.docs["ses-active"] = &domain.Session{
			ID:          "ses-active",
			UserID:      "user-1",
			CharacterID: "char-active",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-stale-ended"] = &domain.Session{
			ID:                "ses-stale-ended",
			UserID:            "user-1",
			CharacterID:       "char-stale-1",
			StartedAt:         now.Add(-4 * time.Hour),
			LastSeenTimestamp: &staleTime,
			AggregateIDs:      []string{"agg-old"},
			CompTracking:      &domain.CompTracking{Enabled: true, Start: &domain.CompRankSnapshot{Points: 5000}},
			Status:            domain.SessionStatusPending,
		}
		store.docs["ses-stale-deleted"] = &domain.Session{
			ID:                "ses-stale-deleted",
			UserID:            "user-1",
			CharacterID:       "char-stale-2",
			StartedAt:         now.Add(-4 * time.Hour),
			LastSeenTimestamp: &staleTime,
			Status:            domain.SessionStatusPending,
		}
		store.docs["ses-inactive"] = &domain.Session{
			ID:          "ses-inactive",
			UserID:      "user-1",
			CharacterID: "char-inactive",
			StartedAt:   now.Add(-3 * time.Hour),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-recent-complete"] = &domain.Session{
			ID:           "ses-recent-complete",
			UserID:       "user-1",
			CharacterID:  "char-comp",
			StartedAt:    now.Add(-1 * time.Hour),
			CompletedAt:  &recentComplete,
			AggregateIDs: []string{"agg-comp"},
			CompTracking: &domain.CompTracking{Enabled: true, Start: &domain.CompRankSnapshot{Points: 5200}},
			Status:       domain.SessionStatusComplete,
		}
		store.docs["ses-old-empty-complete"] = &domain.Session{
			ID:          "ses-old-empty-complete",
			UserID:      "user-1",
			CharacterID: "char-old",
			StartedAt:   now.Add(-2 * time.Hour),
			CompletedAt: &oldComplete,
			Status:      domain.SessionStatusComplete,
		}

		uSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  "user-1",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		}
		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-active": {
					{InstanceID: "act-dry-1", Activity: "Control", Period: now.Add(-5 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-dry-1": {
					"char-active": {PlayerStats: domain.PlayerStats{Kills: statVal(10)}},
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
		}

		resp, err := svc.Run(clog.NewContext(t.Context()), Options{DryRun: true})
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
	})
}

func TestRunTick_RecentlyCompletedLateActivityAndInProcessCompFinalize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		completedAt := now.Add(-5 * time.Minute)

		store := newMemorySessionStore()
		store.docs["ses-comp"] = &domain.Session{
			ID:                 "ses-comp",
			UserID:             "user-1",
			CharacterID:        "char-1",
			StartedAt:          now.Add(-45 * time.Minute),
			CompletedAt:        &completedAt,
			LastSeenActivityID: "act-prev",
			Status:             domain.SessionStatusComplete,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 5800},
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
			snapshots: []*domain.CompRankSnapshot{
				{Points: 6050, DivisionName: "Platinum II"},
			},
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-late", Activity: "Competitive", Mode: "Competitive", Period: now.Add(-6 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-late": {
					"char-1": {
						PlayerStats: domain.PlayerStats{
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
		}

		resp, err := svc.Run(clog.NewContext(t.Context()), Options{})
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
		if ses.LastSeenActivityID != "act-prev" {
			t.Fatalf("expected completed session LastSeenActivityID to remain 'act-prev', got %v", ses.LastSeenActivityID)
		}
		if ses.Summary == nil || ses.Summary.TotalMatches != 1 {
			t.Fatalf("expected recomputed summary on completed session, got %+v", ses.Summary)
		}
		if ses.CompTracking == nil || ses.CompTracking.End == nil || ses.CompTracking.End.Points != 6050 {
			t.Fatalf("expected in-process comp finalization end=6050, got %+v", ses.CompTracking)
		}
		if ses.CompTracking.PointDelta == nil || *ses.CompTracking.PointDelta != 250 {
			t.Fatalf("expected PointDelta=250, got %+v", ses.CompTracking.PointDelta)
		}
	})
}

func TestRunTick_StaleAndInactiveLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		staleTime := now.Add(-3 * time.Hour)

		store := newMemorySessionStore()
		store.docs["ses-1-stale-end"] = &domain.Session{
			ID:                "ses-1-stale-end",
			UserID:            "user-1",
			CharacterID:       "char-1",
			StartedAt:         now.Add(-4 * time.Hour),
			LastSeenTimestamp: &staleTime,
			AggregateIDs:      []string{"agg-1"},
			Status:            domain.SessionStatusPending,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 4000},
			},
		}
		store.docs["ses-2-stale-del"] = &domain.Session{
			ID:                "ses-2-stale-del",
			UserID:            "user-1",
			CharacterID:       "char-2",
			StartedAt:         now.Add(-4 * time.Hour),
			LastSeenTimestamp: &staleTime,
			Status:            domain.SessionStatusPending,
		}
		store.docs["ses-3-inactive-del"] = &domain.Session{
			ID:          "ses-3-inactive-del",
			UserID:      "user-1",
			CharacterID: "char-3",
			StartedAt:   now.Add(-3 * time.Hour),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-4-inactive-with-aggs"] = &domain.Session{
			ID:           "ses-4-inactive-with-aggs",
			UserID:       "user-1",
			CharacterID:  "char-3b",
			StartedAt:    now.Add(-3 * time.Hour),
			AggregateIDs: []string{"agg-1"},
			Status:       domain.SessionStatusPending,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 4500},
			},
		}
		store.docs["ses-5-seen-skip"] = &domain.Session{
			ID:                 "ses-5-seen-skip",
			UserID:             "user-1",
			CharacterID:        "char-4",
			StartedAt:          now.Add(-30 * time.Minute),
			LastSeenActivityID: "act-same",
			Status:             domain.SessionStatusPending,
		}

		aggSvc := newFakeSessionAggregateService()
		aggSvc.seed(domain.Aggregate{
			ID:         "agg-1",
			ActivityID: "act-1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-1",
				Mode:       "Competitive",
			},
			Performance: map[string]domain.Performance{
				"char-1": {PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(8), Deaths: statVal(4)}},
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
			snapshots: []*domain.CompRankSnapshot{{Points: 4120}, {Points: 4600}},
			activitiesByChr: map[string][]domain.ActivityInfo{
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
		}

		resp, err := svc.Run(clog.NewContext(t.Context()), Options{})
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
		if ended == nil || ended.Status != domain.SessionStatusComplete {
			t.Fatalf("expected ses-1-stale-end to be completed, got %+v", ended)
		}
		if ended.CompletedBy == nil || ended.CompletedBy.ID != "system" {
			t.Fatalf("expected CompletedBy system, got %+v", ended.CompletedBy)
		}
		if ended.Summary == nil || ended.Summary.TotalMatches != 1 {
			t.Fatalf("expected summary computed on auto-end, got %+v", ended.Summary)
		}
		if ended.CompTracking == nil || ended.CompTracking.End == nil || *ended.CompTracking.PointDelta != 120 {
			t.Fatalf("expected comp finalized on auto-end with delta=120, got %+v", ended.CompTracking)
		}
		endedInactive := store.docs["ses-4-inactive-with-aggs"]
		if endedInactive == nil || endedInactive.Status != domain.SessionStatusComplete {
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
	})
}

func TestRunTick_MissingPerformanceWarningAndPartialFailureResilience(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-1-missing-perf"] = &domain.Session{
			ID:          "ses-1-missing-perf",
			UserID:      "user-ok",
			CharacterID: "char-missing-perf",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-2-bad-user"] = &domain.Session{
			ID:          "ses-2-bad-user",
			UserID:      "user-missing",
			CharacterID: "char-bad-user",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-3-save-fail"] = &domain.Session{
			ID:          "ses-3-save-fail",
			UserID:      "user-ok",
			CharacterID: "char-save-fail",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-4-healthy"] = &domain.Session{
			ID:          "ses-4-healthy",
			UserID:      "user-ok",
			CharacterID: "char-healthy",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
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
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-missing-perf": {
					{InstanceID: "act-no-char", Activity: "Control", Period: now.Add(-5 * time.Minute)},
				},
				"char-healthy": {
					{InstanceID: "act-healthy", Activity: "Control", Mode: "Control", Period: now.Add(-5 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-no-char": {
					"other-character": {PlayerStats: domain.PlayerStats{Kills: statVal(5)}},
				},
				"act-healthy": {
					"char-healthy": {
						PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(9), Deaths: statVal(3)},
						Weapons: map[string]domain.WeaponMetrics{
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
		}

		ctx := clog.NewContext(t.Context())
		resp, err := svc.Run(ctx, Options{})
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
		assertWarningCode(t, bag.Attrs(), "missingPerformance")
	})
}

func TestRunTick_SnapshotHistoryThrottling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-throttle"] = &domain.Session{
			ID:          "ses-throttle",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   t0,
			Status:      domain.SessionStatusPending,
		}

		uSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  "user-1",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		}

		currentHash := "hash-loadout-a"
		currentMetaHash := "meta-a"
		currentSnapID := "snap-a"
		var seenOpts []domain.SessionCheckInOptions

		snapSvc := &fakeSessionSnapshotService{
			checkInFn: func(_, _, _ string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
				seenOpts = append(seenOpts, opts)
				if opts.LastSnapshotID != "" &&
					opts.LastSnapshotHash == currentHash &&
					opts.LastSnapshotMetaHash == currentMetaHash &&
					!opts.LastSnapshotRecordedAt.IsZero() &&
					time.Since(opts.LastSnapshotRecordedAt) < opts.HeartbeatInterval {
					return domain.SessionCheckInResult{
						SnapshotID:       opts.LastSnapshotID,
						SnapshotHash:     currentHash,
						SnapshotMetaHash: currentMetaHash,
						HistoryRecorded:  false,
						RecordedAt:       opts.LastSnapshotRecordedAt,
					}, nil
				}
				return domain.SessionCheckInResult{
					SnapshotID:       currentSnapID,
					SnapshotHash:     currentHash,
					SnapshotMetaHash: currentMetaHash,
					HistoryRecorded:  true,
					RecordedAt:       time.Now(),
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
		}

		// Tick 1 (t=0m): initial session check-in records history and persists last-snapshot metadata.
		ctx1 := clog.NewContext(t.Context())
		resp1, err := svc.Run(ctx1, Options{})
		if err != nil {
			t.Fatalf("Tick 1 failed: %v", err)
		}
		if resp1.LoadoutsSaved != 1 || snapSvc.writes.Load() != 1 || store.writes.Load() != 1 {
			t.Fatalf("Tick 1 expected 1 loadout save & 1 store write, got resp=%+v snapWrites=%d storeWrites=%d", resp1, snapSvc.writes.Load(), store.writes.Load())
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx1).Attrs(), "loadoutsThrottled"); !ok || v != 0 {
			t.Fatalf("Tick 1 expected loadoutsThrottled=0 in wide event, got ok=%v v=%d", ok, v)
		}
		if seenOpts[0].HeartbeatInterval != snapshotHeartbeatPeriod || seenOpts[0].LastSnapshotHash != "" || seenOpts[0].LastSnapshotMetaHash != "" {
			t.Fatalf("Tick 1 unexpected checkIn options: %+v", seenOpts[0])
		}
		if rec := store.lastSnapshots["ses-throttle"]; rec.snapshotID != "snap-a" || rec.hash != "hash-loadout-a" || rec.metaHash != "meta-a" || !rec.recordedAt.Equal(t0) {
			t.Fatalf("Tick 1 expected persisted lastSnapshot metadata, got %+v", rec)
		}

		// Tick 2 (t=10m, unchanged loadout and metadata): skips history, skips session store writes, and logs loadoutsThrottled=1.
		time.Sleep(time.Until(t0.Add(10 * time.Minute)))
		ctx2 := clog.NewContext(t.Context())
		resp2, err := svc.Run(ctx2, Options{})
		if err != nil {
			t.Fatalf("Tick 2 failed: %v", err)
		}
		if resp2.LoadoutsSaved != 0 || snapSvc.writes.Load() != 1 || store.writes.Load() != 1 {
			t.Fatalf("Tick 2 expected throttled skip (0 new writes), got resp=%+v snapWrites=%d storeWrites=%d", resp2, snapSvc.writes.Load(), store.writes.Load())
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx2).Attrs(), "loadoutsThrottled"); !ok || v != 1 {
			t.Fatalf("Tick 2 expected loadoutsThrottled=1 in wide event, got ok=%v v=%d", ok, v)
		}
		if seenOpts[1].LastSnapshotID != "snap-a" || seenOpts[1].LastSnapshotHash != "hash-loadout-a" || seenOpts[1].LastSnapshotMetaHash != "meta-a" || !seenOpts[1].LastSnapshotRecordedAt.Equal(t0) {
			t.Fatalf("Tick 2 expected prior snapshot metadata passed in, got %+v", seenOpts[1])
		}

		// Tick 3 (t=12m, metadata-only change): bypasses heartbeat throttle and persists the new metaHash.
		time.Sleep(time.Until(t0.Add(12 * time.Minute)))
		currentMetaHash = "meta-b"
		ctx3 := clog.NewContext(t.Context())
		resp3, err := svc.Run(ctx3, Options{})
		if err != nil {
			t.Fatalf("Tick 3 failed: %v", err)
		}
		if resp3.LoadoutsSaved != 1 || snapSvc.writes.Load() != 2 || store.writes.Load() != 2 {
			t.Fatalf("Tick 3 expected immediate save on metadata-only change, got resp=%+v snapWrites=%d storeWrites=%d", resp3, snapSvc.writes.Load(), store.writes.Load())
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx3).Attrs(), "loadoutsThrottled"); !ok || v != 0 {
			t.Fatalf("Tick 3 expected loadoutsThrottled=0 on metadata-only change, got ok=%v v=%d", ok, v)
		}
		if rec := store.lastSnapshots["ses-throttle"]; rec.snapshotID != "snap-a" || rec.hash != "hash-loadout-a" || rec.metaHash != "meta-b" || !rec.recordedAt.Equal(time.Now()) {
			t.Fatalf("Tick 3 expected updated metaHash persisted, got %+v", rec)
		}

		// Tick 4 (t=13m, unchanged after metadata update): receives the new metaHash and throttles.
		time.Sleep(time.Until(t0.Add(13 * time.Minute)))
		ctx4 := clog.NewContext(t.Context())
		resp4, err := svc.Run(ctx4, Options{})
		if err != nil {
			t.Fatalf("Tick 4 failed: %v", err)
		}
		if resp4.LoadoutsSaved != 0 || snapSvc.writes.Load() != 2 || store.writes.Load() != 2 {
			t.Fatalf("Tick 4 expected throttled skip after metadata update, got resp=%+v snapWrites=%d storeWrites=%d", resp4, snapSvc.writes.Load(), store.writes.Load())
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx4).Attrs(), "loadoutsThrottled"); !ok || v != 1 {
			t.Fatalf("Tick 4 expected loadoutsThrottled=1 in wide event, got ok=%v v=%d", ok, v)
		}
		if seenOpts[3].LastSnapshotMetaHash != "meta-b" {
			t.Fatalf("Tick 4 expected LastSnapshotMetaHash=meta-b passed in, got %+v", seenOpts[3])
		}

		// Tick 5 (t=15m, loadout hash changes): immediately records new history and updates metadata.
		time.Sleep(time.Until(t0.Add(15 * time.Minute)))
		currentHash = "hash-loadout-b"
		currentMetaHash = "meta-c"
		currentSnapID = "snap-b"
		resp5, err := svc.Run(clog.NewContext(t.Context()), Options{})
		if err != nil {
			t.Fatalf("Tick 5 failed: %v", err)
		}
		if resp5.LoadoutsSaved != 1 || snapSvc.writes.Load() != 3 || store.writes.Load() != 3 {
			t.Fatalf("Tick 5 expected immediate save on hash change, got resp=%+v snapWrites=%d storeWrites=%d", resp5, snapSvc.writes.Load(), store.writes.Load())
		}
		if rec := store.lastSnapshots["ses-throttle"]; rec.snapshotID != "snap-b" || rec.hash != "hash-loadout-b" || rec.metaHash != "meta-c" || !rec.recordedAt.Equal(time.Now()) {
			t.Fatalf("Tick 5 expected updated lastSnapshot metadata, got %+v", rec)
		}

		// Tick 6 (t=44m58s, 29m58s after Tick 5): 28m cushion absorbs cron dispatch jitter so Tick 6 emits heartbeat.
		time.Sleep(time.Until(t0.Add(45*time.Minute - 2*time.Second)))
		ctx6 := clog.NewContext(t.Context())
		resp6, err := svc.Run(ctx6, Options{})
		if err != nil {
			t.Fatalf("Tick 6 failed: %v", err)
		}
		if resp6.LoadoutsSaved != 1 || snapSvc.writes.Load() != 4 || store.writes.Load() != 4 {
			t.Fatalf("Tick 6 expected heartbeat save with cron jitter cushion, got resp=%+v snapWrites=%d storeWrites=%d", resp6, snapSvc.writes.Load(), store.writes.Load())
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx6).Attrs(), "loadoutsThrottled"); !ok || v != 0 {
			t.Fatalf("Tick 6 expected loadoutsThrottled=0 on heartbeat tick, got ok=%v v=%d", ok, v)
		}
		if rec := store.lastSnapshots["ses-throttle"]; rec.metaHash != "meta-c" || !rec.recordedAt.Equal(time.Now()) {
			t.Fatalf("Tick 6 expected updated recordedAt=%v and metaHash=meta-c, got %+v", time.Now(), rec)
		}
	})
}
func TestRunTick_CompletedSessionRefreshesIncompletePGCR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()
		completedAt := t0.Add(-40 * time.Second)

		store := newMemorySessionStore()
		store.docs["ses-completed"] = &domain.Session{
			ID:          "ses-completed",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   t0.Add(-45 * time.Minute),
			CompletedAt: &completedAt,
			Status:      domain.SessionStatusComplete,
		}

		uSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  "user-1",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		}

		d2Svc := &fakeSessionD2Service{
			snapshots: []*domain.CompRankSnapshot{{Points: 5800}},
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-17289048887", Activity: "Competitive", Mode: "Zone Control", Period: t0.Add(-15 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-17289048887": {
					// Tick 1: Bungie PGCR returned entry.Values before entry.Extended (extra/weapons) was ready.
					"char-1": {
						PlayerStats: domain.PlayerStats{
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
						CreatedAt:        time.Now(),
					}, nil
				}
				snapID := "snap-expected"
				return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
					CharacterID:      characterID,
					SnapshotID:       snapID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        time.Now(),
				}, nil
			},
		}

		aggSvc := newFakeSessionAggregateService()

		svc := &service{
			store:            store,
			aggregateService: aggSvc,
			userService:      uSvc,
			compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
			snapshotService: snapSvc,
			manifestService: &fakeSessionManifestService{},
		}

		// Tick 1: persists match immediately with noMatch and logs warning.
		ctx1 := clog.NewContext(t.Context())
		resp1, err := svc.Run(ctx1, Options{})
		if err != nil {
			t.Fatalf("Tick 1 failed: %v", err)
		}
		if resp1.SessionsProcessed != 1 || resp1.AggregatesAddedTotal != 1 || resp1.ErrorsTotal != 0 {
			t.Fatalf("Tick 1 unexpected response: %+v", resp1)
		}
		if !clog.BagFromContext(ctx1).HasWarning() {
			t.Fatal("Tick 1 expected incompletePgcrExtendedStats warning")
		}
		assertWarningCode(t, clog.BagFromContext(ctx1).Attrs(), "incompletePgcrExtendedStats")

		aggAfterTick1 := aggSvc.byActivity["act-17289048887"]
		if aggAfterTick1 == nil {
			t.Fatal("Tick 1 expected aggregate to be created")
		}
		if aggAfterTick1.SnapshotLinks["char-1"].SnapshotID != "" || aggAfterTick1.SnapshotLinks["char-1"].ConfidenceLevel != domain.ConfidenceNoMatch {
			t.Fatalf("Tick 1 expected noMatch without snapshot, got %+v", aggAfterTick1.SnapshotLinks["char-1"])
		}

		// Tick 2 (+5m, within 15m completed grace window): Bungie PGCR extended stats & weapons are now populated.
		time.Sleep(time.Until(t0.Add(5 * time.Minute)))
		extraStats := map[string]domain.UniqueStatValue{
			"precisionKills": {Basic: domain.StatValuePair{Value: 9, Present: true}},
		}
		d2Svc.perfsByAct["act-17289048887"] = map[string]domain.Performance{
			"char-1": {
				PlayerStats: domain.PlayerStats{
					Standing: statVal(0),
					Kills:    statVal(20),
					Deaths:   statVal(8),
					Assists:  statVal(4),
				},
				Extra: extraStats,
				Weapons: map[string]domain.WeaponMetrics{
					"2819552809": weaponMetrics(2819552809, 11, "Energy Pulse", "/img/pulse.png"),
					"1432682459": weaponMetrics(1432682459, 7, "Kinetic Shotgun", "/img/shotty.png"),
				},
			},
		}

		ctx2 := clog.NewContext(t.Context())
		resp2, err := svc.Run(ctx2, Options{})
		if err != nil {
			t.Fatalf("Tick 2 failed: %v", err)
		}
		if resp2.SessionsProcessed != 1 || resp2.AggregatesAddedTotal != 0 || resp2.CompAutoTriggeredCount != 0 || d2Svc.calls.Load() != 1 || resp2.ErrorsTotal != 0 {
			t.Fatalf("Tick 2 unexpected response (expected refresh with 0 newly added aggregates): %+v", resp2)
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx2).Attrs(), "aggregatesRefreshed"); !ok || v != 1 {
			t.Fatalf("Tick 2 expected aggregatesRefreshed=1, got ok=%v v=%d", ok, v)
		}

		aggAfterTick2 := aggSvc.byActivity["act-17289048887"]
		link := aggAfterTick2.SnapshotLinks["char-1"]
		if link.SnapshotID == "" || link.SnapshotID != "snap-expected" || link.ConfidenceLevel != domain.ConfidenceHigh {
			t.Fatalf("Tick 2 expected refreshed High confidence link to snap-expected, got %+v", link)
		}
		if !slices.Contains(aggAfterTick2.SnapshotIDs, "snap-expected") {
			t.Fatalf("Tick 2 expected snapshotIds to contain snap-expected, got %v", aggAfterTick2.SnapshotIDs)
		}
		if len(aggAfterTick2.Performance["char-1"].Weapons) != 2 || aggAfterTick2.Performance["char-1"].Extra == nil {
			t.Fatalf("Tick 2 expected refreshed weapons and extra stats, got %+v", aggAfterTick2.Performance["char-1"])
		}

		ses := store.docs["ses-completed"]
		if len(ses.AggregateIDs) != 1 {
			t.Fatalf("Tick 2 must not duplicate AggregateIDs on refresh, got %v", ses.AggregateIDs)
		}
		if ses.Summary == nil || ses.Summary.TotalMatches != 1 || ses.Summary.Kills != 20 {
			t.Fatalf("Tick 2 expected recomputed summary without double-counting, got %+v", ses.Summary)
		}
		if ses.Summary.TopWeapons == nil || len(ses.Summary.TopWeapons) != 2 {
			t.Fatalf("Tick 2 expected TopWeapons populated after refresh, got %+v", ses.Summary.TopWeapons)
		}

		// Tick 3 (+10m): already refreshed and complete, so it must be skipped with zero PGCR calls or writes.
		time.Sleep(time.Until(t0.Add(10 * time.Minute)))
		d2Svc.perfCalls.Store(0)
		writesBeforeTick3 := aggSvc.writes.Load()

		resp3, err := svc.Run(clog.NewContext(t.Context()), Options{})
		if err != nil {
			t.Fatalf("Tick 3 failed: %v", err)
		}
		if resp3.SessionsSkipped != 1 || resp3.SessionsProcessed != 0 || d2Svc.perfCalls.Load() != 0 || aggSvc.writes.Load() != writesBeforeTick3 {
			t.Fatalf("Tick 3 expected clean skip with 0 PGCR calls/writes, got resp=%+v perfCalls=%d writes=%d->%d", resp3, d2Svc.perfCalls.Load(), writesBeforeTick3, aggSvc.writes.Load())
		}
	})
}

func TestRunTick_ActiveSessionIncompletePGCRRetryAndWindowExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-active"] = &domain.Session{
			ID:          "ses-active",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   t0.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}

		uSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  "user-1",
				PrimaryMembershipID: "12345",
				Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
			},
		}

		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-inc", Activity: "Control", Mode: "Control", Period: t0.Add(-5 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-inc": {
					"char-1": {
						PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(15), Deaths: statVal(5)},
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
						CreatedAt:        time.Now(),
					}, nil
				}
				snapID := "snap-active"
				return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
					CharacterID:      characterID,
					SnapshotID:       snapID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        time.Now(),
				}, nil
			},
		}

		aggSvc := newFakeSessionAggregateService()

		svc := &service{
			store:            store,
			aggregateService: aggSvc,
			userService:      uSvc,
			compRanks:        d2Svc, activityHistory: d2Svc, performances: d2Svc,
			snapshotService: snapSvc,
			manifestService: &fakeSessionManifestService{},
		}

		// Tick 1 (t=0): incomplete PGCR saved, but LastSeenActivityID is NOT advanced yet.
		resp1, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
		if err != nil {
			t.Fatalf("Tick 1 failed: %v", err)
		}
		if resp1.SessionsProcessed != 1 || resp1.AggregatesAddedTotal != 1 {
			t.Fatalf("Tick 1 unexpected response: %+v", resp1)
		}
		if store.docs["ses-active"].LastSeenActivityID != "" {
			t.Fatalf("Tick 1 should hold LastSeenActivityID while PGCR is incomplete, got %v", store.docs["ses-active"].LastSeenActivityID)
		}
		if ts := store.docs["ses-active"].LastSeenTimestamp; ts == nil || !ts.Equal(t0) {
			t.Fatalf("Tick 1 expected LastSeenTimestamp=%v even while holding LastSeenActivityID, got %v", t0, ts)
		}

		// Tick 2 (t=5m): Bungie STILL returns incomplete PGCR -> no redundant aggregate write, LastSeenActivityID still held.
		time.Sleep(time.Until(t0.Add(5 * time.Minute)))
		aggWritesBeforeTick2 := aggSvc.writes.Load()
		resp2, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
		if err != nil {
			t.Fatalf("Tick 2 failed: %v", err)
		}
		if resp2.SessionsSkipped != 1 || resp2.SessionsProcessed != 0 || aggSvc.writes.Load() != aggWritesBeforeTick2 {
			t.Fatalf("Tick 2 expected skip with no aggregate rewrite, got resp=%+v aggWrites=%d->%d", resp2, aggWritesBeforeTick2, aggSvc.writes.Load())
		}
		if store.docs["ses-active"].LastSeenActivityID != "" {
			t.Fatalf("Tick 2 should continue holding LastSeenActivityID while still incomplete, got %v", store.docs["ses-active"].LastSeenActivityID)
		}

		// Tick 3 (t=10m): Bungie returns complete PGCR -> refreshes aggregate AND advances LastSeenActivityID.
		time.Sleep(time.Until(t0.Add(10 * time.Minute)))
		extraStats := map[string]domain.UniqueStatValue{
			"precisionKills": {Basic: domain.StatValuePair{Value: 6, Present: true}},
		}
		d2Svc.perfsByAct["act-inc"] = map[string]domain.Performance{
			"char-1": {
				PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(15), Deaths: statVal(5)},
				Extra:       extraStats,
				Weapons: map[string]domain.WeaponMetrics{
					"1001": weaponMetrics(1001, 15, "Rose", "/img/rose.png"),
				},
			},
		}

		resp3, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
		if err != nil {
			t.Fatalf("Tick 3 failed: %v", err)
		}
		if resp3.SessionsProcessed != 1 || resp3.AggregatesAddedTotal != 0 {
			t.Fatalf("Tick 3 unexpected response: %+v", resp3)
		}
		ses := store.docs["ses-active"]
		if ses.LastSeenActivityID != "act-inc" {
			t.Fatalf("Tick 3 expected LastSeenActivityID to advance to 'act-inc', got %v", ses.LastSeenActivityID)
		}
		if len(ses.AggregateIDs) != 1 || ses.Summary == nil || ses.Summary.TopWeapons == nil || len(ses.Summary.TopWeapons) != 1 {
			t.Fatalf("Tick 3 expected deduplicated AggregateIDs and populated TopWeapons, got aggs=%v summary=%+v", ses.AggregateIDs, ses.Summary)
		}
	})
}

func TestRunTick_PendingRetryUpdatesLastSeenAndPreventsPrematureExpiry(t *testing.T) {
	tests := []struct {
		name             string
		setupSession     func(store *memorySessionStore, aggSvc *fakeSessionAggregateService, t0 time.Time)
		wantHeldActivity string
		activities       func(t0 time.Time) []domain.ActivityInfo
	}{
		{
			name: "inactive session near cutoff does not expire after partial PGCR",
			setupSession: func(store *memorySessionStore, _ *fakeSessionAggregateService, t0 time.Time) {
				store.docs["ses-near-cutoff"] = &domain.Session{
					ID:          "ses-near-cutoff",
					UserID:      "user-1",
					CharacterID: "char-1",
					StartedAt:   t0.Add(-118 * time.Minute),
					Status:      domain.SessionStatusPending,
				}
			},
			activities: func(t0 time.Time) []domain.ActivityInfo {
				return []domain.ActivityInfo{
					{InstanceID: "act-inc", Activity: "Control", Mode: "Control", Period: t0.Add(-2 * time.Minute)},
				}
			},
		},
		{
			name: "stale session near cutoff refreshes lastSeenTimestamp while holding cursor",
			setupSession: func(store *memorySessionStore, aggSvc *fakeSessionAggregateService, t0 time.Time) {
				prevSeen := t0.Add(-118 * time.Minute)
				store.docs["ses-near-cutoff"] = &domain.Session{
					ID:                 "ses-near-cutoff",
					UserID:             "user-1",
					CharacterID:        "char-1",
					StartedAt:          t0.Add(-150 * time.Minute),
					LastSeenActivityID: "act-prev",
					LastSeenTimestamp:  &prevSeen,
					AggregateIDs:       []string{"agg-prev"},
					Status:             domain.SessionStatusPending,
				}
				store.updatedAt["ses-near-cutoff"] = prevSeen
				aggSvc.seed(domain.Aggregate{
					ID:         "agg-prev",
					ActivityID: "act-prev",
					CreatedAt:  prevSeen,
					Performance: map[string]domain.Performance{
						"char-1": {
							PlayerStats: domain.PlayerStats{Kills: statVal(10), Deaths: statVal(5)},
							Extra:       map[string]domain.UniqueStatValue{},
						},
					},
				})
			},
			wantHeldActivity: "act-prev",
			activities: func(t0 time.Time) []domain.ActivityInfo {
				return []domain.ActivityInfo{
					{InstanceID: "act-inc", Activity: "Control", Mode: "Control", Period: t0.Add(-2 * time.Minute)},
					{InstanceID: "act-prev", Activity: "Control", Mode: "Control", Period: t0.Add(-120 * time.Minute)},
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				t0 := time.Now()
				store := newMemorySessionStore()
				aggSvc := newFakeSessionAggregateService()

				tc.setupSession(store, aggSvc, t0)

				uSvc := &fakeSessionUserService{
					u: &domain.User{
						ID:                  "user-1",
						PrimaryMembershipID: "12345",
						Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
					},
				}
				d2Svc := &fakeSessionD2Service{
					activitiesByChr: map[string][]domain.ActivityInfo{
						"char-1": tc.activities(t0),
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-inc": {
							"char-1": {PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(12), Deaths: statVal(4)}},
						},
					},
				}
				snapSvc := &fakeSessionSnapshotService{
					findBestFitFn: func(_, characterID string, _ time.Time, _ map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
						return nil, domain.SnapshotLink{
							CharacterID:      characterID,
							ConfidenceLevel:  domain.ConfidenceNoMatch,
							ConfidenceSource: domain.ConfidenceSourceSystem,
							CreatedAt:        time.Now(),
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
				}

				// Tick 1 (t=0, 118m since start/lastSeen): partial PGCR saves aggregate and bumps LastSeenTimestamp, holding LastSeenActivityID.
				resp1, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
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
				if ses.LastSeenActivityID != tc.wantHeldActivity {
					t.Fatalf("Tick 1 expected LastSeenActivityID=%v, got %v", tc.wantHeldActivity, ses.LastSeenActivityID)
				}

				// Tick 2 (t=5m, 123m since original start/lastSeen > 2h cutOffDuration): session must stay active rather than expiring.
				time.Sleep(time.Until(t0.Add(5 * time.Minute)))
				resp2, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
				if err != nil {
					t.Fatalf("Tick 2 failed: %v", err)
				}
				if resp2.SessionsStaleEnded != 0 || resp2.SessionsInactiveDeleted != 0 || resp2.SessionsStaleDeleted != 0 {
					t.Fatalf("Tick 2 prematurely expired active session: %+v", resp2)
				}
				if ses.Status != domain.SessionStatusPending {
					t.Fatalf("Tick 2 expected session to remain pending, got %v", ses.Status)
				}
			})
		})
	}
}

func TestRunTick_IncompletePGCRStopsRetryingAfterWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-expired-retry"] = &domain.Session{
			ID:           "ses-expired-retry",
			UserID:       "user-1",
			CharacterID:  "char-1",
			StartedAt:    t0.Add(-40 * time.Minute),
			AggregateIDs: []string{"agg-old-inc"},
			Status:       domain.SessionStatusPending,
		}

		aggSvc := newFakeSessionAggregateService()
		aggSvc.seed(domain.Aggregate{
			ID:         "agg-old-inc",
			ActivityID: "act-old-inc",
			CreatedAt:  t0.Add(-35 * time.Minute),
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {
					CharacterID:      "char-1",
					SessionID:        "ses-expired-retry",
					ConfidenceLevel:  domain.ConfidenceNoMatch,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        t0.Add(-35 * time.Minute),
				},
			},
			Performance: map[string]domain.Performance{
				"char-1": {PlayerStats: domain.PlayerStats{Kills: statVal(10)}},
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
			activitiesByChr: map[string][]domain.ActivityInfo{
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
		}

		resp, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
		if err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}
		if resp.SessionsSkipped != 1 || d2Svc.perfCalls.Load() != 0 {
			t.Fatalf("expected expired retry window to skip without GetPerformances, got resp=%+v perfCalls=%d", resp, d2Svc.perfCalls.Load())
		}
		if got := store.docs["ses-expired-retry"].LastSeenActivityID; got != "act-old-inc" {
			t.Fatalf("expected LastSeenActivityID to advance once retry window expired, got %v", got)
		}

		// Verify guardrails: manual links and complete 0-kill matches (Extra != nil) do not trigger refresh.
		extra := map[string]domain.UniqueStatValue{}
		manualAgg := domain.Aggregate{
			CreatedAt: time.Now().Add(-5 * time.Minute),
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {
					SessionID:        "ses-1",
					ConfidenceSource: domain.ConfidenceSourceUser,
					CreatedAt:        time.Now().Add(-5 * time.Minute),
				},
			},
			Performance: map[string]domain.Performance{
				"char-1": {PlayerStats: domain.PlayerStats{Kills: statVal(10)}},
			},
		}
		if needsPerformanceRefresh(manualAgg, "char-1", time.Now()) {
			t.Fatal("expected manual confidence link not to trigger refresh")
		}

		zeroKillCompleteAgg := domain.Aggregate{
			CreatedAt: time.Now().Add(-5 * time.Minute),
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {
					SessionID:        "ses-1",
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        time.Now().Add(-5 * time.Minute),
				},
			},
			Performance: map[string]domain.Performance{
				"char-1": {
					PlayerStats: domain.PlayerStats{Kills: statVal(0)},
					Extra:       extra,
				},
			},
		}
		if needsPerformanceRefresh(zeroKillCompleteAgg, "char-1", time.Now()) {
			t.Fatal("expected complete 0-kill match with Extra != nil not to trigger refresh")
		}
	})
}

func TestRunTick_DryRunIncompletePGCRParity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-dry"] = &domain.Session{
			ID:           "ses-dry",
			UserID:       "user-1",
			CharacterID:  "char-1",
			StartedAt:    t0.Add(-20 * time.Minute),
			AggregateIDs: []string{"agg-inc"},
			Status:       domain.SessionStatusPending,
		}

		aggSvc := newFakeSessionAggregateService()
		aggSvc.seed(domain.Aggregate{
			ID:         "agg-inc",
			ActivityID: "act-inc",
			CreatedAt:  t0.Add(-5 * time.Minute),
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {
					CharacterID:      "char-1",
					SessionID:        "ses-dry",
					ConfidenceLevel:  domain.ConfidenceNoMatch,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        t0.Add(-5 * time.Minute),
				},
			},
			Performance: map[string]domain.Performance{
				"char-1": {PlayerStats: domain.PlayerStats{Kills: statVal(12), Deaths: statVal(4)}},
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
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-inc", Activity: "Control", Period: t0.Add(-6 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-inc": {
					"char-1": {PlayerStats: domain.PlayerStats{Kills: statVal(12), Deaths: statVal(4)}},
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
		}

		// Dry-run while PGCR is still incomplete: matches live tick (skipped, 0 refreshed, warning emitted, 0 DB writes).
		ctx1 := clog.NewContext(t.Context())
		resp1, err := svc.Run(ctx1, Options{DryRun: true})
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
		extra := map[string]domain.UniqueStatValue{
			"precisionKills": {Basic: domain.StatValuePair{Value: 5, Present: true}},
		}
		d2Svc.perfsByAct["act-inc"] = map[string]domain.Performance{
			"char-1": {
				PlayerStats: domain.PlayerStats{Kills: statVal(12), Deaths: statVal(4)},
				Extra:       extra,
				Weapons: map[string]domain.WeaponMetrics{
					"1001": weaponMetrics(1001, 12, "Rose", "/img/rose.png"),
				},
			},
		}

		ctx2 := clog.NewContext(t.Context())
		resp2, err := svc.Run(ctx2, Options{DryRun: true})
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
	})
}
func TestRunTick_RollsUpWarningsFromSharedGatewayFetches(t *testing.T) {
	const (
		userID          = "user-1"
		firstCharacter  = "char-1"
		secondCharacter = "char-2"
	)
	now := time.Now()
	store := newMemorySessionStore()
	for _, characterID := range []string{firstCharacter, secondCharacter} {
		sessionID := "session-" + characterID
		store.docs[sessionID] = &domain.Session{
			ID:          sessionID,
			UserID:      userID,
			CharacterID: characterID,
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
	}
	match := domain.ActivityInfo{
		InstanceID: "act-shared",
		Activity:   "Control",
		Mode:       "Control",
		Period:     now.Add(-5 * time.Minute),
	}
	characters := []domain.Character{{ID: firstCharacter}, {ID: secondCharacter}}
	profiles := &fakeLiveProfileReader{
		fn: func(ctx context.Context, _, _ int64) (domain.LiveProfile, error) {
			clog.Group(ctx, "bungieLoadout.getLiveProfile").Warning("statDefinitionsUnavailable", nil)
			return domain.LiveProfile{Characters: characters}, nil
		},
	}
	bungie := &fakeSessionD2Service{
		activitiesByChr: map[string][]domain.ActivityInfo{
			firstCharacter:  {match},
			secondCharacter: {match},
		},
		getPerformancesFn: func(ctx context.Context, _ string, characterIDs []string) (map[string]domain.Performance, error) {
			clog.Group(ctx, "bungieCarnage.loadWeaponItems").Warning("weaponItemDefinitionsUnavailable", nil)
			performances := make(map[string]domain.Performance, len(characterIDs))
			for _, id := range characterIDs {
				performances[id] = handoverMatchPerf(12, 4, 2, 0, 1001)
			}
			return performances, nil
		},
	}
	svc := &service{
		store:            store,
		aggregateService: newFakeSessionAggregateService(),
		userService: &fakeSessionUserService{u: &domain.User{
			ID:                  userID,
			PrimaryMembershipID: "10001",
			Memberships:         []domain.Membership{{ID: "10001", Type: 3}},
			Characters:          characters,
		}},
		activityHistory: bungie,
		performances:    bungie,
		snapshotService: &fakeSessionSnapshotService{},
		liveProfiles:    profiles,
	}

	var output bytes.Buffer
	ctx := clog.NewContextWithLogger(t.Context(), slog.New(clog.NewJSONHandler(&output, nil)))
	var result Result
	if err := clog.Run(ctx, "run-tick", func(ctx context.Context) error {
		var err error
		result, err = svc.Run(ctx, Options{MaxConcurrency: 2})
		return err
	}); err != nil {
		t.Fatalf("tick failed: %v", err)
	}
	if result.ErrorsTotal != 0 || result.SessionsProcessed != 2 {
		t.Fatalf("expected two processed sessions with zero errors, got %+v", result)
	}
	if profileCalls, performanceCalls := profiles.calls.Load(), bungie.perfCalls.Load(); profileCalls != 1 || performanceCalls != 1 {
		t.Fatalf("expected one fetch of each shared resource, got %d profile and %d performance calls", profileCalls, performanceCalls)
	}

	var event struct {
		Level   string
		Message string
	}
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("expected one canonical tick event: %v", err)
	}
	if event.Level != "WARN" || event.Message != "run-tick-success" {
		t.Errorf("expected a warned successful tick, got %+v", event)
	}
	for _, code := range []string{"statDefinitionsUnavailable", "weaponItemDefinitionsUnavailable"} {
		if count := bytes.Count(output.Bytes(), []byte(`"code":"`+code+`"`)); count != 1 {
			t.Errorf("expected warning %q once in tick event, got %d", code, count)
		}
	}
}

func TestRunTick_FireteamSharedActivityDeduplicatesPGCRAndStampsParticipantMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		matchTime := now.Add(-5 * time.Minute)
		soloTime := now.Add(-10 * time.Minute)

		store := newMemorySessionStore()
		store.docs["ses-1"] = &domain.Session{
			ID:          "ses-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   now.Add(-30 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-2"] = &domain.Session{
			ID:          "ses-2",
			UserID:      "user-2",
			CharacterID: "char-2",
			StartedAt:   now.Add(-30 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-3"] = &domain.Session{
			ID:          "ses-3",
			UserID:      "user-3",
			CharacterID: "char-3",
			StartedAt:   now.Add(-30 * time.Minute),
			Status:      domain.SessionStatusPending,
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

		sharedActivity := domain.ActivityInfo{
			InstanceID: "act-shared",
			Activity:   "Trials of Osiris",
			Mode:       "Trials of Osiris",
			Period:     matchTime,
		}
		soloActivity := domain.ActivityInfo{
			InstanceID: "act-solo-1",
			Activity:   "Control",
			Mode:       "Control",
			Period:     soloTime,
		}

		makePerf := func(kills float64) domain.Performance {
			return domain.Performance{
				PlayerStats: domain.PlayerStats{
					Standing:   statVal(0),
					Kills:      statVal(kills),
					Deaths:     statVal(4),
					Team:       statVal(17),
					FireteamID: statVal(424242),
				},
				Weapons: map[string]domain.WeaponMetrics{
					"1001": weaponMetrics(1001, kills, "Rose", "/img/rose.png"),
				},
			}
		}

		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {sharedActivity, soloActivity},
				"char-2": {sharedActivity},
				"char-3": {sharedActivity},
			},
			perfsByAct: map[string]map[string]domain.Performance{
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
		}

		ctx := clog.NewContext(t.Context())
		resp, err := svc.Run(ctx, Options{SkipSave: true})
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
			if link.SessionID == "" || link.SessionID != want.sessionID {
				t.Errorf("%s: expected SessionID=%q, got %v", charID, want.sessionID, link.SessionID)
			}
			if link.UserID != want.userID {
				t.Errorf("%s: expected UserID=%q, got %v", charID, want.userID, link.UserID)
			}
			if link.DisplayName != want.displayName {
				t.Errorf("%s: expected DisplayName=%q, got %v", charID, want.displayName, link.DisplayName)
			}
			if link.CharacterClass != want.class {
				t.Errorf("%s: expected CharacterClass=%q, got %v", charID, want.class, link.CharacterClass)
			}
			if link.EmblemURL != want.emblemURL {
				t.Errorf("%s: expected EmblemURL=%q, got %v", charID, want.emblemURL, link.EmblemURL)
			}
		}
	})
}

func TestRunTick_ParticipantMetadataOmitsEmptyFieldsAndReusesUserReadWithinTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		completedAt := now.Add(-5 * time.Minute)

		store := newMemorySessionStore()
		store.docs["ses-a"] = &domain.Session{
			ID:          "ses-a",
			UserID:      "user-swap",
			CharacterID: "char-hunter",
			StartedAt:   now.Add(-30 * time.Minute),
			CompletedAt: &completedAt,
			Status:      domain.SessionStatusComplete,
		}
		store.docs["ses-b"] = &domain.Session{
			ID:          "ses-b",
			UserID:      "user-swap",
			CharacterID: "char-unlisted",
			StartedAt:   now.Add(-15 * time.Minute),
			Status:      domain.SessionStatusPending,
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
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-hunter": {
					{InstanceID: "act-a", Activity: "Control", Mode: "Control", Period: now.Add(-10 * time.Minute)},
				},
				"char-unlisted": {
					{InstanceID: "act-b", Activity: "Control", Mode: "Control", Period: now.Add(-2 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-a": {
					"char-hunter": {
						PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(10), Deaths: statVal(5)},
						Weapons:     map[string]domain.WeaponMetrics{"1001": weaponMetrics(1001, 10, "Rose", "/img/rose.png")},
					},
				},
				"act-b": {
					"char-unlisted": {
						PlayerStats: domain.PlayerStats{Standing: statVal(1), Kills: statVal(8), Deaths: statVal(8)},
						Weapons:     map[string]domain.WeaponMetrics{"1001": weaponMetrics(1001, 8, "Rose", "/img/rose.png")},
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
		}

		if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
			t.Fatalf("RunTick failed: %v", err)
		}

		if uSvc.userCalls.Load() != 1 {
			t.Fatalf("expected GetUser to be memoized to 1 call for same user across 2 sessions in one tick, got %d", uSvc.userCalls.Load())
		}

		linkA := aggSvc.byActivity["act-a"].SnapshotLinks["char-hunter"]
		if linkA.UserID != "user-swap" ||
			linkA.DisplayName != "Switcher" ||
			linkA.CharacterClass != "Hunter" ||
			linkA.EmblemURL != "https://www.bungie.net/hunter.jpg" {
			t.Fatalf("unexpected stamped metadata for char-hunter: %+v", linkA)
		}

		linkB := aggSvc.byActivity["act-b"].SnapshotLinks["char-unlisted"]
		if linkB.UserID != "user-swap" || linkB.DisplayName != "Switcher" {
			t.Fatalf("expected userId and displayName stamped for char-unlisted, got %+v", linkB)
		}
		if linkB.CharacterClass != "" || linkB.EmblemURL != "" {
			t.Fatalf("expected nil CharacterClass and EmblemURL when character missing from user doc, got class=%v emblem=%v", linkB.CharacterClass, linkB.EmblemURL)
		}
	})
}

func TestRunTick_PGCRCacheScopedPerTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()

		store := newMemorySessionStore()
		store.docs["ses-retry"] = &domain.Session{
			ID:          "ses-retry",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   now.Add(-20 * time.Minute),
			Status:      domain.SessionStatusPending,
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
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-1": {
					{InstanceID: "act-retry", Activity: "Control", Mode: "Control", Period: now.Add(-5 * time.Minute)},
				},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-retry": {
					"char-1": {PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(11), Deaths: statVal(5)}},
				},
			},
		}

		aggSvc := newFakeSessionAggregateService()

		snapSvc := &fakeSessionSnapshotService{
			findBestFitFn: func(_, characterID string, _ time.Time, weapons map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
				if len(weapons) == 0 {
					return nil, domain.SnapshotLink{
						CharacterID:      characterID,
						ConfidenceLevel:  domain.ConfidenceNoMatch,
						ConfidenceSource: domain.ConfidenceSourceSystem,
						CreatedAt:        time.Now(),
					}, nil
				}
				snapID := "snap-1"
				return &domain.CharacterSnapshot{ID: snapID}, domain.SnapshotLink{
					CharacterID:      characterID,
					SnapshotID:       snapID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        time.Now(),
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
		}

		if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
			t.Fatalf("Tick 1 failed: %v", err)
		}
		if d2Svc.perfCalls.Load() != 1 {
			t.Fatalf("expected 1 PGCR call on Tick 1, got %d", d2Svc.perfCalls.Load())
		}

		// Simulate Bungie populating extended weapon stats before Tick 2.
		d2Svc.perfsByAct["act-retry"]["char-1"] = domain.Performance{
			PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(11), Deaths: statVal(5)},
			Weapons:     map[string]domain.WeaponMetrics{"1001": weaponMetrics(1001, 11, "Rose", "/img/rose.png")},
		}
		time.Sleep(5 * time.Minute)

		if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
			t.Fatalf("Tick 2 failed: %v", err)
		}
		if d2Svc.perfCalls.Load() != 2 {
			t.Fatalf("expected Tick 2 to fetch fresh PGCR (not reuse Tick 1 cache), got %d calls", d2Svc.perfCalls.Load())
		}
		refreshedLink := aggSvc.byActivity["act-retry"].SnapshotLinks["char-1"]
		if refreshedLink.SnapshotID != "snap-1" {
			t.Fatalf("expected refreshed SnapshotID=snap-1, got %+v", refreshedLink)
		}
		if refreshedLink.UserID != "user-1" ||
			refreshedLink.DisplayName != "Weegee" ||
			refreshedLink.CharacterClass != "Hunter" ||
			refreshedLink.EmblemURL != "https://www.bungie.net/emblem-1.jpg" {
			t.Fatalf("expected refreshed link to retain stamped participant metadata, got %+v", refreshedLink)
		}
	})
}

func TestRunTick_CandidateCharacterIDsExcludesExpiredAndGetUserGuardsAndAliases(t *testing.T) {
	t.Run("excludes stale and inactive candidates from GetPerformances filter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			staleLastSeen := now.Add(-cutOffDuration - 10*time.Minute)
			completedAt := now.Add(-5 * time.Minute)
			store := newMemorySessionStore()
			store.docs["ses-active"] = &domain.Session{
				ID:          "ses-active",
				UserID:      "user-1",
				CharacterID: "char-active",
				StartedAt:   now.Add(-20 * time.Minute),
				Status:      domain.SessionStatusPending,
			}
			store.docs["ses-completed-recent"] = &domain.Session{
				ID:          "ses-completed-recent",
				UserID:      "user-2",
				CharacterID: "char-completed",
				StartedAt:   now.Add(-25 * time.Minute),
				CompletedAt: &completedAt,
				Status:      domain.SessionStatusComplete,
			}
			store.docs["ses-stale"] = &domain.Session{
				ID:                "ses-stale",
				UserID:            "user-3",
				CharacterID:       "char-stale",
				StartedAt:         now.Add(-3 * time.Hour),
				LastSeenTimestamp: &staleLastSeen,
				Status:            domain.SessionStatusPending,
			}
			store.docs["ses-inactive"] = &domain.Session{
				ID:          "ses-inactive",
				UserID:      "user-4",
				CharacterID: "char-inactive",
				StartedAt:   now.Add(-cutOffDuration - 5*time.Minute),
				Status:      domain.SessionStatusPending,
			}

			uSvc := &fakeSessionUserService{
				users: map[string]*domain.User{
					"user-1": {ID: "user-1", DisplayName: "One", PrimaryMembershipID: "1001", Memberships: []domain.Membership{{ID: "1001", Type: 3}}},
					"user-2": {ID: "user-2", DisplayName: "Two", PrimaryMembershipID: "1002", Memberships: []domain.Membership{{ID: "1002", Type: 3}}},
				},
			}
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					"char-active": {
						{InstanceID: "act-1", Activity: "Control", Mode: "Control", Period: now.Add(-5 * time.Minute)},
					},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-1": {
						"char-active": {
							PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(10), Deaths: statVal(5)},
							Weapons:     map[string]domain.WeaponMetrics{"1001": weaponMetrics(1001, 10, "Rose", "/img/rose.png")},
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
			}

			if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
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
		runner := newTickRunner(&TickWorkflow{users: uSvc}, Options{})

		if _, err := runner.getUser(t.Context(), ""); !errors.Is(err, domain.ErrUserNotFound) {
			t.Fatalf("expected domain.ErrUserNotFound for empty userID, got %v", err)
		}
		if uSvc.userCalls.Load() != 0 {
			t.Fatalf("expected 0 GetUser calls for empty userID, got %d", uSvc.userCalls.Load())
		}

		first, err := runner.getUser(t.Context(), "4611686018400001")
		if err != nil || first.ID != "doc-user-1" {
			t.Fatalf("unexpected first lookup result: user=%+v err=%v", first, err)
		}
		second, err := runner.getUser(t.Context(), "doc-user-1")
		if err != nil || second.ID != first.ID || second.DisplayName != first.DisplayName {
			t.Fatalf("expected canonical ID cache hit, got user=%+v err=%v", second, err)
		}
		if uSvc.userCalls.Load() != 1 {
			t.Fatalf("expected 1 GetUser call across lookup alias + canonical ID, got %d", uSvc.userCalls.Load())
		}
	})
}

func TestRunTick_ConcurrentCandidateProcessing(t *testing.T) {
	t.Run("processes 24 candidate sessions and preserves invariants", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			store := newMemorySessionStore()
			aggSvc := newFakeSessionAggregateService()

			aggSvc.seed(domain.Aggregate{
				ID:              "agg-seed-comp",
				ActivityID:      "act-seed-comp",
				ActivityDetails: domain.ActivityInfo{InstanceID: "act-seed-comp", Activity: "Control", Mode: "Control", Period: now.Add(-15 * time.Minute)},
				CharacterIDs:    []string{"char-comp-grace"},
				SessionIDs:      []string{"ses-comp-grace"},
				Performance: map[string]domain.Performance{
					"char-comp-grace": {PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(12), Deaths: statVal(6)}},
				},
			})
			aggSvc.seed(domain.Aggregate{
				ID:              "agg-seed-stale",
				ActivityID:      "act-seed-stale",
				ActivityDetails: domain.ActivityInfo{InstanceID: "act-seed-stale", Activity: "Control", Mode: "Control", Period: now.Add(-2 * time.Hour)},
				CharacterIDs:    []string{"char-stale"},
				SessionIDs:      []string{"ses-stale-comp"},
				Performance: map[string]domain.Performance{
					"char-stale": {PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(9), Deaths: statVal(7)}},
				},
			})

			users := make(map[string]*domain.User)
			activitiesByChr := make(map[string][]domain.ActivityInfo)
			perfsByAct := make(map[string]map[string]domain.Performance)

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

			completePerf := func(kills float64) domain.Performance {
				return domain.Performance{
					PlayerStats: domain.PlayerStats{Standing: statVal(0), Kills: statVal(kills), Assists: statVal(4), Deaths: statVal(5)},
					Weapons:     map[string]domain.WeaponMetrics{"1001": weaponMetrics(1001, kills, "Rose", "/img/rose.png")},
				}
			}

			for i := 1; i <= 14; i++ {
				sid := fmt.Sprintf("ses-solo-%02d", i)
				uid := fmt.Sprintf("user-solo-%02d", i)
				cid := fmt.Sprintf("char-solo-%02d", i)
				aid := fmt.Sprintf("act-solo-%02d", i)
				pmID := strconv.Itoa(7000 + i)

				store.docs[sid] = &domain.Session{
					ID:          sid,
					UserID:      uid,
					CharacterID: cid,
					StartedAt:   now.Add(-30 * time.Minute),
					Status:      domain.SessionStatusPending,
				}
				addUser(uid, pmID, cid)
				activitiesByChr[cid] = []domain.ActivityInfo{
					{InstanceID: aid, Activity: "Control", Mode: "Control", Period: now.Add(-5 * time.Minute)},
				}
				perfsByAct[aid] = map[string]domain.Performance{cid: completePerf(float64(10 + i))}
			}

			perfsByAct["act-fireteam"] = make(map[string]domain.Performance, 3)
			for i := 1; i <= 3; i++ {
				sid := fmt.Sprintf("ses-ft-%d", i)
				uid := fmt.Sprintf("user-ft-%d", i)
				cid := fmt.Sprintf("char-ft-%d", i)
				pmID := strconv.Itoa(8000 + i)

				store.docs[sid] = &domain.Session{
					ID:          sid,
					UserID:      uid,
					CharacterID: cid,
					StartedAt:   now.Add(-25 * time.Minute),
					Status:      domain.SessionStatusPending,
				}
				addUser(uid, pmID, cid)
				activitiesByChr[cid] = []domain.ActivityInfo{
					{InstanceID: "act-fireteam", Activity: "Trials", Mode: "TrialsOfOsiris", Period: now.Add(-4 * time.Minute)},
				}
				perfsByAct["act-fireteam"][cid] = completePerf(float64(8 + i))
			}

			for i := 1; i <= 2; i++ {
				sid := fmt.Sprintf("ses-multi-%d", i)
				cid := fmt.Sprintf("char-multi-%d", i)
				aid := fmt.Sprintf("act-multi-%d", i)

				store.docs[sid] = &domain.Session{
					ID:          sid,
					UserID:      "user-shared",
					CharacterID: cid,
					StartedAt:   now.Add(-20 * time.Minute),
					Status:      domain.SessionStatusPending,
				}
				addUser("user-shared", "9001", cid)
				activitiesByChr[cid] = []domain.ActivityInfo{
					{InstanceID: aid, Activity: "Rumble", Mode: "Rumble", Period: now.Add(-3 * time.Minute)},
				}
				perfsByAct[aid] = map[string]domain.Performance{cid: completePerf(float64(15 + i))}
			}

			store.docs["ses-warn"] = &domain.Session{
				ID:          "ses-warn",
				UserID:      "user-warn",
				CharacterID: "char-warn",
				StartedAt:   now.Add(-20 * time.Minute),
				Status:      domain.SessionStatusPending,
			}
			addUser("user-warn", "9101", "char-warn")
			activitiesByChr["char-warn"] = []domain.ActivityInfo{
				{InstanceID: "act-warn", Activity: "Control", Mode: "Control", Period: now.Add(-2 * time.Minute)},
			}
			perfsByAct["act-warn"] = map[string]domain.Performance{}

			store.docs["ses-err"] = &domain.Session{
				ID:          "ses-err",
				UserID:      "user-err",
				CharacterID: "char-err",
				StartedAt:   now.Add(-20 * time.Minute),
				Status:      domain.SessionStatusPending,
			}
			addUser("user-err", "9201", "char-err")

			completedAt := now.Add(-3 * time.Minute)
			store.docs["ses-comp-grace"] = &domain.Session{
				ID:           "ses-comp-grace",
				UserID:       "user-comp-grace",
				CharacterID:  "char-comp-grace",
				StartedAt:    now.Add(-40 * time.Minute),
				CompletedAt:  &completedAt,
				Status:       domain.SessionStatusComplete,
				AggregateIDs: []string{"agg-seed-comp"},
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 5000},
				},
			}
			addUser("user-comp-grace", "9301", "char-comp-grace")

			staleSeen := now.Add(-cutOffDuration - 10*time.Minute)
			store.docs["ses-stale-comp"] = &domain.Session{
				ID:                "ses-stale-comp",
				UserID:            "user-stale",
				CharacterID:       "char-stale",
				StartedAt:         now.Add(-3 * time.Hour),
				LastSeenTimestamp: &staleSeen,
				Status:            domain.SessionStatusPending,
				AggregateIDs:      []string{"agg-seed-stale"},
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 4200},
				},
			}
			addUser("user-stale", "9401", "char-stale")

			store.docs["ses-inactive"] = &domain.Session{
				ID:          "ses-inactive",
				UserID:      "user-inactive",
				CharacterID: "char-inactive",
				StartedAt:   now.Add(-cutOffDuration - 5*time.Minute),
				Status:      domain.SessionStatusPending,
			}
			addUser("user-inactive", "9501", "char-inactive")

			uSvc := &fakeSessionUserService{
				users: users,
				getPrimaryMembershipFn: func(_ context.Context, userID string) (int64, int64, error) {
					u, ok := users[userID]
					if !ok {
						return 0, 0, domain.ErrUserNotFound
					}
					return u.PrimaryMembership()
				},
			}

			snapSvc := &fakeSessionSnapshotService{
				checkInCtxFn: func(_ context.Context, _, _, characterID string, _ domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
					return domain.SessionCheckInResult{
						SnapshotID:      "snap-" + characterID,
						SnapshotHash:    "hash-" + characterID,
						HistoryRecorded: true,
						RecordedAt:      now,
					}, nil
				},
			}

			d2Svc := &fakeSessionD2Service{
				getActivityFn: func(_ context.Context, _ string, _ int64, characterID string) ([]domain.ActivityInfo, error) {
					if characterID == "char-err" {
						return nil, errors.New("bungie 503 activity history")
					}
					return activitiesByChr[characterID], nil
				},
				getPerformancesFn: func(_ context.Context, activityID string, characterIDs []string) (map[string]domain.Performance, error) {
					all := perfsByAct[activityID]
					filtered := make(map[string]domain.Performance, len(characterIDs))
					for _, cid := range characterIDs {
						if perf, ok := all[cid]; ok {
							filtered[cid] = perf
						}
					}
					return filtered, nil
				},
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					return &domain.CompRankSnapshot{Points: 5150}, nil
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
			}

			ctx := clog.NewContext(t.Context())
			resp, err := svc.Run(ctx, Options{})
			if err != nil {
				t.Fatalf("RunTick failed: %v", err)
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
			ftAggs, err := aggSvc.GetByActivityIDs(t.Context(), []string{"act-fireteam"})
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
				t.Fatal("expected child missingPerformance warning to roll up and mark parent bag HasWarning()=true")
			}
			attrs := bag.Attrs()
			assertWarningCode(t, attrs, "missingPerformance")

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
	})

}

func TestRunTick_CandidateConcurrencyLimits(t *testing.T) {
	for _, tc := range []struct {
		name           string
		maxConcurrency int
		want           int
	}{
		{name: "default cap", want: defaultTickConcurrency},
		{name: "custom cap", maxConcurrency: 3, want: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				store := newMemorySessionStore()
				users := make(map[string]*domain.User, 10)
				// These character IDs use distinct lock stripes so workers can all reach the gate.
				for i := range 10 {
					i := i + 1
					sid := fmt.Sprintf("ses-cap-%02d", i)
					uid := fmt.Sprintf("user-cap-%02d", i)
					cid := fmt.Sprintf("char-cap-%02d", i)
					pmID := strconv.Itoa(6000 + i)
					store.docs[sid] = &domain.Session{
						ID:          sid,
						UserID:      uid,
						CharacterID: cid,
						StartedAt:   now.Add(-15 * time.Minute),
						Status:      domain.SessionStatusPending,
					}
					users[uid] = &domain.User{
						ID:                  uid,
						PrimaryMembershipID: pmID,
						Memberships:         []domain.Membership{{ID: pmID, Type: 3}},
					}
				}

				var entered atomic.Int32
				gate := make(chan struct{})
				d2Svc := &fakeSessionD2Service{
					getActivityFn: func(_ context.Context, _ string, _ int64, _ string) ([]domain.ActivityInfo, error) {
						entered.Add(1)
						<-gate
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
				}

				done := make(chan error, 1)
				go func() {
					_, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true, MaxConcurrency: tc.maxConcurrency})
					done <- err
				}()
				synctest.Wait()
				got := entered.Load()
				close(gate)
				if err := <-done; err != nil {
					t.Fatalf("RunTick failed: %v", err)
				}
				if int(got) != tc.want {
					t.Fatalf("workers at the gate = %d, want %d", got, tc.want)
				}
			})
		})
	}
}

func TestRunTick_AutoCompTracking(t *testing.T) {
	for _, tt := range []struct {
		name            string
		mode            string
		completed       bool
		afterCompletion bool
		recovered       bool
		rankError       bool
		dryRun          bool
		already         bool
		retry           bool
		manualOnRetry   bool
		wantCount       int
		wantCalls       int32
	}{
		{name: "first competitive match", mode: "Collision", wantCount: 1, wantCalls: 1},
		{name: "late match after completion", mode: "Competitive", completed: true, wantCount: 1, wantCalls: 1},
		{name: "new match after completion", mode: "Competitive", completed: true, afterCompletion: true},
		{name: "recovered match after completion", mode: "Competitive", completed: true, afterCompletion: true, recovered: true},
		{name: "retry after transient rank error", mode: "Competitive", retry: true, rankError: true, wantCount: 1, wantCalls: 2},
		{name: "dry run", mode: "Competitive", dryRun: true, wantCount: 1},
		{name: "manual tracking already enabled", mode: "Competitive", already: true},
		{name: "quickplay", mode: "Control"},
		{name: "trials", mode: "Trials Survival"},
		{name: "iron banner", mode: "Iron Banner"},
		{name: "retry after session transaction failure", mode: "Competitive", retry: true, wantCount: 1, wantCalls: 2},
		{name: "retry after manual activation", mode: "Competitive", retry: true, manualOnRetry: true, wantCalls: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := clog.NewContext(t.Context())
				now := time.Now()
				ses := domain.Session{
					ID: "session", UserID: "user", CharacterID: "character",
					StartedAt: now.Add(-30 * time.Minute), Status: domain.SessionStatusPending,
				}
				if tt.already {
					ses = ses.WithCompTracking(&domain.CompRankSnapshot{Points: 4000})
				}
				if tt.completed {
					ses, _ = ses.Complete(now.Add(-time.Minute))
				}
				store := newMemorySessionStore()
				store.docs[ses.ID] = &ses
				matchPeriod := now.Add(-3 * time.Minute)
				if tt.afterCompletion {
					matchPeriod = now.Add(-time.Second)
				}
				rankError := tt.rankError
				bungie := &fakeSessionD2Service{
					getCompRankFn: func(_ context.Context, id, kind int64, characterID string) (*domain.CompRankSnapshot, error) {
						if id != 12345 || kind != 3 || characterID != "character" {
							t.Errorf("rank queried for wrong character: %d %d %s", id, kind, characterID)
						}
						if rankError {
							rankError = false
							return nil, context.DeadlineExceeded
						}
						return &domain.CompRankSnapshot{Points: 5800}, nil
					},
					activitiesByChr: map[string][]domain.ActivityInfo{
						"character": {{InstanceID: "match", Mode: tt.mode, Period: matchPeriod}},
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"match": {"character": {Weapons: map[string]domain.WeaponMetrics{"123": weaponMetrics(123, 8, "", "")}}},
					},
				}
				if tt.retry {
					bungie.activitiesByChr["character"] = append(bungie.activitiesByChr["character"], domain.ActivityInfo{
						InstanceID: "control", Mode: "Control", Period: now.Add(-4 * time.Minute),
					})
					bungie.perfsByAct["control"] = bungie.perfsByAct["match"]
				}
				svc := &service{
					store: store,
					userService: &fakeSessionUserService{u: &domain.User{
						ID: "user", PrimaryMembershipID: "12345", Memberships: []domain.Membership{{ID: "12345", Type: 3}},
					}},
					aggregateService: newFakeSessionAggregateService(),
					snapshotService:  &fakeSessionSnapshotService{},
					compRanks:        bungie,
					activityHistory:  bungie,
					performances:     bungie,
				}
				if tt.recovered {
					svc.aggregateService.seed(domain.Aggregate{
						ID: "agg-late", ActivityID: "match", SessionIDs: []string{ses.ID},
						ActivityDetails: bungie.activitiesByChr["character"][0],
						SnapshotLinks:   map[string]domain.SnapshotLink{"character": {SessionID: ses.ID}},
					})
					bungie.activitiesByChr["character"] = nil
				}
				opts := Options{SkipSave: true, DryRun: tt.dryRun}
				if tt.retry {
					if !tt.rankError {
						store.autoCompErr = errors.New("temporary transaction failure")
					}
					failed, err := svc.Run(ctx, opts)
					if err != nil || failed.ErrorsTotal != 1 || failed.CompAutoTriggeredCount != 0 ||
						ses.LastSeenActivityID != "" || len(ses.AggregateIDs) != 0 || ses.TracksComp() {
						t.Fatalf("failed transaction advanced the session: %+v session=%+v error=%v", failed, ses, err)
					}
					store.autoCompErr = nil
					// The old batch has fallen off the latest history page.
					bungie.activitiesByChr["character"] = nil
					if tt.manualOnRetry {
						ses = ses.WithCompTracking(&domain.CompRankSnapshot{Points: 4000})
					}
				}

				got, err := svc.Run(ctx, opts)
				if err != nil || got.ErrorsTotal != 0 || got.CompAutoTriggeredCount != tt.wantCount || bungie.calls.Load() != tt.wantCalls {
					t.Fatalf("unexpected tick result: %+v (rank calls %d, error %v)", got, bungie.calls.Load(), err)
				}
				if tt.retry && len(ses.AggregateIDs) != 2 {
					t.Fatalf("retry did not recover both linked matches: %v", ses.AggregateIDs)
				}
				if tt.afterCompletion && len(ses.AggregateIDs) != 0 {
					t.Fatalf("linked a match played after completion: %v", ses.AggregateIDs)
				}
				if tt.dryRun && store.writes.Load() != 0 {
					t.Fatalf("dry run performed %d session writes", store.writes.Load())
				}
				if tt.wantCount > 0 && !tt.dryRun {
					if !ses.TracksComp() || !ses.CompTracking.AutoTriggered || ses.CompTracking.Start == nil || ses.CompTracking.Start.Points != 5800 {
						t.Fatalf("expected automatic baseline, got %+v", ses.CompTracking)
					}
					if tt.completed && (ses.CompTracking.End == nil || ses.CompTracking.End.Points != 5800 ||
						ses.CompTracking.PointDelta == nil || *ses.CompTracking.PointDelta != 0 || got.CompFinalizedCount != 0) {
						t.Fatalf("expected the baseline to be reused for the final rank, got %+v", ses.CompTracking)
					}
					again, err := svc.Run(ctx, opts)
					if again.CompAutoTriggeredCount != 0 || bungie.calls.Load() != tt.wantCalls || err != nil {
						t.Fatalf("repeat tick re-enabled tracking: %+v (rank calls %d, error %v)", again, bungie.calls.Load(), err)
					}
				} else if tt.already || tt.manualOnRetry {
					if !ses.TracksComp() || ses.CompTracking.AutoTriggered || ses.CompTracking.Start.Points != 4000 {
						t.Fatalf("manual baseline changed: %+v", ses.CompTracking)
					}
				} else if ses.CompTracking != nil {
					t.Fatalf("unexpected tracking: %+v", ses.CompTracking)
				}
			})
		})
	}
}

func TestTickEnrichesFromArchivedSnapshotWhileCreditingPrimary(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	store := newMemorySessionStore()
	store.docs["ses-1"] = &domain.Session{
		ID:          "ses-1",
		UserID:      "user-1",
		CharacterID: "char-1",
		Status:      domain.SessionStatusPending,
		StartedAt:   now.Add(-10 * time.Minute),
	}
	uSvc := &fakeSessionUserService{
		u: &domain.User{
			ID:                  "user-1",
			PrimaryMembershipID: "4611686018467484863",
			Memberships:         []domain.Membership{{ID: "4611686018467484863", Type: 3}},
		},
	}
	d2Svc := &fakeSessionD2Service{
		activitiesByChr: map[string][]domain.ActivityInfo{
			"char-1": {{InstanceID: "act-archived", Period: now}},
		},
		perfsByAct: map[string]map[string]domain.Performance{
			"act-archived": {
				"char-1": {
					HasWeaponStats: true,
					PlayerStats: domain.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(10),
						Deaths:   statVal(5),
					},
					Weapons: map[string]domain.WeaponMetrics{
						"401": {ReferenceID: 401},
					},
				},
			},
		},
	}

	archivedSnap := &domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		MergedIntoID: "snap-b",
		Loadout: domain.Loadout{
			inventory.PowerKey: {
				ItemHash: 401,
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{
						Name:       "Archived Power Weapon",
						InstanceID: "pow-inst-a",
					},
				},
			},
		},
	}

	snapSvc := &fakeSessionSnapshotService{
		findBestFitFn: func(_, characterID string, _ time.Time, _ map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
			return archivedSnap, domain.SnapshotLink{
				CharacterID:        characterID,
				SnapshotID:         "snap-b",
				OriginalSnapshotID: "snap-a",
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          now,
			}, nil
		},
	}
	aggSvc := newFakeSessionAggregateService()

	svc := &service{
		store:            store,
		aggregateService: aggSvc,
		userService:      uSvc,
		compRanks:        d2Svc,
		activityHistory:  d2Svc,
		performances:     d2Svc,
		snapshotService:  snapSvc,
		manifestService:  &fakeSessionManifestService{},
	}

	resp, err := svc.Run(clog.NewContext(t.Context()), Options{})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if resp.AggregatesAddedTotal != 1 || resp.ErrorsTotal != 0 {
		t.Fatalf("unexpected tick response: %+v", resp)
	}

	agg := aggSvc.byActivity["act-archived"]
	if agg == nil {
		t.Fatal("expected aggregate saved for act-archived")
	}
	link := agg.SnapshotLinks["char-1"]
	if link.SnapshotID != "snap-b" || link.OriginalSnapshotID != "snap-a" {
		t.Fatalf("expected link snapshotId=snap-b originalSnapshotId=snap-a, got %+v", link)
	}
	weapon, ok := agg.Performance["char-1"].Weapons["401"]
	if !ok || weapon.Properties == nil || weapon.Properties.BaseInfo.Name != "Archived Power Weapon" || weapon.Properties.BaseInfo.InstanceID != "pow-inst-a" {
		t.Fatalf("expected performance.Weapons[401] enriched from archived snap-a, got %+v", weapon)
	}
}

type deadlineCompRankReader struct {
	remaining time.Duration
	hasLimit  bool
}

func (r *deadlineCompRankReader) GetCompetitiveRank(ctx context.Context, _, _ int64, _ string) (domain.CompRankSnapshot, bool, error) {
	deadline, ok := ctx.Deadline()
	r.hasLimit = ok
	if ok {
		r.remaining = time.Until(deadline)
	}
	return domain.CompRankSnapshot{}, false, nil
}

func TestTickWorkflowWithAutoCompRankTimeout(t *testing.T) {
	ranks := &deadlineCompRankReader{}
	const customTimeout = 2 * time.Second
	wf := NewTickWorkflow(
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
		ranks,
		nil, nil, nil, nil,
		WithAutoCompRankTimeout(customTimeout),
		WithAutoCompRankTimeout(-time.Second),
	)
	runner := newTickRunner(wf, Options{})
	if _, err := runner.fetchCompRank(t.Context(), "char-1", tickMembership{primaryID: 1234, membershipType: 3}); err != nil {
		t.Fatal(err)
	}
	if !ranks.hasLimit || ranks.remaining <= customTimeout-500*time.Millisecond || ranks.remaining > customTimeout {
		t.Fatalf("expected auto comp rank deadline near %v, got hasLimit=%t remaining=%v", customTimeout, ranks.hasLimit, ranks.remaining)
	}
}
