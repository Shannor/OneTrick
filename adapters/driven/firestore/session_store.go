package firestore

import (
	"cmp"
	"context"
	"fmt"
	"oneTrick/core/domain"
	corefireteam "oneTrick/core/fireteam"
	coresession "oneTrick/core/session"
	coreticker "oneTrick/core/ticker"
	"oneTrick/ptr"
	"oneTrick/set"
	"oneTrick/utils"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	sessionsCollection    = "sessions"
	firestoreInBatchLimit = 30
)

type SessionStore struct {
	db *firestore.Client
}

var (
	_ corefireteam.SessionStore         = (*SessionStore)(nil)
	_ coresession.Store                 = (*SessionStore)(nil)
	_ coresession.CompletionStore       = (*SessionStore)(nil)
	_ coresession.CompFinalizationStore = (*SessionStore)(nil)
	_ coresession.MaintenanceStore      = (*SessionStore)(nil)
	_ coreticker.SessionTickStore       = (*SessionStore)(nil)
	_ coreticker.SessionMaintenanceStore = (*SessionStore)(nil)
)

func NewSessionStore(db *firestore.Client) *SessionStore {
	return &SessionStore{db: db}
}

type activeSessionProjectionDoc struct {
	ID           string    `firestore:"id"`
	UserID       string    `firestore:"userId"`
	CharacterID  string    `firestore:"characterId"`
	StartedAt    time.Time `firestore:"startedAt"`
	CompTracking *struct {
		Enabled bool `firestore:"enabled"`
	} `firestore:"compTracking"`
}

type auditFieldDoc struct {
	ID       string `firestore:"id"`
	Username string `firestore:"username"`
}

type compRankSnapshotDoc struct {
	DivisionName *string    `firestore:"divisionName"`
	Icon         *string    `firestore:"icon"`
	Points       int        `firestore:"points"`
	RecordedAt   *time.Time `firestore:"recordedAt"`
	StepIndex    *int       `firestore:"stepIndex"`
}

type compTrackingDoc struct {
	AutoTriggered bool                 `firestore:"autoTriggered,omitempty"`
	Enabled       bool                 `firestore:"enabled"`
	End           *compRankSnapshotDoc `firestore:"end"`
	PointDelta    *int                 `firestore:"pointDelta"`
	Start         *compRankSnapshotDoc `firestore:"start"`
}

type sessionWeaponSummaryDoc struct {
	Icon           *string `firestore:"icon"`
	Kills          *int    `firestore:"kills"`
	Name           *string `firestore:"name"`
	PrecisionKills *int    `firestore:"precisionKills,omitempty"`
	TierType       int32   `firestore:"tierType,omitempty"`
	TierTypeName   string  `firestore:"tierTypeName,omitempty"`
}

type companionInstanceDoc struct {
	CharacterID   string  `firestore:"characterId"`
	Class         *string `firestore:"class,omitempty"`
	EmblemURL     *string `firestore:"emblemUrl,omitempty"`
	SessionID     string  `firestore:"sessionId"`
	SharedMatches int     `firestore:"sharedMatches"`
}

type sessionCompanionDoc struct {
	DisplayName   string                 `firestore:"displayName"`
	Losses        int                    `firestore:"losses"`
	Sessions      []companionInstanceDoc `firestore:"sessions"`
	SharedMatches int                    `firestore:"sharedMatches"`
	UserID        string                 `firestore:"userId"`
	Wins          int                    `firestore:"wins"`
}

type sessionSummaryDoc struct {
	Assists      *int                       `firestore:"assists"`
	Companions   *[]sessionCompanionDoc     `firestore:"companions"`
	Deaths       *int                       `firestore:"deaths"`
	KDRatio      *float64                   `firestore:"kdRatio"`
	KDARatio     *float64                   `firestore:"kdaRatio"`
	Kills        *int                       `firestore:"kills"`
	Losses       *int                       `firestore:"losses"`
	ModesPlayed  *[]string                  `firestore:"modesPlayed"`
	TopWeapons   *[]sessionWeaponSummaryDoc `firestore:"topWeapons"`
	TotalMatches *int                       `firestore:"totalMatches"`
	WinRate      *float64                   `firestore:"winRate"`
	Wins         *int                       `firestore:"wins"`
	WeaponKills  *int                       `firestore:"weaponKills,omitempty"`
}

type stagedHandoverDoc struct {
	CharacterID            string     `firestore:"characterId"`
	DetectedAt             time.Time  `firestore:"detectedAt"`
	TargetSessionID        string     `firestore:"targetSessionId,omitempty"`
	LastSnapshotID         string     `firestore:"lastSnapshotId,omitempty"`
	LastSnapshotHash       string     `firestore:"lastSnapshotHash,omitempty"`
	LastSnapshotRecordedAt *time.Time `firestore:"lastSnapshotRecordedAt,omitempty"`
}

type sessionDoc struct {
	AggregateIDs           []string           `firestore:"aggregateIds"`
	CharacterID            string             `firestore:"characterId"`
	CompTracking           *compTrackingDoc   `firestore:"compTracking"`
	CompletedAt            *time.Time         `firestore:"completedAt"`
	CompletedBy            *auditFieldDoc     `firestore:"completedBy"`
	Description            *string            `firestore:"description"`
	ID                     string             `firestore:"id"`
	LastSeenActivityID     *string            `firestore:"lastSeenActivityId"`
	LastSeenTimestamp      *time.Time         `firestore:"lastSeenTimestamp"`
	Name                   *string            `firestore:"name"`
	StartedAt              time.Time          `firestore:"startedAt"`
	StartedBy              *auditFieldDoc     `firestore:"startedBy"`
	Status                 *string            `firestore:"status"`
	Summary                *sessionSummaryDoc `firestore:"sessionSummary"`
	UserID                 string             `firestore:"userId"`
	UpdatedAt              *time.Time         `firestore:"updatedAt,omitempty"`
	LastSnapshotID         string             `firestore:"lastSnapshotId,omitempty"`
	LastSnapshotHash       string             `firestore:"lastSnapshotHash,omitempty"`
	LastSnapshotRecordedAt *time.Time         `firestore:"lastSnapshotRecordedAt,omitempty"`
	StagedHandover         *stagedHandoverDoc `firestore:"stagedHandover,omitempty"`
}

