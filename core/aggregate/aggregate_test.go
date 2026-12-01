package aggregate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/utils"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type memStore struct {
	mu      sync.Mutex
	docs    map[string]domain.Aggregate
	nextSeq int
	failIDs map[string]error
}

func newMemStore() *memStore {
	return &memStore{
		docs:    make(map[string]domain.Aggregate),
		failIDs: make(map[string]error),
	}
}

func newTestService(store *memStore) Service {
	return NewService(store, store, store, store)
}

func cloneAggregate(a domain.Aggregate) domain.Aggregate {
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

func (m *memStore) GetByActivityID(_ context.Context, activityID string) (domain.Aggregate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, doc := range m.docs {
		if doc.ActivityID == activityID {
			return cloneAggregate(doc), true, nil
		}
	}
	return domain.Aggregate{}, false, nil
}

func (m *memStore) GetByActivityIDs(_ context.Context, activityIDs []string) ([]domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(activityIDs))
	for _, doc := range m.docs {
		if slices.Contains(activityIDs, doc.ActivityID) {
			out = append(out, cloneAggregate(doc))
		}
	}
	return out, nil
}

func (m *memStore) ListByIDs(_ context.Context, ids []string) ([]domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(ids))
	for _, id := range ids {
		if doc, ok := m.docs[id]; ok {
			out = append(out, cloneAggregate(doc))
		}
	}
	return out, nil
}

func (m *memStore) ListAll(_ context.Context) ([]domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Aggregate, 0, len(m.docs))
	for _, doc := range m.docs {
		out = append(out, cloneAggregate(doc))
	}
	return out, nil
}

func (m *memStore) ListBySessionID(_ context.Context, sessionID string) ([]domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Aggregate, 0)
	for _, doc := range m.docs {
		if slices.Contains(doc.SessionIDs, sessionID) {
			out = append(out, cloneAggregate(doc))
		}
	}
	return out, nil
}

func (m *memStore) ListBySnapshotID(_ context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Aggregate, 0)
	for _, doc := range m.docs {
		if !slices.Contains(doc.SnapshotIDs, snapshotID) {
			continue
		}
		if gameMode != "" && gameMode != gamemode.All && doc.ActivityDetails.EstimatedGameMode != gameMode {
			continue
		}
		out = append(out, cloneAggregate(doc))
	}
	return out, nil
}

func (m *memStore) Create(_ context.Context, agg domain.Aggregate) (domain.Aggregate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	if agg.ID == "" {
		agg.ID = fmt.Sprintf("agg-%d", m.nextSeq)
	}
	m.docs[agg.ID] = cloneAggregate(agg)
	return cloneAggregate(agg), nil
}

func (m *memStore) MergeSessionActivity(
	_ context.Context,
	aggregateID string,
	characterID string,
	link domain.SnapshotLink,
	perf domain.Performance,
	sessionIDs, snapshotIDs, characterIDs []string,
	estimatedGameMode string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[aggregateID]
	if !ok {
		return ErrNotFound
	}
	if doc.SnapshotLinks == nil {
		doc.SnapshotLinks = make(map[string]domain.SnapshotLink)
	}
	if doc.Performance == nil {
		doc.Performance = make(map[string]domain.Performance)
	}
	doc.SnapshotLinks[characterID] = link
	doc.Performance[characterID] = perf
	doc.SessionIDs = utils.UnionNonZero(doc.SessionIDs, sessionIDs)
	doc.SnapshotIDs = utils.UnionNonZero(doc.SnapshotIDs, snapshotIDs)
	doc.CharacterIDs = utils.UnionNonZero(doc.CharacterIDs, characterIDs)
	if estimatedGameMode != "" {
		doc.ActivityDetails.EstimatedGameMode = estimatedGameMode
	}
	m.docs[aggregateID] = doc
	return nil
}