func (s *SessionStore) Get(ctx context.Context, sessionID string) (domain.Session, error) {
	if s.db == nil || sessionID == "" {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	doc, err := s.db.Collection(sessionsCollection).Doc(sessionID).Get(ctx)
	if err != nil {
		return domain.Session{}, mapSessionNotFound(err)
	}
	return decodeSessionSnapshot(doc)
}

func (s *SessionStore) GetSessionByID(ctx context.Context, sessionID string) (domain.Session, error) {
	return s.Get(ctx, sessionID)
}

func (s *SessionStore) EnableCompTrackingIfInactive(ctx context.Context, sessionID string, tracking domain.CompTracking) (domain.Session, bool, error) {
	return s.enableCompTracking(ctx, sessionID, domain.SessionKey{}, tracking, time.Time{}, time.Time{}, nil)
}

func (s *SessionStore) EnableCompTrackingForActiveSession(ctx context.Context, sessionID string, key domain.SessionKey, tracking domain.CompTracking) (domain.Session, bool, error) {
	return s.enableCompTracking(ctx, sessionID, key, tracking, time.Time{}, time.Time{}, nil)
}

// EnableCompTrackingAuto records the linked matches and the automatic baseline together.
func (s *SessionStore) EnableCompTrackingAuto(ctx context.Context, sessionID string, start *domain.CompRankSnapshot, matchPeriod, completedSince time.Time, aggregateIDs []string) (domain.Session, bool, error) {
	tracking := domain.CompTracking{Enabled: true, AutoTriggered: true, Start: start}
	return s.enableCompTracking(ctx, sessionID, domain.SessionKey{}, tracking, matchPeriod, completedSince, aggregateIDs)
}

func (s *SessionStore) enableCompTracking(ctx context.Context, sessionID string, expectedKey domain.SessionKey, tracking domain.CompTracking, matchPeriod, completedSince time.Time, aggregateIDs []string) (domain.Session, bool, error) {
	if s.db == nil || sessionID == "" {
		return domain.Session{}, false, domain.ErrSessionNotFound
	}
	ref := s.db.Collection(sessionsCollection).Doc(sessionID)
	var persisted domain.Session
	var enabled bool
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		enabled = false
		ses, err := s.readCompTrackingSession(tx, ref, expectedKey)
		if err != nil {
			return err
		}
		if !ses.AllowsCompActivation(matchPeriod, completedSince) {
			return corefireteam.ErrSessionNotActive
		}
		persisted = ses
		var updates []firestore.Update
		if !ses.TracksComp() {
			updated := tracking
			if ses.IsCompleted() && updated.Start != nil {
				updated.End = updated.Start
				updated.PointDelta = new(0)
			}
			updates = append(updates, firestore.Update{Path: "compTracking", Value: toCompTrackingDoc(&updated)})
			persisted.CompTracking = &updated
			enabled = true
		}
		if len(aggregateIDs) > 0 {
			updates = append(updates, firestore.Update{
				Path: "aggregateIds", Value: firestore.ArrayUnion(toAnySlice(aggregateIDs)...),
			})
			persisted.AggregateIDs = utils.UnionNonZero(ses.AggregateIDs, aggregateIDs)
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Update(ref, updates)
	})
	if err != nil {
		return domain.Session{}, false, fmt.Errorf("failed to enable comp tracking: %w", err)
	}
	return persisted, enabled, nil
}

// readCompTrackingSession checks the current pending session for the expected
// owner and Guardian inside the same transaction that enables tracking.
func (s *SessionStore) readCompTrackingSession(tx *firestore.Transaction, ref *firestore.DocumentRef, expectedKey domain.SessionKey) (domain.Session, error) {
	if expectedKey == (domain.SessionKey{}) {
		doc, err := tx.Get(ref)
		if err != nil {
			return domain.Session{}, mapSessionNotFound(err)
		}
		return decodeSessionSnapshot(doc)
	}

	query := s.db.Collection(sessionsCollection).
		Where("userId", "in", []string{expectedKey.UserID}).
		Where("status", "==", string(domain.SessionStatusPending))
	docs, err := tx.Documents(query).GetAll()
	if err != nil {
		return domain.Session{}, err
	}
	var active domain.Session
	for _, doc := range docs {
		ses, err := decodeSessionSnapshot(doc)
		if err != nil {
			return domain.Session{}, err
		}
		ses.ID = doc.Ref.ID
		if ses.Key() == expectedKey && ses.IsPending() && (active.ID == "" || ses.IsNewerThan(active)) {
			active = ses
		}
	}
	if active.ID != ref.ID {
		return domain.Session{}, corefireteam.ErrSessionNotActive
	}
	return active, nil
}

func (s *SessionStore) GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error) {
	if s.db == nil || sessionID == "" {
		return domain.SessionWithMeta{}, domain.ErrSessionNotFound
	}
	doc, err := s.db.Collection(sessionsCollection).Doc(sessionID).Get(ctx)
	if err != nil {
		return domain.SessionWithMeta{}, mapSessionNotFound(err)
	}
	return decodeSessionWithMeta(doc)
}

func (s *SessionStore) List(ctx context.Context, filter coresession.ListFilter) ([]domain.Session, error) {
	if s.db == nil {
		return []domain.Session{}, nil
	}
	query := s.db.Collection(sessionsCollection).Query
	if filter.UserID != "" {
		query = query.Where("userId", "==", filter.UserID)
	}
	if filter.CharacterID != "" {
		query = query.Where("characterId", "==", filter.CharacterID)
	}
	if filter.Status != "" {
		query = query.Where("status", "==", string(filter.Status))
	}
	query = query.OrderBy("startedAt", firestore.Desc)
	if filter.Offset > 0 {
		query = query.Offset(filter.Offset)
	}
	if filter.Limit > 0 {
		query = query.Limit(filter.Limit)
	}

	docs, err := query.Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("failed to query sessions: %w", err)
	}
	return decodeSessionSnapshots(docs)
}

func (s *SessionStore) ListCompletedInWindow(ctx context.Context, since, until time.Time) ([]domain.Session, error) {
	if s.db == nil {
		return []domain.Session{}, nil
	}
	docs, err := s.db.Collection(sessionsCollection).
		Where("status", "==", string(domain.SessionStatusComplete)).
		Where("completedAt", ">=", since).
		Where("completedAt", "<=", until).
		Documents(ctx).
		GetAll()
	if err != nil {
		return nil, fmt.Errorf("failed to query completed sessions in cleanup window: %w", err)
	}
	return decodeSessionSnapshots(docs)
}

func (s *SessionStore) GetTickCandidates(ctx context.Context, completedSince time.Time) ([]domain.SessionWithMeta, error) {
	if s.db == nil {
		return []domain.SessionWithMeta{}, nil
	}
	orFilter := firestore.OrFilter{
		Filters: []firestore.EntityFilter{
			firestore.PropertyFilter{
				Path:     "status",
				Operator: "==",
				Value:    string(domain.SessionStatusPending),
			},
			firestore.PropertyFilter{
				Path:     "completedAt",
				Operator: ">=",
				Value:    completedSince,
			},
		},
	}

	docs, err := s.db.Collection(sessionsCollection).
		WhereEntity(orFilter).
		Documents(ctx).
		GetAll()
	if err != nil {
		return nil, err
	}

	candidates := make([]domain.SessionWithMeta, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		cand, err := decodeSessionWithMeta(doc)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, cand)
	}
	return candidates, nil
}

func (s *SessionStore) GetActiveByUserIDs(ctx context.Context, userIDs []string) ([]domain.ActiveSession, error) {
	if s.db == nil || len(userIDs) == 0 {
		return []domain.ActiveSession{}, nil
	}

	results := make([]domain.ActiveSession, 0, len(userIDs))
	for _, chunk := range utils.Chunk(userIDs, firestoreInBatchLimit) {
		docs, err := s.db.Collection(sessionsCollection).
			Where("userId", "in", chunk).
			Where("status", "==", string(domain.SessionStatusPending)).
			Select("id", "userId", "characterId", "startedAt", "compTracking.enabled").
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, fmt.Errorf("failed to query active sessions for users: %w", err)
		}
		for _, doc := range docs {
			var projected activeSessionProjectionDoc
			if err := doc.DataTo(&projected); err != nil {
				return nil, fmt.Errorf("failed to parse active session %s: %w", doc.Ref.ID, err)
			}
			sessionID := projected.ID
			if sessionID == "" {
				sessionID = doc.Ref.ID
			}
			results = append(results, domain.ActiveSession{
				SessionID:   sessionID,
				UserID:      projected.UserID,
				CharacterID: projected.CharacterID,
				StartedAt:   projected.StartedAt,
				TrackComp:   projected.CompTracking != nil && projected.CompTracking.Enabled,
			})
		}
	}
	return results, nil
}

func (s *SessionStore) GetActiveSessionsByUserIDs(ctx context.Context, userIDs []string) ([]domain.Session, error) {
	if s.db == nil || len(userIDs) == 0 {
		return []domain.Session{}, nil
	}

	results := make([]domain.Session, 0, len(userIDs))
	for _, chunk := range utils.Chunk(userIDs, firestoreInBatchLimit) {
		docs, err := s.db.Collection(sessionsCollection).
			Where("userId", "in", chunk).
			Where("status", "==", string(domain.SessionStatusPending)).
			Documents(ctx).
			GetAll()
		if err != nil {
			return nil, fmt.Errorf("failed to query active session docs for users: %w", err)
		}
		decoded, err := decodeSessionSnapshots(docs)
		if err != nil {
			return nil, err
		}
		results = append(results, decoded...)
	}
	return results, nil
}

func (s *SessionStore) CreateSessionsIfInactive(
	ctx context.Context,
	sessions []domain.Session,
) ([]corefireteam.CreateSessionResult, error) {
	if len(sessions) == 0 {
		return []corefireteam.CreateSessionResult{}, nil
	}
	if s.db == nil {
		return nil, fmt.Errorf("firestore client not configured")
	}

	userIDSet := set.NewOrdered[string]()
	for _, ses := range sessions {
		if ses.UserID != "" {
			userIDSet.Add(ses.UserID)
		}
	}
	userIDs := userIDSet.ToSlice()

	var results []corefireteam.CreateSessionResult
	err := s.db.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		activeByPair := make(map[domain.SessionKey]domain.Session, len(sessions))
		for _, chunk := range utils.Chunk(userIDs, firestoreInBatchLimit) {
			q := s.db.Collection(sessionsCollection).
				Where("userId", "in", chunk).
				Where("status", "==", string(domain.SessionStatusPending))
			docs, err := tx.Documents(q).GetAll()
			if err != nil {
				// Return raw gRPC error so Firestore's RunTransaction retries codes.Aborted.
				return err
			}
			for _, doc := range docs {
				ses, err := decodeSessionSnapshot(doc)
				if err != nil {
					return err
				}
				key := ses.Key()
				if prev, exists := activeByPair[key]; exists && !ses.IsNewerThan(prev) {
					continue
				}
				activeByPair[key] = ses
			}
		}

		txResults := make([]corefireteam.CreateSessionResult, len(sessions))
		createdInTx := make(map[domain.SessionKey]domain.Session, len(sessions))
		for i, ses := range sessions {
			key := ses.Key()
			if existing, active := activeByPair[key]; active {
				txResults[i] = corefireteam.CreateSessionResult{Session: existing, Created: false}
				continue
			}
			if existing, dup := createdInTx[key]; dup {
				txResults[i] = corefireteam.CreateSessionResult{Session: existing, Created: false}
				continue
			}
			ref := s.db.Collection(sessionsCollection).NewDoc()
			ses.ID = ref.ID
			if ses.AggregateIDs == nil {
				ses.AggregateIDs = make([]string, 0)
			}
			if err := tx.Set(ref, toSessionDoc(ses)); err != nil {
				return err
			}
			createdInTx[key] = ses
			txResults[i] = corefireteam.CreateSessionResult{Session: ses, Created: true}
		}

		results = txResults
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create sessions in transaction: %w", err)
	}
	return results, nil
}