func (m *memStore) RebindSnapshotLink(
	_ context.Context,
	aggregateID string,
	characterID string,
	sourceSnapshotID string,
	targetSnapshotID string,
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[aggregateID]
	if !ok {
		return false, ErrNotFound
	}
	plan := doc.RebindSnapshot(characterID, sourceSnapshotID, targetSnapshotID)
	if !plan.Changed {
		return false, nil
	}
	doc.SnapshotIDs = slices.Clone(plan.SnapshotIDs)
	if doc.SnapshotLinks == nil {
		doc.SnapshotLinks = make(map[string]domain.SnapshotLink)
	}
	doc.SnapshotLinks[characterID] = plan.UpdatedLink
	m.docs[aggregateID] = doc
	return true, nil
}

func (m *memStore) DetachSnapshot(
	_ context.Context,
	aggregateID string,
	snapshotID string,
	clearSnapshotCharIDs, clearOriginalSnapshotCharIDs []string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[aggregateID]
	if !ok {
		return ErrNotFound
	}
	doc.SnapshotIDs = slices.DeleteFunc(slices.Clone(doc.SnapshotIDs), func(id string) bool {
		return id == snapshotID
	})
	for _, cid := range clearSnapshotCharIDs {
		if link, ok := doc.SnapshotLinks[cid]; ok {
			link.SnapshotID = ""
			doc.SnapshotLinks[cid] = link
		}
	}
	for _, cid := range clearOriginalSnapshotCharIDs {
		if link, ok := doc.SnapshotLinks[cid]; ok {
			link.OriginalSnapshotID = ""
			doc.SnapshotLinks[cid] = link
		}
	}
	m.docs[aggregateID] = doc
	return nil
}

func (m *memStore) DetachSession(
	_ context.Context,
	aggregateID string,
	sessionID string,
	clearSessionCharIDs, removeCharIDs []string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[aggregateID]
	if !ok {
		return ErrNotFound
	}
	doc.SessionIDs = slices.DeleteFunc(slices.Clone(doc.SessionIDs), func(id string) bool {
		return id == sessionID
	})
	if len(removeCharIDs) > 0 {
		doc.CharacterIDs = slices.DeleteFunc(slices.Clone(doc.CharacterIDs), func(cid string) bool {
			return slices.Contains(removeCharIDs, cid)
		})
		for _, cid := range removeCharIDs {
			delete(doc.SnapshotLinks, cid)
			delete(doc.Performance, cid)
		}
	}
	for _, cid := range clearSessionCharIDs {
		if link, ok := doc.SnapshotLinks[cid]; ok {
			link.SessionID = ""
			doc.SnapshotLinks[cid] = link
		}
	}
	m.docs[aggregateID] = doc
	return nil
}

func (m *memStore) StampSnapshotLinkParticipants(_ context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[aggregateID]
	if !ok {
		return ErrNotFound
	}
	for cid, p := range participants {
		if link, exists := doc.SnapshotLinks[cid]; exists {
			doc.SnapshotLinks[cid] = link.WithParticipant(p)
		}
	}
	m.docs[aggregateID] = doc
	return nil
}

func (m *memStore) BackfillMembershipIDs(_ context.Context, aggregateID string, sessionIDs, snapshotIDs, characterIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err, ok := m.failIDs[aggregateID]; ok {
		return err
	}
	doc, ok := m.docs[aggregateID]
	if !ok {
		return ErrNotFound
	}
	doc.SessionIDs = utils.UnionNonZero(doc.SessionIDs, sessionIDs)
	doc.SnapshotIDs = utils.UnionNonZero(doc.SnapshotIDs, snapshotIDs)
	doc.CharacterIDs = utils.UnionNonZero(doc.CharacterIDs, characterIDs)
	m.docs[aggregateID] = doc
	return nil
}

func (m *memStore) Delete(_ context.Context, aggregateID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.docs, aggregateID)
	return nil
}