func (s *SessionStore) PrepareHandoverTarget(
	ctx context.Context,
	input coreticker.PrepareHandoverTargetInput,
) (coreticker.PrepareHandoverTargetResult, error) {
	if s.db == nil {
		return coreticker.PrepareHandoverTargetResult{}, fmt.Errorf("firestore client not configured")
	}
	if input.SourceSessionID == "" || input.TargetDraft.UserID == "" || input.TargetDraft.CharacterID == "" {
		return coreticker.PrepareHandoverTargetResult{}, fmt.Errorf("handover target requires sourceSessionId, userId, and characterId")
	}

	sourceRef := s.db.Collection(sessionsCollection).Doc(input.SourceSessionID)
	var res coreticker.PrepareHandoverTargetResult
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		res = coreticker.PrepareHandoverTargetResult{}

		sourceSnap, err := tx.Get(sourceRef)
		if status.Code(err) == codes.NotFound {
			res = coreticker.PrepareHandoverTargetResult{
				Status: coreticker.HandoverTargetSourceInactive,
			}
			return nil
		}
		if err != nil {
			return err
		}
		sourceMeta, err := decodeSessionWithMeta(sourceSnap)
		if err != nil {
			return err
		}
		if !sourceMeta.Session.IsPending() {
			if sourceMeta.StagedHandover != nil {
				if err := tx.Update(sourceRef, []firestore.Update{
					{Path: "stagedHandover", Value: firestore.Delete},
				}); err != nil {
					return err
				}
			}
			res = coreticker.PrepareHandoverTargetResult{
				Status: coreticker.HandoverTargetSourceInactive,
				Source: sourceMeta.Session,
			}
			return nil
		}
		if sourceMeta.StagedHandover != nil &&
			input.ExpectedStagedCharacter != "" &&
			sourceMeta.StagedHandover.CharacterID != "" &&
			sourceMeta.StagedHandover.CharacterID != input.ExpectedStagedCharacter {
			res = coreticker.PrepareHandoverTargetResult{
				Status: coreticker.HandoverTargetSourceInactive,
				Source: sourceMeta.Session,
			}
			return nil
		}

		var savedTargetID string
		if sourceMeta.StagedHandover != nil {
			savedTargetID = sourceMeta.StagedHandover.TargetSessionID
		}
		if savedTargetID != "" {
			targetRef := s.db.Collection(sessionsCollection).Doc(savedTargetID)
			targetSnap, targetErr := tx.Get(targetRef)
			if targetErr != nil && status.Code(targetErr) != codes.NotFound {
				return targetErr
			}
			if targetErr == nil && targetSnap.Exists() {
				existingTarget, decErr := decodeSessionSnapshot(targetSnap)
				if decErr != nil {
					return decErr
				}
				if existingTarget.Key() == input.TargetDraft.Key() &&
					(existingTarget.IsPending() || len(existingTarget.AggregateIDs) > 0) {
					res = coreticker.PrepareHandoverTargetResult{
						Status: coreticker.HandoverTargetResumed,
						Target: existingTarget,
						Source: sourceMeta.Session,
					}
					return nil
				}
			}
		}

		q := s.db.Collection(sessionsCollection).
			Where("userId", "in", []string{input.TargetDraft.UserID}).
			Where("status", "==", string(domain.SessionStatusPending))
		docs, err := tx.Documents(q).GetAll()
		if err != nil {
			return err
		}
		var existing domain.Session
		for _, doc := range docs {
			cur, err := decodeSessionSnapshot(doc)
			if err != nil {
				return err
			}
			if cur.ID == input.SourceSessionID || cur.Key() != input.TargetDraft.Key() || !cur.IsPending() {
				continue
			}
			if existing.ID == "" || cur.IsNewerThan(existing) {
				existing = cur
			}
		}
		if existing.ID != "" {
			if savedTargetID != "" && existing.ID == savedTargetID {
				res = coreticker.PrepareHandoverTargetResult{
					Status: coreticker.HandoverTargetResumed,
					Target: existing,
					Source: sourceMeta.Session,
				}
				return nil
			}
			if sourceMeta.StagedHandover != nil {
				if err := tx.Update(sourceRef, []firestore.Update{
					{Path: "stagedHandover", Value: firestore.Delete},
				}); err != nil {
					return err
				}
			}
			res = coreticker.PrepareHandoverTargetResult{
				Status: coreticker.HandoverTargetAlreadyActive,
				Target: existing,
				Source: sourceMeta.Session,
			}
			return nil
		}

		ref := s.db.Collection(sessionsCollection).NewDoc()
		candidate := input.TargetDraft
		candidate.ID = ref.ID
		if candidate.AggregateIDs == nil {
			candidate.AggregateIDs = make([]string, 0)
		}
		doc := toSessionDoc(candidate)
		if input.InitialSnapshot != nil && input.InitialSnapshot.SnapshotID != "" {
			doc.LastSnapshotID = input.InitialSnapshot.SnapshotID
			doc.LastSnapshotHash = input.InitialSnapshot.SnapshotHash
			if !input.InitialSnapshot.RecordedAt.IsZero() {
				doc.LastSnapshotRecordedAt = new(input.InitialSnapshot.RecordedAt)
			}
		}
		if err := tx.Set(ref, doc); err != nil {
			return err
		}

		var staged domain.StagedHandover
		if sourceMeta.StagedHandover != nil {
			staged = *sourceMeta.StagedHandover
		}
		staged.CharacterID = cmp.Or(staged.CharacterID, input.ExpectedStagedCharacter, candidate.CharacterID)
		if staged.DetectedAt.IsZero() {
			staged.DetectedAt = candidate.StartedAt
		}
		if staged.LastSnapshotID == "" && input.InitialSnapshot != nil && input.InitialSnapshot.SnapshotID != "" {
			staged.LastSnapshotID = input.InitialSnapshot.SnapshotID
			staged.LastSnapshotHash = input.InitialSnapshot.SnapshotHash
			staged.LastSnapshotRecordedAt = input.InitialSnapshot.RecordedAt
		}
		staged.TargetSessionID = candidate.ID
		if err := tx.Update(sourceRef, []firestore.Update{
			{Path: "stagedHandover", Value: toStagedHandoverDoc(&staged)},
		}); err != nil {
			return err
		}

		res = coreticker.PrepareHandoverTargetResult{
			Status: coreticker.HandoverTargetCreated,
			Target: candidate,
			Source: sourceMeta.Session,
		}
		return nil
	})
	if err != nil {
		return coreticker.PrepareHandoverTargetResult{}, fmt.Errorf("failed to prepare handover target session in transaction: %w", err)
	}
	return res, nil
}