func TestUpsertSessionActivity_CreateAndMerge(t *testing.T) {
	store := newMemStore()
	svc := newTestService(store)
	ctx := context.Background()

	created, err := svc.UpsertSessionActivity(
		ctx,
		"char-1",
		domain.ActivityInfo{InstanceID: "act-1", Activity: "Control"},
		domain.SnapshotLink{
			CharacterID:     "char-1",
			SessionID:       "sess-1",
			SnapshotID:      "snap-1",
			ConfidenceLevel: domain.ConfidenceHigh,
		},
		domain.Performance{
			PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 18, DisplayValue: "18", Present: true}},
		},
	)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if created.ID == "" || created.ActivityID != "act-1" {
		t.Fatalf("unexpected created aggregate: %+v", created)
	}

	merged, err := svc.UpsertSessionActivity(
		ctx,
		"char-2",
		domain.ActivityInfo{InstanceID: "act-1", EstimatedGameMode: "control"},
		domain.SnapshotLink{
			CharacterID:     "char-2",
			SessionID:       "sess-2",
			SnapshotID:      "snap-2",
			ConfidenceLevel: domain.ConfidenceMedium,
		},
		domain.Performance{
			PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 12, DisplayValue: "12", Present: true}},
		},
	)
	if err != nil {
		t.Fatalf("merge failed: %v", err)
	}
	if merged.ID != created.ID {
		t.Fatalf("expected same aggregate ID %q, got %q", created.ID, merged.ID)
	}
	if merged.ActivityDetails.EstimatedGameMode != "control" {
		t.Fatalf("expected estimatedGameMode backfilled to control, got %q", merged.ActivityDetails.EstimatedGameMode)
	}
	if len(merged.SnapshotLinks) != 2 || len(merged.Performance) != 2 {
		t.Fatalf("expected 2 links and 2 performances, got %d/%d", len(merged.SnapshotLinks), len(merged.Performance))
	}
	if !slices.Equal(merged.SessionIDs, []string{"sess-1", "sess-2"}) {
		t.Fatalf("unexpected sessionIDs: %v", merged.SessionIDs)
	}

	// Existing EstimatedGameMode must not be overwritten.
	merged2, err := svc.UpsertSessionActivity(
		ctx,
		"char-3",
		domain.ActivityInfo{InstanceID: "act-1", EstimatedGameMode: "trials"},
		domain.SnapshotLink{CharacterID: "char-3", SessionID: "sess-3"},
		domain.Performance{},
	)
	if err != nil {
		t.Fatalf("second merge failed: %v", err)
	}
	if merged2.ActivityDetails.EstimatedGameMode != "control" {
		t.Fatalf("expected existing estimatedGameMode preserved as control, got %q", merged2.ActivityDetails.EstimatedGameMode)
	}
}

func TestUpsertSessionActivity_ConcurrentSameActivity(t *testing.T) {
	store := newMemStore()
	svc := newTestService(store)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := range 10 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			charID := fmt.Sprintf("char-%d", idx)
			_, err := svc.UpsertSessionActivity(
				ctx,
				charID,
				domain.ActivityInfo{InstanceID: "act-concurrent"},
				domain.SnapshotLink{CharacterID: charID, SessionID: fmt.Sprintf("sess-%d", idx)},
				domain.Performance{},
			)
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent upsert failed: %v", err)
	}

	if len(store.docs) != 1 {
		t.Fatalf("expected exactly 1 aggregate document, got %d", len(store.docs))
	}
	for _, doc := range store.docs {
		if len(doc.SnapshotLinks) != 10 {
			t.Fatalf("expected all 10 character links merged, got %d", len(doc.SnapshotLinks))
		}
	}
}