func (s *SessionStore) FinalizeHandoverSource(
	ctx context.Context,
	input coreticker.FinalizeHandoverSourceInput,
) (coreticker.FinalizeHandoverSourceResult, error) {
	if s.db == nil || input.SourceSessionID == "" {
		return coreticker.FinalizeHandoverSourceResult{}, domain.ErrSessionNotFound
	}

	sourceRef := s.db.Collection(sessionsCollection).Doc(input.SourceSessionID)
	var res coreticker.FinalizeHandoverSourceResult
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		res = coreticker.FinalizeHandoverSourceResult{}

		doc, err := tx.Get(sourceRef)
		if status.Code(err) == codes.NotFound {
			res = coreticker.FinalizeHandoverSourceResult{
				Outcome: coreticker.HandoverSourceMissing,
			}
			return nil
		}
		if err != nil {
			return err
		}
		meta, err := decodeSessionWithMeta(doc)
		if err != nil {
			return err
		}
		live := meta.Session
		if !live.IsPending() {
			if meta.StagedHandover != nil {
				if err := tx.Update(sourceRef, []firestore.Update{
					{Path: "stagedHandover", Value: firestore.Delete},
				}); err != nil {
					return err
				}
			}
			res = coreticker.FinalizeHandoverSourceResult{
				Outcome: coreticker.HandoverSourceAlreadyComplete,
				Session: live,
			}
			return nil
		}
		if meta.StagedHandover != nil {
			if input.ExpectedCharacterID != "" &&
				meta.StagedHandover.CharacterID != "" &&
				meta.StagedHandover.CharacterID != input.ExpectedCharacterID {
				return fmt.Errorf("source session %s staged handover character changed concurrently", input.SourceSessionID)
			}
			if input.TargetSessionID != "" &&
				meta.StagedHandover.TargetSessionID != "" &&
				meta.StagedHandover.TargetSessionID != input.TargetSessionID {
				return fmt.Errorf("source session %s staged handover target changed concurrently", input.SourceSessionID)
			}
		}

		if len(live.AggregateIDs) == 0 {
			if err := tx.Delete(sourceRef); err != nil {
				return err
			}
			res = coreticker.FinalizeHandoverSourceResult{
				Outcome: coreticker.HandoverSourceDeleted,
				Session: live,
			}
			return nil
		}

		completedAt := input.CompletedAt
		if completedAt.IsZero() || completedAt.Before(live.StartedAt) {
			completedAt = live.StartedAt
		}
		completedBy := input.CompletedBy
		updates := make([]firestore.Update, 0, 6)
		updates = append(updates,
			firestore.Update{Path: "completedBy", Value: toAuditFieldDoc(&completedBy)},
			firestore.Update{Path: "status", Value: string(domain.SessionStatusComplete)},
			firestore.Update{Path: "completedAt", Value: completedAt},
			firestore.Update{Path: "updatedAt", Value: completedAt},
			firestore.Update{Path: "stagedHandover", Value: firestore.Delete},
		)

		completed, _ := live.Complete(completedAt)
		completed.CompletedBy = &completedBy
		summaryNeedsUpdate := false
		if input.Summary != nil && input.ExpectedSummaryMatches == len(live.AggregateIDs) {
			updates = append(updates, firestore.Update{
				Path:  "sessionSummary",
				Value: toSessionSummaryDoc(input.Summary),
			})
			completed.Summary = new(*input.Summary)
		} else {
			summaryNeedsUpdate = true
		}
		if err := tx.Update(sourceRef, updates); err != nil {
			return err
		}

		res = coreticker.FinalizeHandoverSourceResult{
			Outcome:            coreticker.HandoverSourceCompleted,
			Session:            completed,
			SummaryNeedsUpdate: summaryNeedsUpdate,
		}
		return nil
	})
	if err != nil {
		return coreticker.FinalizeHandoverSourceResult{}, fmt.Errorf("failed to finalize handover source session %s: %w", input.SourceSessionID, err)
	}
	return res, nil
}

func (s *SessionStore) SetStagedHandover(ctx context.Context, sessionID string, staged *domain.StagedHandover) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	ref := s.db.Collection(sessionsCollection).Doc(sessionID)
	if staged == nil {
		_, err := ref.Update(ctx, []firestore.Update{
			{Path: "stagedHandover", Value: firestore.Delete},
		})
		return mapSessionNotFound(err)
	}
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil {
			return err
		}
		meta, err := decodeSessionWithMeta(doc)
		if err != nil {
			return err
		}
		if !meta.Session.IsPending() {
			if meta.StagedHandover != nil {
				return tx.Update(ref, []firestore.Update{
					{Path: "stagedHandover", Value: firestore.Delete},
				})
			}
			return nil
		}
		next := *staged
		if next.TargetSessionID == "" && meta.StagedHandover != nil && meta.StagedHandover.CharacterID == next.CharacterID {
			next.TargetSessionID = meta.StagedHandover.TargetSessionID
		}
		return tx.Update(ref, []firestore.Update{
			{Path: "stagedHandover", Value: toStagedHandoverDoc(&next)},
		})
	})
	return mapSessionNotFound(err)
}

func (s *SessionStore) UpdateMetadata(ctx context.Context, sessionID string, input coresession.UpdateInput) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	updates := make([]firestore.Update, 0, 2)
	if input.Name != "" {
		updates = append(updates, firestore.Update{
			Path:  "name",
			Value: input.Name,
		})
	}
	if input.HasDescription {
		if input.Description == "" {
			updates = append(updates, firestore.Update{
				Path:  "description",
				Value: firestore.Delete,
			})
		} else {
			updates = append(updates, firestore.Update{
				Path:  "description",
				Value: input.Description,
			})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	if _, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, updates); err != nil {
		return mapSessionNotFound(err)
	}
	return nil
}