func TestGetByActivityID_NotFound(t *testing.T) {
	svc := newTestService(newMemStore())
	_, err := svc.GetByActivityID(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetByIDs_SortsByCreatedAtAscending(t *testing.T) {
	store := newMemStore()
	t1 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	t3 := t1.Add(20 * time.Minute)
	store.docs["a3"] = domain.Aggregate{ID: "a3", CreatedAt: t3}
	store.docs["a1"] = domain.Aggregate{ID: "a1", CreatedAt: t1}
	store.docs["a2"] = domain.Aggregate{ID: "a2", CreatedAt: t2}

	svc := newTestService(store)
	got, err := svc.GetByIDs(context.Background(), []string{"a3", "a1", "a2"})
	if err != nil {
		t.Fatalf("GetByIDs failed: %v", err)
	}
	ids := []string{got[0].ID, got[1].ID, got[2].ID}
	if !slices.Equal(ids, []string{"a1", "a2", "a3"}) {
		t.Fatalf("expected sorted [a1 a2 a3], got %v", ids)
	}
}

func TestRebindSnapshotLinks(t *testing.T) {
	store := newMemStore()
	store.docs["agg-1"] = domain.Aggregate{
		ID:          "agg-1",
		ActivityID:  "act-1",
		SnapshotIDs: []string{"snap-old", "snap-other"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {
				CharacterID:      "char-1",
				SnapshotID:       "snap-old",
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				UserID:           "user-1",
			},
		},
	}
	store.docs["agg-2"] = domain.Aggregate{
		ID:          "agg-2",
		ActivityID:  "act-2",
		SnapshotIDs: []string{"snap-old", "snap-target"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {
				CharacterID:        "char-1",
				SnapshotID:         "snap-old",
				OriginalSnapshotID: "snap-origin",
				ConfidenceSource:   domain.ConfidenceSourceUser,
			},
		},
	}

	svc := newTestService(store)
	updated, err := svc.RebindSnapshotLinks(context.Background(), "char-1", "snap-old", "snap-target")
	if err != nil {
		t.Fatalf("RebindSnapshotLinks failed: %v", err)
	}
	if updated != 2 {
		t.Fatalf("expected 2 updated aggregates, got %d", updated)
	}

	a1 := store.docs["agg-1"]
	if !slices.Equal(a1.SnapshotIDs, []string{"snap-other", "snap-target"}) {
		t.Fatalf("unexpected agg-1 snapshotIDs: %v", a1.SnapshotIDs)
	}
	l1 := a1.SnapshotLinks["char-1"]
	if l1.SnapshotID != "snap-target" || l1.OriginalSnapshotID != "snap-old" || l1.ConfidenceSource != domain.ConfidenceSourceUser || l1.UserID != "user-1" {
		t.Fatalf("unexpected agg-1 link: %+v", l1)
	}

	a2 := store.docs["agg-2"]
	if !slices.Equal(a2.SnapshotIDs, []string{"snap-target"}) {
		t.Fatalf("expected deduplicated [snap-target], got %v", a2.SnapshotIDs)
	}
	l2 := a2.SnapshotLinks["char-1"]
	if l2.OriginalSnapshotID != "snap-origin" {
		t.Fatalf("expected chained originalSnapshotID preserved, got %q", l2.OriginalSnapshotID)
	}

	// No-op when source == target or characterID is empty.
	noopCount, err := svc.RebindSnapshotLinks(context.Background(), "char-1", "snap-target", "snap-target")
	if err != nil || noopCount != 0 {
		t.Fatalf("expected no-op (0, nil), got (%d, %v)", noopCount, err)
	}
	emptyCharCount, err := svc.RebindSnapshotLinks(context.Background(), "", "snap-target", "snap-next")
	if err != nil || emptyCharCount != 0 {
		t.Fatalf("expected empty characterID no-op (0, nil), got (%d, %v)", emptyCharCount, err)
	}

	// Stale snapshotIds entry where char-1's link points elsewhere (or is missing) must be skipped, not fabricated/clobbered.
	store.docs["agg-stale"] = domain.Aggregate{
		ID:          "agg-stale",
		ActivityID:  "act-stale",
		SnapshotIDs: []string{"snap-stale"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-keep"},
		},
	}
	staleCount, err := svc.RebindSnapshotLinks(context.Background(), "char-1", "snap-stale", "snap-new")
	if err != nil || staleCount != 0 {
		t.Fatalf("expected stale link skipped (0, nil), got (%d, %v)", staleCount, err)
	}
	if store.docs["agg-stale"].SnapshotLinks["char-1"].SnapshotID != "snap-keep" {
		t.Fatalf("expected char-1 link untouched, got %+v", store.docs["agg-stale"].SnapshotLinks["char-1"])
	}
}

func TestRemoveSnapshotLinks(t *testing.T) {
	store := newMemStore()
	store.docs["orphan"] = domain.Aggregate{
		ID:          "orphan",
		SnapshotIDs: []string{"snap-1"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-1"},
		},
	}
	store.docs["surviving"] = domain.Aggregate{
		ID:          "surviving",
		SessionIDs:  []string{"sess-1"},
		SnapshotIDs: []string{"snap-1", "snap-2"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-1", OriginalSnapshotID: "snap-1", SessionID: "sess-1"},
			"char-2": {CharacterID: "char-2", SnapshotID: "snap-2", SessionID: "sess-1"},
		},
	}

	svc := newTestService(store)
	if err := svc.RemoveSnapshotLinks(context.Background(), "snap-1"); err != nil {
		t.Fatalf("RemoveSnapshotLinks failed: %v", err)
	}

	if _, exists := store.docs["orphan"]; exists {
		t.Fatalf("expected orphaned aggregate to be deleted")
	}
	surv := store.docs["surviving"]
	if !slices.Equal(surv.SnapshotIDs, []string{"snap-2"}) {
		t.Fatalf("unexpected surviving snapshotIDs: %v", surv.SnapshotIDs)
	}
	if surv.SnapshotLinks["char-1"].SnapshotID != "" || surv.SnapshotLinks["char-1"].OriginalSnapshotID != "" {
		t.Fatalf("expected char-1 snapshot fields cleared, got %+v", surv.SnapshotLinks["char-1"])
	}
	if surv.SnapshotLinks["char-2"].SnapshotID != "snap-2" {
		t.Fatalf("expected char-2 link untouched, got %+v", surv.SnapshotLinks["char-2"])
	}
}

func TestRemoveSession(t *testing.T) {
	store := newMemStore()
	store.docs["orphan"] = domain.Aggregate{
		ID:           "orphan",
		SessionIDs:   []string{"sess-1"},
		CharacterIDs: []string{"char-1"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SessionID: "sess-1"},
		},
	}
	store.docs["shared"] = domain.Aggregate{
		ID:           "shared",
		SessionIDs:   []string{"sess-1", "sess-2"},
		CharacterIDs: []string{"char-1", "char-2", "char-3"},
		SnapshotIDs:  []string{"snap-1", "snap-2"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SessionID: "sess-1", SnapshotID: "snap-1"},
			"char-2": {CharacterID: "char-2", SessionID: "sess-2", SnapshotID: "snap-2"},
			"char-3": {CharacterID: "char-3", SessionID: "sess-1"},
		},
		Performance: map[string]domain.Performance{
			"char-1": {},
			"char-2": {},
			"char-3": {},
		},
	}

	svc := newTestService(store)
	siblings, err := svc.RemoveSession(context.Background(), "sess-1")
	if err != nil {
		t.Fatalf("RemoveSession failed: %v", err)
	}
	if !slices.Equal(siblings, []string{"sess-2"}) {
		t.Fatalf("expected surviving sibling [sess-2], got %v", siblings)
	}
	if _, exists := store.docs["orphan"]; exists {
		t.Fatalf("expected orphan deleted")
	}
	shared := store.docs["shared"]
	if shared.SnapshotLinks["char-1"].SessionID != "" || shared.SnapshotLinks["char-1"].SnapshotID != "snap-1" {
		t.Fatalf("expected snapshot-backed char-1 preserved with cleared session, got %+v", shared.SnapshotLinks["char-1"])
	}
	if _, exists := shared.SnapshotLinks["char-3"]; exists {
		t.Fatalf("expected unlinked char-3 removed")
	}
	if _, exists := shared.Performance["char-3"]; exists {
		t.Fatalf("expected unlinked char-3 performance removed")
	}
}