func (s *SessionStore) Complete(ctx context.Context, sessionID string, completedAt time.Time) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, []firestore.Update{
		{
			Path:  "completedAt",
			Value: completedAt,
		},
		{
			Path:  "status",
			Value: string(domain.SessionStatusComplete),
		},
		{
			Path:  "stagedHandover",
			Value: firestore.Delete,
		},
	})
	return mapSessionNotFound(err)
}

func (s *SessionStore) EndSession(ctx context.Context, sessionID string, completedBy domain.AuditField, completedAt time.Time, summary *domain.SessionSummary) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	updates := make([]firestore.Update, 0, 6)
	updates = append(updates,
		firestore.Update{
			Path:  "completedBy",
			Value: toAuditFieldDoc(&completedBy),
		},
		firestore.Update{
			Path:  "status",
			Value: string(domain.SessionStatusComplete),
		},
		firestore.Update{
			Path:  "completedAt",
			Value: completedAt,
		},
		firestore.Update{
			Path:  "updatedAt",
			Value: completedAt,
		},
		firestore.Update{
			Path:  "stagedHandover",
			Value: firestore.Delete,
		},
	)
	if summary != nil {
		updates = append(updates, firestore.Update{
			Path:  "sessionSummary",
			Value: toSessionSummaryDoc(summary),
		})
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, updates)
	return mapSessionNotFound(err)
}

func (s *SessionStore) UpdateSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error {
	return s.updateSummary(ctx, sessionID, summary, updatedAt)
}

func (s *SessionStore) UpdateSummaryIfUnchanged(ctx context.Context, sessionID string, summary *domain.SessionSummary, revision, updatedAt time.Time) error {
	err := s.updateSummary(ctx, sessionID, summary, updatedAt, firestore.LastUpdateTime(revision))
	if status.Code(err) == codes.FailedPrecondition {
		return coresession.ErrSessionSummaryStale
	}
	return err
}

func (s *SessionStore) updateSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time, preconditions ...firestore.Precondition) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, []firestore.Update{
		{
			Path:  "sessionSummary",
			Value: toSessionSummaryDoc(summary),
		},
		{
			Path:  "updatedAt",
			Value: updatedAt,
		},
	}, preconditions...)
	return mapSessionNotFound(err)
}

func (s *SessionStore) UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	updates := make([]firestore.Update, 0, 2)
	updates = append(updates, firestore.Update{
		Path:  "compTracking.end",
		Value: toCompRankSnapshotDoc(&end),
	})
	if pointDelta != nil {
		updates = append(updates, firestore.Update{
			Path:  "compTracking.pointDelta",
			Value: *pointDelta,
		})
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, updates)
	return mapSessionNotFound(err)
}

func (s *SessionStore) SetLastActivity(ctx context.Context, sessionID, activityID string, seenAt time.Time) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, []firestore.Update{
		{
			Path:  "lastSeenActivityId",
			Value: activityID,
		},
		{
			Path:  "lastSeenTimestamp",
			Value: seenAt,
		},
		{
			Path:  "updatedAt",
			Value: seenAt,
		},
	})
	return mapSessionNotFound(err)
}

func (s *SessionStore) TouchLastSeen(ctx context.Context, sessionID string, seenAt time.Time) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, []firestore.Update{
		{
			Path:  "lastSeenTimestamp",
			Value: seenAt,
		},
		{
			Path:  "updatedAt",
			Value: seenAt,
		},
	})
	return mapSessionNotFound(err)
}

// SetInitialSnapshot leaves a check-in from a concurrent tick or completion intact.
func (s *SessionStore) SetInitialSnapshot(ctx context.Context, sessionID string, capture domain.SessionCheckInResult) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	ref := s.db.Collection(sessionsCollection).Doc(sessionID)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil {
			return err
		}
		var session sessionDoc
		if err := doc.DataTo(&session); err != nil {
			return err
		}
		if session.LastSnapshotID != "" || session.Status == nil || *session.Status != string(domain.SessionStatusPending) {
			return nil
		}
		return tx.Update(ref, sessionSnapshotUpdates(capture.SnapshotID, capture.SnapshotHash, capture.RecordedAt))
	})
	return mapSessionNotFound(err)
}

func (s *SessionStore) SetLastSnapshot(ctx context.Context, sessionID, snapshotID, snapshotHash string, recordedAt time.Time) error {
	if s.db == nil || sessionID == "" {
		return domain.ErrSessionNotFound
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, sessionSnapshotUpdates(snapshotID, snapshotHash, recordedAt))
	return mapSessionNotFound(err)
}

func sessionSnapshotUpdates(snapshotID, snapshotHash string, recordedAt time.Time) []firestore.Update {
	return []firestore.Update{
		{Path: "lastSnapshotId", Value: snapshotID},
		{Path: "lastSnapshotHash", Value: snapshotHash},
		{Path: "lastSnapshotRecordedAt", Value: recordedAt},
	}
}