func TestStampSnapshotLinkParticipants(t *testing.T) {
	store := newMemStore()
	store.docs["agg-1"] = domain.Aggregate{
		ID: "agg-1",
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-1"},
		},
	}
	svc := newTestService(store)
	err := svc.StampSnapshotLinkParticipants(context.Background(), "agg-1", map[string]domain.SnapshotLinkParticipant{
		"char-1": {
			UserID:         "u-1",
			DisplayName:    "Shannor#1234",
			CharacterClass: "Hunter",
			EmblemURL:      "https://bungie.net/emblem.jpg",
		},
	})
	if err != nil {
		t.Fatalf("StampSnapshotLinkParticipants failed: %v", err)
	}
	got := store.docs["agg-1"].SnapshotLinks["char-1"]
	if got.UserID != "u-1" || got.DisplayName != "Shannor#1234" || got.CharacterClass != "Hunter" || got.EmblemURL != "https://bungie.net/emblem.jpg" {
		t.Fatalf("unexpected stamped link: %+v", got)
	}
}

func TestBackfillAggregateData(t *testing.T) {
	store := newMemStore()
	store.docs["agg-ok"] = domain.Aggregate{
		ID: "agg-ok",
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SessionID: "sess-1", SnapshotID: "snap-1"},
		},
	}
	store.docs["agg-empty"] = domain.Aggregate{
		ID: "agg-empty",
	}
	store.docs["agg-deleted"] = domain.Aggregate{
		ID: "agg-deleted",
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-3": {CharacterID: "char-3", SessionID: "sess-3"},
		},
	}
	store.docs["agg-fail"] = domain.Aggregate{
		ID: "agg-fail",
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-2": {CharacterID: "char-2", SessionID: "sess-2"},
		},
	}
	store.failIDs["agg-deleted"] = ErrNotFound
	store.failIDs["agg-fail"] = errors.New("write error")

	ctx := clog.NewContext(context.Background())
	svc := newTestService(store)
	res, err := svc.BackfillAggregateData(ctx)
	if err != nil {
		t.Fatalf("BackfillAggregateData failed: %v", err)
	}
	if res.Total != 4 || res.Updated != 1 || res.Failed != 1 {
		t.Fatalf("unexpected BackfillResult: %+v", res)
	}
	okDoc := store.docs["agg-ok"]
	if !slices.Equal(okDoc.SessionIDs, []string{"sess-1"}) || !slices.Equal(okDoc.SnapshotIDs, []string{"snap-1"}) || !slices.Equal(okDoc.CharacterIDs, []string{"char-1"}) {
		t.Fatalf("expected backfilled membership arrays, got sessions=%v snaps=%v chars=%v", okDoc.SessionIDs, okDoc.SnapshotIDs, okDoc.CharacterIDs)
	}
	bag := clog.BagFromContext(ctx)
	if bag == nil || !bag.HasWarning() {
		t.Fatalf("expected parent bag HasWarning()=true on partial backfill failure")
	}
	rendered := fmt.Sprint(bag.Attrs())
	if !strings.Contains(rendered, "agg-fail") || !strings.Contains(rendered, "write error") {
		t.Fatalf("expected LoopRollup attrs to include failing aggregateId and error, got: %s", rendered)
	}
}