func (s *SessionStore) Delete(ctx context.Context, sessionID string) error {
	if s.db == nil || sessionID == "" {
		return nil
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Delete(ctx)
	return err
}

func (s *SessionStore) AddAggregateIDs(ctx context.Context, sessionID string, aggregateIDs []string) error {
	if s.db == nil || sessionID == "" || len(aggregateIDs) == 0 {
		return nil
	}
	_, err := s.db.Collection(sessionsCollection).Doc(sessionID).Update(ctx, []firestore.Update{
		{
			Path:  "aggregateIds",
			Value: firestore.ArrayUnion(toAnySlice(aggregateIDs)...),
		},
	})
	return mapSessionNotFound(err)
}

func mapSessionNotFound(err error) error {
	if err == nil {
		return nil
	}
	if status.Code(err) == codes.NotFound {
		return domain.ErrSessionNotFound
	}
	return err
}

func decodeSessionSnapshots(docs []*firestore.DocumentSnapshot) ([]domain.Session, error) {
	results := make([]domain.Session, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		ses, err := decodeSessionSnapshot(doc)
		if err != nil {
			return nil, err
		}
		results = append(results, ses)
	}
	return results, nil
}

func decodeSessionSnapshot(doc *firestore.DocumentSnapshot) (domain.Session, error) {
	var raw sessionDoc
	if err := doc.DataTo(&raw); err != nil {
		return domain.Session{}, fmt.Errorf("failed to parse session %s: %w", doc.Ref.ID, err)
	}
	if raw.ID == "" {
		raw.ID = doc.Ref.ID
	}
	return fromSessionDoc(raw), nil
}

func decodeSessionWithMeta(doc *firestore.DocumentSnapshot) (domain.SessionWithMeta, error) {
	var raw sessionDoc
	if err := doc.DataTo(&raw); err != nil {
		return domain.SessionWithMeta{}, fmt.Errorf("failed to parse session %s: %w", doc.Ref.ID, err)
	}
	if raw.ID == "" {
		raw.ID = doc.Ref.ID
	}
	meta := fromSessionWithMetaDoc(raw)
	meta.Revision = doc.UpdateTime
	return meta, nil
}

func toSessionDoc(ses domain.Session) sessionDoc {
	aggs := ses.AggregateIDs
	if aggs == nil {
		aggs = make([]string, 0)
	}
	doc := sessionDoc{
		AggregateIDs:       aggs,
		CharacterID:        ses.CharacterID,
		CompTracking:       toCompTrackingDoc(ses.CompTracking),
		CompletedAt:        ses.CompletedAt,
		CompletedBy:        toAuditFieldDoc(ses.CompletedBy),
		Description:        ptr.NonEmpty(ses.Description),
		ID:                 ses.ID,
		LastSeenActivityID: ptr.NonEmpty(ses.LastSeenActivityID),
		LastSeenTimestamp:  ses.LastSeenTimestamp,
		Name:               ptr.NonEmpty(ses.Name),
		StartedAt:          ses.StartedAt,
		StartedBy:          toAuditFieldDoc(ses.StartedBy),
		Summary:            toSessionSummaryDoc(ses.Summary),
		UserID:             ses.UserID,
	}
	if ses.Status != "" {
		st := string(ses.Status)
		doc.Status = &st
	}
	return doc
}

func fromSessionDoc(doc sessionDoc) domain.Session {
	aggs := doc.AggregateIDs
	if aggs == nil {
		aggs = make([]string, 0)
	}
	var st domain.SessionStatus
	if doc.Status != nil {
		st = domain.SessionStatus(*doc.Status)
	}
	return domain.Session{
		ID:                 doc.ID,
		UserID:             doc.UserID,
		CharacterID:        doc.CharacterID,
		Name:               ptr.Deref(doc.Name),
		Description:        ptr.Deref(doc.Description),
		Status:             st,
		StartedAt:          doc.StartedAt,
		CompletedAt:        doc.CompletedAt,
		StartedBy:          fromAuditFieldDoc(doc.StartedBy),
		CompletedBy:        fromAuditFieldDoc(doc.CompletedBy),
		AggregateIDs:       aggs,
		LastSeenActivityID: ptr.Deref(doc.LastSeenActivityID),
		LastSeenTimestamp:  doc.LastSeenTimestamp,
		CompTracking:       fromCompTrackingDoc(doc.CompTracking),
		Summary:            fromSessionSummaryDoc(doc.Summary),
	}
}

func fromSessionWithMetaDoc(doc sessionDoc) domain.SessionWithMeta {
	meta := domain.SessionWithMeta{
		Session:          fromSessionDoc(doc),
		UpdatedAt:        doc.UpdatedAt,
		LastSnapshotID:   doc.LastSnapshotID,
		LastSnapshotHash: doc.LastSnapshotHash,
		StagedHandover:   fromStagedHandoverDoc(doc.StagedHandover),
	}
	if doc.LastSnapshotRecordedAt != nil {
		meta.LastSnapshotRecordedAt = *doc.LastSnapshotRecordedAt
	}
	return meta
}

func toStagedHandoverDoc(staged *domain.StagedHandover) *stagedHandoverDoc {
	if staged == nil {
		return nil
	}
	doc := &stagedHandoverDoc{
		CharacterID:      staged.CharacterID,
		DetectedAt:       staged.DetectedAt,
		TargetSessionID:  staged.TargetSessionID,
		LastSnapshotID:   staged.LastSnapshotID,
		LastSnapshotHash: staged.LastSnapshotHash,
	}
	if !staged.LastSnapshotRecordedAt.IsZero() {
		doc.LastSnapshotRecordedAt = new(staged.LastSnapshotRecordedAt)
	}
	return doc
}

func fromStagedHandoverDoc(doc *stagedHandoverDoc) *domain.StagedHandover {
	if doc == nil {
		return nil
	}
	staged := &domain.StagedHandover{
		CharacterID:      doc.CharacterID,
		DetectedAt:       doc.DetectedAt,
		TargetSessionID:  doc.TargetSessionID,
		LastSnapshotID:   doc.LastSnapshotID,
		LastSnapshotHash: doc.LastSnapshotHash,
	}
	if doc.LastSnapshotRecordedAt != nil {
		staged.LastSnapshotRecordedAt = *doc.LastSnapshotRecordedAt
	}
	return staged
}

func toAuditFieldDoc(a *domain.AuditField) *auditFieldDoc {
	if a == nil {
		return nil
	}
	return &auditFieldDoc{
		ID:       a.ID,
		Username: a.Username,
	}
}

func fromAuditFieldDoc(a *auditFieldDoc) *domain.AuditField {
	if a == nil {
		return nil
	}
	return &domain.AuditField{
		ID:       a.ID,
		Username: a.Username,
	}
}

func toCompTrackingDoc(ct *domain.CompTracking) *compTrackingDoc {
	if ct == nil {
		return nil
	}
	return &compTrackingDoc{
		AutoTriggered: ct.AutoTriggered,
		Enabled:       ct.Enabled,
		Start:         toCompRankSnapshotDoc(ct.Start),
		End:           toCompRankSnapshotDoc(ct.End),
		PointDelta:    ct.PointDelta,
	}
}

func fromCompTrackingDoc(ct *compTrackingDoc) *domain.CompTracking {
	if ct == nil {
		return nil
	}
	return &domain.CompTracking{
		AutoTriggered: ct.AutoTriggered,
		Enabled:       ct.Enabled,
		Start:         fromCompRankSnapshotDoc(ct.Start),
		End:           fromCompRankSnapshotDoc(ct.End),
		PointDelta:    ct.PointDelta,
	}
}

func toCompRankSnapshotDoc(snap *domain.CompRankSnapshot) *compRankSnapshotDoc {
	if snap == nil {
		return nil
	}
	return &compRankSnapshotDoc{
		Points:       snap.Points,
		StepIndex:    snap.StepIndex,
		DivisionName: ptr.NonEmpty(snap.DivisionName),
		Icon:         ptr.NonEmpty(snap.Icon),
		RecordedAt:   snap.RecordedAt,
	}
}

func fromCompRankSnapshotDoc(snap *compRankSnapshotDoc) *domain.CompRankSnapshot {
	if snap == nil {
		return nil
	}
	return &domain.CompRankSnapshot{
		Points:       snap.Points,
		StepIndex:    snap.StepIndex,
		DivisionName: ptr.Deref(snap.DivisionName),
		Icon:         ptr.Deref(snap.Icon),
		RecordedAt:   snap.RecordedAt,
	}
}

func toSessionSummaryDoc(sum *domain.SessionSummary) *sessionSummaryDoc {
	if sum == nil {
		return nil
	}
	modes := sum.ModesPlayed
	if modes == nil {
		modes = make([]string, 0)
	}
	weapons := make([]sessionWeaponSummaryDoc, 0, len(sum.TopWeapons))
	for _, w := range sum.TopWeapons {
		var precisionKills *int
		if sum.HasWeaponKills {
			precisionKills = new(w.PrecisionKills)
		}
		weapons = append(weapons, sessionWeaponSummaryDoc{
			Name:           ptr.NonEmpty(w.Name),
			Icon:           ptr.NonEmpty(w.Icon),
			Kills:          new(w.Kills),
			PrecisionKills: precisionKills,
			TierType:       w.TierType,
			TierTypeName:   w.TierTypeName,
		})
	}
	companions := make([]sessionCompanionDoc, 0, len(sum.Companions))
	for _, c := range sum.Companions {
		sessions := make([]companionInstanceDoc, 0, len(c.Sessions))
		for _, cs := range c.Sessions {
			sessions = append(sessions, companionInstanceDoc{
				SessionID:     cs.SessionID,
				CharacterID:   cs.CharacterID,
				Class:         ptr.NonEmpty(cs.Class),
				EmblemURL:     ptr.NonEmpty(cs.EmblemURL),
				SharedMatches: cs.SharedMatches,
			})
		}
		companions = append(companions, sessionCompanionDoc{
			UserID:        c.UserID,
			DisplayName:   c.DisplayName,
			SharedMatches: c.SharedMatches,
			Wins:          c.Wins,
			Losses:        c.Losses,
			Sessions:      sessions,
		})
	}
	doc := &sessionSummaryDoc{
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
		TopWeapons:   &weapons,
		Companions:   &companions,
	}
	if sum.HasWeaponKills {
		doc.WeaponKills = new(sum.WeaponKills)
	}
	return doc
}

func fromSessionSummaryDoc(sum *sessionSummaryDoc) *domain.SessionSummary {
	if sum == nil {
		return nil
	}
	out := &domain.SessionSummary{
		TotalMatches:   ptr.Deref(sum.TotalMatches),
		Wins:           ptr.Deref(sum.Wins),
		Losses:         ptr.Deref(sum.Losses),
		Kills:          ptr.Deref(sum.Kills),
		WeaponKills:    ptr.Deref(sum.WeaponKills),
		HasWeaponKills: sum.WeaponKills != nil,
		Deaths:         ptr.Deref(sum.Deaths),
		Assists:        ptr.Deref(sum.Assists),
		WinRate:        ptr.Deref(sum.WinRate),
		KDRatio:        ptr.Deref(sum.KDRatio),
		KDARatio:       ptr.Deref(sum.KDARatio),
		ModesPlayed:    make([]string, 0),
		TopWeapons:     make([]domain.SessionWeaponSummary, 0),
		Companions:     make([]domain.SessionCompanion, 0),
	}
	if sum.ModesPlayed != nil {
		out.ModesPlayed = append(out.ModesPlayed, (*sum.ModesPlayed)...)
	}
	if sum.TopWeapons != nil {
		out.TopWeapons = make([]domain.SessionWeaponSummary, 0, len(*sum.TopWeapons))
		for _, w := range *sum.TopWeapons {
			out.TopWeapons = append(out.TopWeapons, domain.SessionWeaponSummary{
				Name:           ptr.Deref(w.Name),
				Icon:           ptr.Deref(w.Icon),
				Kills:          ptr.Deref(w.Kills),
				PrecisionKills: ptr.Deref(w.PrecisionKills),
				TierType:       w.TierType,
				TierTypeName:   w.TierTypeName,
			})
		}
	}
	if sum.Companions != nil {
		out.Companions = make([]domain.SessionCompanion, 0, len(*sum.Companions))
		for _, c := range *sum.Companions {
			sessions := make([]domain.CompanionInstance, 0, len(c.Sessions))
			for _, cs := range c.Sessions {
				sessions = append(sessions, domain.CompanionInstance{
					SessionID:     cs.SessionID,
					CharacterID:   cs.CharacterID,
					Class:         ptr.Deref(cs.Class),
					EmblemURL:     ptr.Deref(cs.EmblemURL),
					SharedMatches: cs.SharedMatches,
				})
			}
			out.Companions = append(out.Companions, domain.SessionCompanion{
				UserID:        c.UserID,
				DisplayName:   c.DisplayName,
				SharedMatches: c.SharedMatches,
				Wins:          c.Wins,
				Losses:        c.Losses,
				Sessions:      sessions,
			})
		}
	}
	return out
}