func TestListBySnapshotID_GameModeAllFilter(t *testing.T) {
	store := newMemStore()
	store.docs["agg-1"] = domain.Aggregate{
		ID:              "agg-1",
		SnapshotIDs:     []string{"snap-1"},
		ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.QuickPlay},
	}
	store.docs["agg-2"] = domain.Aggregate{
		ID:              "agg-2",
		SnapshotIDs:     []string{"snap-1"},
		ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.Trials},
	}

	svc := newTestService(store)

	allCtx := clog.NewContext(context.Background())
	allAggs, err := svc.ListBySnapshotID(allCtx, "snap-1", gamemode.All)
	if err != nil {
		t.Fatalf("ListBySnapshotID(allGameModes) failed: %v", err)
	}
	if len(allAggs) != 2 {
		t.Fatalf("expected 2 aggregates for gamemode.All, got %d", len(allAggs))
	}
	if strings.Contains(fmt.Sprint(clog.BagFromContext(allCtx).Attrs()), "gameMode") {
		t.Fatalf("expected gamemode.All not to log a gameMode filter field")
	}

	trialsCtx := clog.NewContext(context.Background())
	trialsAggs, err := svc.ListBySnapshotID(trialsCtx, "snap-1", gamemode.Trials)
	if err != nil {
		t.Fatalf("ListBySnapshotID(trials) failed: %v", err)
	}
	if len(trialsAggs) != 1 || trialsAggs[0].ID != "agg-2" {
		t.Fatalf("expected [agg-2] for gamemode.Trials, got %+v", trialsAggs)
	}
	if !strings.Contains(fmt.Sprint(clog.BagFromContext(trialsCtx).Attrs()), gamemode.Trials) {
		t.Fatalf("expected specific gameMode to be logged")
	}
}
