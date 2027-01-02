package firestore

import (
	"context"
	"errors"
	"fmt"
	coreactivity "oneTrick/core/activity"
	coreaggregate "oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	coresession "oneTrick/core/session"
	coresnapshot "oneTrick/core/snapshot"
	"oneTrick/ptr"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"time"
)

const aggregateInBatchLimit = 30

type AggregateStore struct {
	db                   *firestore.Client
	snapshotMetricsEpoch string
	goalCheckpoints      *GoalStore
}

var (
	_ coreaggregate.Reader                  = (*AggregateStore)(nil)
	_ coreaggregate.ActivityWriter          = (*AggregateStore)(nil)
	_ coreaggregate.BackfillStore           = (*AggregateStore)(nil)
	_ coreactivity.AggregateReader          = (*AggregateStore)(nil)
	_ coresnapshot.AggregateLinkUpdater     = (*AggregateStore)(nil)
	_ coresession.AggregateStore            = (*AggregateStore)(nil)
	_ coresession.MaintenanceAggregateStore = (*AggregateStore)(nil)
)

func NewAggregateStore(db *firestore.Client) *AggregateStore {
	return &AggregateStore{db: db}
}

// EnableGoalCheckpoints includes goal replay work in tracked aggregate writes.
func (s *AggregateStore) EnableGoalCheckpoints(goals *GoalStore) {
	s.goalCheckpoints = goals
}

// aggregateDoc preserves the exact Firestore wire schema (notably "activityHistory",
// "fireTeamId", "itemProperties", "baseItemInfo", "damageInfo", and stamped participant
// metadata keys on snapshotLinks).
type aggregateDoc struct {
	ID              string                            `firestore:"id"`
	ActivityID      string                            `firestore:"activityId"`
	ActivityHistory activityHistoryDoc                `firestore:"activityHistory"`
	CharacterIDs    []string                          `firestore:"characterIds"`
	SessionIDs      []string                          `firestore:"sessionIds"`
	SnapshotIDs     []string                          `firestore:"snapshotIds"`
	SnapshotLinks   map[string]snapshotLinkDoc        `firestore:"snapshotLinks"`
	Performance     map[string]instancePerformanceDoc `firestore:"performance"`
	CreatedAt       time.Time                         `firestore:"createdAt"`
}

type activityHistoryDoc struct {
	Activity          string    `firestore:"activity"`
	ActivityHash      int64     `firestore:"activityHash"`
	ActivityIcon      string    `firestore:"activityIcon"`
	Description       string    `firestore:"description"`
	EstimatedGameMode *string   `firestore:"estimatedGameMode,omitempty"`
	ImageURL          string    `firestore:"imageUrl"`
	InstanceID        string    `firestore:"instanceId"`
	IsPrivate         *bool     `firestore:"isPrivate"`
	Location          string    `firestore:"location"`
	Mode              *string   `firestore:"mode"`
	Period            time.Time `firestore:"period"`
	ReferenceID       int64     `firestore:"referenceId"`
}

type snapshotLinkDoc struct {
	CharacterID        string    `firestore:"characterId"`
	SnapshotID         *string   `firestore:"snapshotId,omitempty"`
	OriginalSnapshotID *string   `firestore:"originalSnapshotId,omitempty"`
	SessionID          *string   `firestore:"sessionId,omitempty"`
	ConfidenceLevel    string    `firestore:"confidenceLevel"`
	ConfidenceSource   string    `firestore:"confidenceSource"`
	CreatedAt          time.Time `firestore:"createdAt"`
	UserID             *string   `firestore:"userId,omitempty"`
	DisplayName        *string   `firestore:"displayName,omitempty"`
	CharacterClass     *string   `firestore:"characterClass,omitempty"`
	EmblemURL          *string   `firestore:"emblemUrl,omitempty"`
}

type instancePerformanceDoc struct {
	FireteamContext domain.FireteamContext              `firestore:"fireteamContext,omitempty"`
	PlayerStats     playerStatsDoc                      `firestore:"playerStats"`
	Weapons         map[string]weaponInstanceMetricsDoc `firestore:"weapons"`
	Extra           *map[string]uniqueStatValueDoc      `firestore:"extra,omitempty"`
	HasWeaponStats  bool                                `firestore:"hasWeaponStats,omitempty"`
}

type playerStatsDoc struct {
	Assists    *statsValuePairDoc `firestore:"assists"`
	Deaths     *statsValuePairDoc `firestore:"deaths"`
	FireTeamID *statsValuePairDoc `firestore:"fireTeamId"`
	KD         *statsValuePairDoc `firestore:"kd"`
	KDA        *statsValuePairDoc `firestore:"kda"`
	Kills      *statsValuePairDoc `firestore:"kills"`
	Standing   *statsValuePairDoc `firestore:"standing"`
	Team       *statsValuePairDoc `firestore:"team"`
	TimePlayed *statsValuePairDoc `firestore:"timePlayed"`
}

type statsValuePairDoc struct {
	DisplayValue *string  `firestore:"displayValue"`
	Value        *float64 `firestore:"value"`
}

type uniqueStatValueDoc struct {
	ActivityID *int64             `firestore:"activityId"`
	Basic      statsValuePairDoc  `firestore:"basic"`
	Name       *string            `firestore:"name"`
	PGA        *statsValuePairDoc `firestore:"pga"`
	Weighted   *statsValuePairDoc `firestore:"weighted"`
}

type weaponInstanceMetricsDoc struct {
	BucketHash          *int64                         `firestore:"bucketHash,omitempty"`
	Display             *weaponDisplayDoc              `firestore:"display"`
	ItemTypeDisplayName *string                        `firestore:"itemTypeDisplayName,omitempty"`
	ItemProperties      *itemPropertiesDoc             `firestore:"itemProperties"`
	ReferenceID         *int64                         `firestore:"referenceId"`
	Stats               *map[string]uniqueStatValueDoc `firestore:"stats,omitempty"`
}

type weaponDisplayDoc struct {
	Description string  `firestore:"description"`
	HasIcon     bool    `firestore:"hasIcon"`
	Icon        *string `firestore:"icon"`
	Name        string  `firestore:"name"`
}

type itemPropertiesDoc struct {
	BaseItemInfo baseItemInfoDoc       `firestore:"baseItemInfo"`
	CharacterID  *string               `firestore:"characterId"`
	Perks        []perkDoc             `firestore:"perks"`
	Sockets      *[]socketDoc          `firestore:"sockets,omitempty"`
	Stats        map[string]gunStatDoc `firestore:"stats"`
}

type baseItemInfoDoc struct {
	BucketHash                 int64            `firestore:"bucketHash"`
	DamageInfo                 *damageInfoDoc   `firestore:"damageInfo"`
	EquipableItemSetHash       *int64           `firestore:"equipableItemSetHash,omitempty"`
	GearTier                   *int32           `firestore:"gearTier,omitempty"`
	Icon                       *string          `firestore:"icon"`
	InstanceID                 string           `firestore:"instanceId"`
	ItemHash                   int64            `firestore:"itemHash"`
	ItemTypeAndTierDisplayName string           `firestore:"itemTypeAndTierDisplayName"`
	ItemTypeDisplayName        string           `firestore:"itemTypeDisplayName"`
	Name                       string           `firestore:"name"`
	State                      *int32           `firestore:"state,omitempty"`
	StyleBasicInfo             *baseItemInfoDoc `firestore:"styleBasicInfo"`
	TierType                   int32            `firestore:"tierType"`
	TierTypeName               string           `firestore:"tierTypeName"`
}

type damageInfoDoc struct {
	Color           colorDoc `firestore:"color"`
	DamageIcon      string   `firestore:"damageIcon"`
	DamageType      string   `firestore:"damageType"`
	TransparentIcon string   `firestore:"transparentIcon"`
}

type perkDoc struct {
	Description *string `firestore:"description"`
	Hash        int64   `firestore:"hash"`
	IconPath    *string `firestore:"iconPath"`
	Name        string  `firestore:"name"`
}

type gunStatDoc struct {
	Description string `firestore:"description"`
	Hash        int64  `firestore:"hash"`
	Name        string `firestore:"name"`
	Value       int64  `firestore:"value"`
}

type socketDoc struct {
	Description               string  `firestore:"description"`
	Icon                      *string `firestore:"icon"`
	IsEnabled                 *bool   `firestore:"isEnabled"`
	IsVisible                 *bool   `firestore:"isVisible"`
	ItemTypeDisplayName       *string `firestore:"itemTypeDisplayName"`
	ItemTypeTieredDisplayName *string `firestore:"itemTypeTieredDisplayName"`
	Name                      string  `firestore:"name"`
	PlugHash                  int     `firestore:"plugHash"`
}

func (s *AggregateStore) GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, bool, error) {
	if s.db == nil || activityID == "" {
		return domain.Aggregate{}, false, nil
	}
	iter := s.db.Collection(aggregatesCollection).
		Where("activityId", "==", activityID).
		Limit(1).
		Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return domain.Aggregate{}, false, err
		}
		agg, err := decodeAggregateDoc(doc)
		if err != nil {
			return domain.Aggregate{}, false, err
		}
		return agg, true, nil
	}
	return domain.Aggregate{}, false, nil
}

func (s *AggregateStore) GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error) {
	uniqueIDs := utils.UniqueNonZero(activityIDs)
	if s.db == nil || len(uniqueIDs) == 0 {
		return []domain.Aggregate{}, nil
	}
	results := make([]domain.Aggregate, 0, len(uniqueIDs))
	col := s.db.Collection(aggregatesCollection)
	for _, chunk := range utils.Chunk(uniqueIDs, aggregateInBatchLimit) {
		docs, err := col.Where("activityId", "in", chunk).Documents(ctx).GetAll()
		if err != nil {
			return nil, err
		}
		decoded, err := decodeAggregateDocs(docs)
		if err != nil {
			return nil, err
		}
		results = append(results, decoded...)
	}
	return results, nil
}

func (s *AggregateStore) ListByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error) {
	uniqueIDs := utils.UniqueNonZero(ids)
	if s.db == nil || len(uniqueIDs) == 0 {
		return []domain.Aggregate{}, nil
	}
	col := s.db.Collection(aggregatesCollection)
	results := make([]domain.Aggregate, 0, len(uniqueIDs))
	for _, chunk := range utils.Chunk(uniqueIDs, aggregateInBatchLimit) {
		refs := make([]*firestore.DocumentRef, len(chunk))
		for i, id := range chunk {
			refs[i] = col.Doc(id)
		}
		docs, err := s.db.GetAll(ctx, refs)
		if err != nil {
			return nil, err
		}
		decoded, err := decodeAggregateDocs(docs)
		if err != nil {
			return nil, err
		}
		results = append(results, decoded...)
	}
	return results, nil
}

func (s *AggregateStore) ListAll(ctx context.Context) ([]domain.Aggregate, error) {
	if s.db == nil {
		return []domain.Aggregate{}, nil
	}
	docs, err := s.db.Collection(aggregatesCollection).Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeAggregateDocs(docs)
}

func (s *AggregateStore) ListBySessionID(ctx context.Context, sessionID string) ([]domain.Aggregate, error) {
	if s.db == nil || sessionID == "" {
		return []domain.Aggregate{}, nil
	}
	docs, err := s.db.Collection(aggregatesCollection).
		Where("sessionIds", "array-contains", sessionID).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeAggregateDocs(docs)
}

func (s *AggregateStore) ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error) {
	if s.db == nil || snapshotID == "" {
		return []domain.Aggregate{}, nil
	}
	q := s.db.Collection(aggregatesCollection).
		Where("snapshotIds", "array-contains", snapshotID)
	if gameMode != "" && gameMode != gamemode.All {
		q = q.Where("activityHistory.estimatedGameMode", "==", gameMode)
	}
	docs, err := q.Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeAggregateDocs(docs)
}

func (s *AggregateStore) ListByGameMode(ctx context.Context, gameMode string, limit int) ([]domain.Aggregate, error) {
	if s.db == nil {
		return []domain.Aggregate{}, nil
	}
	q := s.db.Collection(aggregatesCollection).Query
	if gameMode != "" && gameMode != gamemode.All {
		q = q.Where("activityHistory.estimatedGameMode", "==", gameMode)
	}
	if limit > 0 {
		q = q.Limit(limit)
	}
	docs, err := q.Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeAggregateDocs(docs)
}

type snapshotMergeTargetDoc struct {
	MergedIntoID *string `firestore:"mergedIntoId,omitempty"`
}

func getSnapshotMergeTargetTx(tx *firestore.Transaction, ref *firestore.DocumentRef) (string, bool, error) {
	doc, err := tx.Get(ref)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return "", false, nil
		}
		return "", false, err
	}
	var raw snapshotMergeTargetDoc
	if err := doc.DataTo(&raw); err != nil {
		return "", false, err
	}
	return ptr.Deref(raw.MergedIntoID), true, nil
}

func (s *AggregateStore) resolveActiveSnapshotLinksTx(tx *firestore.Transaction, links map[string]domain.SnapshotLink) (map[string]domain.SnapshotLink, bool, error) {
	col := s.db.Collection(snapshotsCollection)
	sourceIDs := set.NewOrdered[string]()
	for _, link := range links {
		if originID := link.OriginSnapshotID(); originID != "" {
			sourceIDs.Add(originID)
		}
	}
	if sourceIDs.Size() == 0 {
		return links, false, nil
	}

	mergedIntoByID := make(map[string]string, sourceIDs.Size())
	fetchBatch := func(ids []string) error {
		if len(ids) == 0 {
			return nil
		}
		refs := make([]*firestore.DocumentRef, len(ids))
		for i, id := range ids {
			refs[i] = col.Doc(id)
		}
		docs, err := tx.GetAll(refs)
		if err != nil {
			return err
		}
		for i, doc := range docs {
			if doc == nil || !doc.Exists() {
				continue
			}
			var raw snapshotMergeTargetDoc
			if err := doc.DataTo(&raw); err != nil {
				return err
			}
			mergedIntoByID[ids[i]] = ptr.Deref(raw.MergedIntoID)
		}
		return nil
	}

	firstHopIDs := sourceIDs.ToSlice()
	if err := fetchBatch(firstHopIDs); err != nil {
		return nil, false, err
	}

	secondHopSet := set.NewOrdered[string]()
	for _, srcID := range firstHopIDs {
		if direct := mergedIntoByID[srcID]; direct != "" {
			if _, loaded := mergedIntoByID[direct]; !loaded {
				secondHopSet.Add(direct)
			}
		}
	}
	if err := fetchBatch(secondHopSet.ToSlice()); err != nil {
		return nil, false, err
	}

	resolved, anyChanged := domain.ResolveActiveSnapshotLinks(links, mergedIntoByID)
	return resolved, anyChanged, nil
}

func (s *AggregateStore) snapshotCurrentlyMergedIntoTx(tx *firestore.Transaction, sourceID, expectedTargetID string) (bool, error) {
	if sourceID == "" || expectedTargetID == "" || sourceID == expectedTargetID {
		return false, nil
	}
	col := s.db.Collection(snapshotsCollection)
	directTarget, found, err := getSnapshotMergeTargetTx(tx, col.Doc(sourceID))
	if err != nil || !found || directTarget == "" {
		return false, err
	}
	mergedIntoByID := map[string]string{sourceID: directTarget}
	if directTarget != expectedTargetID {
		nextTarget, found, err := getSnapshotMergeTargetTx(tx, col.Doc(directTarget))
		if err != nil {
			return false, err
		}
		if found {
			mergedIntoByID[directTarget] = nextTarget
		}
	}
	return domain.IsSnapshotMergedInto(sourceID, expectedTargetID, mergedIntoByID), nil
}

func (s *AggregateStore) Create(ctx context.Context, agg domain.Aggregate) (domain.Aggregate, error) {
	col := s.db.Collection(aggregatesCollection)
	var ref *firestore.DocumentRef
	if agg.ID != "" {
		ref = col.Doc(agg.ID)
	} else {
		ref = col.NewDoc()
		agg.ID = ref.ID
	}
	var resolvedAgg domain.Aggregate
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		resolvedAgg = agg
		if len(agg.SnapshotLinks) > 0 {
			resolvedLinks, anyChanged, err := s.resolveActiveSnapshotLinksTx(tx, agg.SnapshotLinks)
			if err != nil {
				return err
			}
			if anyChanged {
				resolvedAgg.SnapshotLinks = resolvedLinks
				_, fromLinks, _ := resolvedAgg.MembershipIDsFromLinks()
				resolvedAgg.SnapshotIDs = fromLinks
			}
		}
		var checkpoints []goalCheckpointWrite
		if s.goalCheckpoints != nil && !resolvedAgg.ActivityDetails.IsPrivateCrucibleMatch() {
			for characterID, link := range resolvedAgg.SnapshotLinks {
				checkpoint, err := s.goalCheckpoints.planMatchCheckpoint(tx, characterID, link, resolvedAgg.ActivityDetails.Period)
				if err != nil {
					return err
				}
				checkpoints = append(checkpoints, checkpoint)
			}
		}
		raw := toAggregateDoc(resolvedAgg)
		if err := s.changeSnapshotMetrics(tx, doc, func(p *projectedStatsAggregateDoc) {
			*p = projectAggregateMetrics(raw)
		}); err != nil {
			return err
		}
		for _, checkpoint := range checkpoints {
			if err := checkpoint.apply(tx); err != nil {
				return err
			}
		}
		return tx.Set(ref, raw)
	})
	if err != nil {
		return domain.Aggregate{}, err
	}
	return resolvedAgg, nil
}

func (s *AggregateStore) MergeSessionActivity(
	ctx context.Context,
	aggregateID string,
	characterID string,
	link domain.SnapshotLink,
	perf domain.Performance,
	sessionIDs, snapshotIDs, characterIDs []string,
	estimatedGameMode string,
) (domain.SnapshotLink, []string, error) {
	if s.db == nil || aggregateID == "" {
		return link, snapshotIDs, nil
	}
	perfDoc := toInstancePerformanceDoc(perf)
	ref := s.db.Collection(aggregatesCollection).Doc(aggregateID)
	committedLink := link
	committedSnapshotIDs := snapshotIDs
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		resolvedMap, _, err := s.resolveActiveSnapshotLinksTx(tx, map[string]domain.SnapshotLink{characterID: link})
		if err != nil {
			return err
		}
		resolvedLink := resolvedMap[characterID]
		committedLink = resolvedLink
		hasExisting := doc != nil && doc.Exists()
		var existingAgg domain.Aggregate
		if hasExisting {
			existingAgg, err = decodeAggregateDoc(doc)
			if err != nil {
				return err
			}
		}
		plan := existingAgg.PlanSessionLinkUpdate(characterID, link, resolvedLink, snapshotIDs)
		if hasExisting {
			committedSnapshotIDs = plan.CommittedSnapshotIDs
		} else {
			committedSnapshotIDs = plan.ResolvedSnapshotIDs
		}

		linkDoc := toSnapshotLinkDoc(resolvedLink)
		var linkValue any = linkDoc
		if hasExisting {
			linkMap := map[string]any{
				"characterId":      linkDoc.CharacterID,
				"snapshotId":       linkDoc.SnapshotID,
				"confidenceLevel":  linkDoc.ConfidenceLevel,
				"confidenceSource": linkDoc.ConfidenceSource,
				"createdAt":        linkDoc.CreatedAt,
			}
			if linkDoc.OriginalSnapshotID != nil {
				linkMap["originalSnapshotId"] = *linkDoc.OriginalSnapshotID
			} else if plan.ClearOriginalSnapshotID {
				linkMap["originalSnapshotId"] = firestore.Delete
			}
			if linkDoc.SessionID != nil {
				linkMap["sessionId"] = *linkDoc.SessionID
			}
			if linkDoc.UserID != nil {
				linkMap["userId"] = *linkDoc.UserID
			}
			if linkDoc.DisplayName != nil {
				linkMap["displayName"] = *linkDoc.DisplayName
			}
			if linkDoc.CharacterClass != nil {
				linkMap["characterClass"] = *linkDoc.CharacterClass
			}
			if linkDoc.EmblemURL != nil {
				linkMap["emblemUrl"] = *linkDoc.EmblemURL
			}
			linkValue = linkMap
		}
		savedPerformance := perfDoc
		if !perf.FireteamContext.Known() && hasExisting {
			value, _ := doc.DataAtPath(firestore.FieldPath{"performance", characterID, "fireteamContext"})
			saved, _ := value.(string)
			if previous := domain.FireteamContext(saved); previous.Known() {
				savedPerformance.FireteamContext = previous
			}
		}
		transactionUpdates := map[string]any{
			"snapshotLinks": map[string]any{
				characterID: linkValue,
			},
			"performance": map[string]any{
				characterID: savedPerformance,
			},
		}
		if len(sessionIDs) > 0 {
			transactionUpdates["sessionIds"] = firestore.ArrayUnion(toAnySlice(sessionIDs)...)
		}
		if hasExisting && plan.RebuildSnapshotIDs {
			transactionUpdates["snapshotIds"] = plan.CommittedSnapshotIDs
		} else if len(plan.ResolvedSnapshotIDs) > 0 {
			transactionUpdates["snapshotIds"] = firestore.ArrayUnion(toAnySlice(plan.ResolvedSnapshotIDs)...)
		}
		if len(characterIDs) > 0 {
			transactionUpdates["characterIds"] = firestore.ArrayUnion(toAnySlice(characterIDs)...)
		}
		if estimatedGameMode != "" {
			transactionUpdates["activityHistory"] = map[string]any{
				"estimatedGameMode": estimatedGameMode,
			}
		}
		var checkpoint goalCheckpointWrite
		if s.goalCheckpoints != nil && doc != nil && doc.Exists() {
			value, _ := doc.DataAt("activityHistory.period")
			period, _ := value.(time.Time)
			checkpoint, err = s.goalCheckpoints.planMatchCheckpoint(tx, characterID, resolvedLink, period)
			if err != nil {
				return err
			}
		}
		if err := s.changeSnapshotMetrics(tx, doc, func(p *projectedStatsAggregateDoc) {
			p.CharacterIDs = utils.UnionNonZero(p.CharacterIDs, characterIDs)
			if estimatedGameMode != "" {
				p.Activity.EstimatedGameMode = estimatedGameMode
			}
			if p.SnapshotLinks == nil {
				p.SnapshotLinks = make(map[string]projectedStatsLinkDoc)
			}
			p.SnapshotLinks[characterID] = projectedStatsLinkDoc{SnapshotID: ptr.Deref(linkDoc.SnapshotID)}
			if p.Performance == nil {
				p.Performance = make(map[string]projectedStatsPerfDoc)
			}
			p.Performance[characterID] = projectMetricsPerformance(perfDoc.PlayerStats)
		}); err != nil {
			return err
		}
		if err := checkpoint.apply(tx); err != nil {
			return err
		}
		return tx.Set(ref, transactionUpdates, firestore.MergeAll)
	})
	if err != nil {
		return domain.SnapshotLink{}, nil, err
	}
	return committedLink, committedSnapshotIDs, nil
}

type snapshotLinkApplyOutcome uint8

const (
	snapshotLinkUnchanged snapshotLinkApplyOutcome = iota
	snapshotLinkUpdated
	snapshotLinkGuardRejected
)

func (s *AggregateStore) applySnapshotLinkPlan(
	ctx context.Context,
	aggregateID string,
	characterID string,
	guardFn func(*firestore.Transaction) (bool, error),
	planFn func(domain.Aggregate) domain.SnapshotRebindPlan,
) (snapshotLinkApplyOutcome, error) {
	docRef := s.db.Collection(aggregatesCollection).Doc(aggregateID)
	outcome := snapshotLinkUnchanged
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		outcome = snapshotLinkUnchanged
		doc, err := tx.Get(docRef)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return domain.ErrAggregateNotFound
			}
			return err
		}
		if guardFn != nil {
			allowed, err := guardFn(tx)
			if err != nil {
				return err
			}
			if !allowed {
				outcome = snapshotLinkGuardRejected
				return nil
			}
		}
		agg, err := decodeAggregateDoc(doc)
		if err != nil {
			return err
		}
		plan := planFn(agg)
		if !plan.Changed {
			return nil
		}
		ids := plan.SnapshotIDs
		if ids == nil {
			ids = []string{}
		}
		updates := []firestore.Update{
			{
				Path:  "snapshotIds",
				Value: ids,
			},
			{
				FieldPath: firestore.FieldPath{"snapshotLinks", characterID},
				Value:     toSnapshotLinkDoc(plan.UpdatedLink),
			},
		}
		if err := s.changeSnapshotMetrics(tx, doc, func(p *projectedStatsAggregateDoc) {
			if p.SnapshotLinks == nil {
				p.SnapshotLinks = make(map[string]projectedStatsLinkDoc)
			}
			p.SnapshotLinks[characterID] = projectedStatsLinkDoc{SnapshotID: plan.UpdatedLink.SnapshotID}
		}); err != nil {
			return err
		}
		if err := tx.Update(docRef, updates); err != nil {
			return err
		}
		outcome = snapshotLinkUpdated
		return nil
	})
	if err != nil {
		return snapshotLinkUnchanged, err
	}
	return outcome, nil
}

func (s *AggregateStore) RebindSnapshotLink(
	ctx context.Context,
	aggregateID string,
	characterID string,
	sourceSnapshotID string,
	targetSnapshotID string,
) (bool, error) {
	if s.db == nil || aggregateID == "" || characterID == "" || sourceSnapshotID == "" || targetSnapshotID == "" || sourceSnapshotID == targetSnapshotID {
		return false, nil
	}
	outcome, err := s.applySnapshotLinkPlan(
		ctx,
		aggregateID,
		characterID,
		func(tx *firestore.Transaction) (bool, error) {
			return s.snapshotCurrentlyMergedIntoTx(tx, sourceSnapshotID, targetSnapshotID)
		},
		func(agg domain.Aggregate) domain.SnapshotRebindPlan {
			return agg.RebindSnapshot(characterID, sourceSnapshotID, targetSnapshotID)
		},
	)
	return outcome == snapshotLinkUpdated, err
}

func (s *AggregateStore) snapshotActiveForRestoreTx(tx *firestore.Transaction, snapshotID string, now time.Time) (bool, error) {
	srcRaw, err := getSnapshotDocTx(tx, s.db.Collection(snapshotsCollection).Doc(snapshotID), domain.ErrSnapshotNotFound)
	if errors.Is(err, domain.ErrSnapshotNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return snapshotActiveForRestore(srcRaw, now), nil
}

func snapshotActiveForRestore(raw snapshotDoc, now time.Time) bool {
	snap := domain.CharacterSnapshot{MergedIntoID: ptr.Deref(raw.MergedIntoID)}
	return snap.IsRestoreEligible(raw.isDeleteFenced(now))
}

func (s *AggregateStore) RestoreSnapshotLink(
	ctx context.Context,
	aggregateID string,
	characterID string,
	mergedIntoID string,
	restoredSnapshotID string,
) (bool, error) {
	if s.db == nil || aggregateID == "" || !domain.CanRestoreSnapshotLink(characterID, mergedIntoID, restoredSnapshotID) {
		return false, nil
	}
	outcome, err := s.applySnapshotLinkPlan(
		ctx,
		aggregateID,
		characterID,
		func(tx *firestore.Transaction) (bool, error) {
			return s.snapshotActiveForRestoreTx(tx, restoredSnapshotID, time.Now().UTC())
		},
		func(agg domain.Aggregate) domain.SnapshotRebindPlan {
			return agg.RestoreSnapshot(characterID, mergedIntoID, restoredSnapshotID)
		},
	)
	return outcome == snapshotLinkUpdated, err
}

func buildDetachSnapshotUpdates(snapshotID string, clearSnapshotCharIDs, clearOriginalSnapshotCharIDs []string) []firestore.Update {
	updates := make([]firestore.Update, 0, 1+len(clearSnapshotCharIDs)+len(clearOriginalSnapshotCharIDs))
	updates = append(updates, firestore.Update{
		Path:  "snapshotIds",
		Value: firestore.ArrayRemove(snapshotID),
	})
	for _, charID := range clearSnapshotCharIDs {
		if charID == "" {
			continue
		}
		updates = append(updates, firestore.Update{
			FieldPath: firestore.FieldPath{"snapshotLinks", charID, "snapshotId"},
			Value:     firestore.Delete,
		})
	}
	for _, charID := range clearOriginalSnapshotCharIDs {
		if charID == "" {
			continue
		}
		updates = append(updates, firestore.Update{
			FieldPath: firestore.FieldPath{"snapshotLinks", charID, "originalSnapshotId"},
			Value:     firestore.Delete,
		})
	}
	return updates
}

func (s *AggregateStore) DetachSnapshot(
	ctx context.Context,
	aggregateID string,
	snapshotID string,
	clearSnapshotCharIDs, clearOriginalSnapshotCharIDs []string,
) error {
	if s.db == nil || aggregateID == "" {
		return nil
	}
	updates := buildDetachSnapshotUpdates(snapshotID, clearSnapshotCharIDs, clearOriginalSnapshotCharIDs)
	if err := s.updateAggregateWithMetrics(ctx, aggregateID, updates, clearSnapshotMetricsLinks(clearSnapshotCharIDs)); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrAggregateNotFound
		}
		return err
	}
	return nil
}

func buildDetachSessionUpdates(sessionID string, clearSessionCharIDs, removeCharIDs []string) []firestore.Update {
	nonEmptyRemove := make([]string, 0, len(removeCharIDs))
	for _, charID := range removeCharIDs {
		if charID != "" {
			nonEmptyRemove = append(nonEmptyRemove, charID)
		}
	}

	updates := make([]firestore.Update, 0, 2+len(clearSessionCharIDs)+2*len(nonEmptyRemove))
	updates = append(updates, firestore.Update{
		Path:  "sessionIds",
		Value: firestore.ArrayRemove(sessionID),
	})
	for _, charID := range clearSessionCharIDs {
		if charID == "" {
			continue
		}
		updates = append(updates, firestore.Update{
			FieldPath: firestore.FieldPath{"snapshotLinks", charID, "sessionId"},
			Value:     firestore.Delete,
		})
	}
	if len(nonEmptyRemove) > 0 {
		updates = append(updates, firestore.Update{
			Path:  "characterIds",
			Value: firestore.ArrayRemove(toAnySlice(nonEmptyRemove)...),
		})
		for _, charID := range nonEmptyRemove {
			updates = append(updates,
				firestore.Update{
					FieldPath: firestore.FieldPath{"snapshotLinks", charID},
					Value:     firestore.Delete,
				},
				firestore.Update{
					FieldPath: firestore.FieldPath{"performance", charID},
					Value:     firestore.Delete,
				},
			)
		}
	}
	return updates
}

func (s *AggregateStore) DetachSession(
	ctx context.Context,
	aggregateID string,
	sessionID string,
	clearSessionCharIDs, removeCharIDs []string,
) error {
	if s.db == nil || aggregateID == "" {
		return nil
	}
	updates := buildDetachSessionUpdates(sessionID, clearSessionCharIDs, removeCharIDs)
	if err := s.updateAggregateWithMetrics(ctx, aggregateID, updates, clearSnapshotMetricsLinks(removeCharIDs)); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrAggregateNotFound
		}
		return err
	}
	return nil
}

func (s *AggregateStore) StampSnapshotLinkParticipants(
	ctx context.Context,
	aggregateID string,
	participants map[string]domain.SnapshotLinkParticipant,
) error {
	if s.db == nil || aggregateID == "" || len(participants) == 0 {
		return nil
	}
	charIDs := make([]string, 0, len(participants))
	for charID := range participants {
		if charID != "" {
			charIDs = append(charIDs, charID)
		}
	}
	slices.Sort(charIDs)

	updates := make([]firestore.Update, 0, len(charIDs)*4)
	for _, charID := range charIDs {
		meta := participants[charID]
		if meta.UserID != "" {
			updates = append(updates, firestore.Update{
				FieldPath: firestore.FieldPath{"snapshotLinks", charID, "userId"},
				Value:     meta.UserID,
			})
		}
		if meta.DisplayName != "" {
			updates = append(updates, firestore.Update{
				FieldPath: firestore.FieldPath{"snapshotLinks", charID, "displayName"},
				Value:     meta.DisplayName,
			})
		}
		if meta.CharacterClass != "" {
			updates = append(updates, firestore.Update{
				FieldPath: firestore.FieldPath{"snapshotLinks", charID, "characterClass"},
				Value:     meta.CharacterClass,
			})
		}
		if meta.EmblemURL != "" {
			updates = append(updates, firestore.Update{
				FieldPath: firestore.FieldPath{"snapshotLinks", charID, "emblemUrl"},
				Value:     meta.EmblemURL,
			})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	if _, err := s.db.Collection(aggregatesCollection).Doc(aggregateID).Update(ctx, updates); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrAggregateNotFound
		}
		return err
	}
	return nil
}

func (s *AggregateStore) BackfillMembershipIDs(
	ctx context.Context,
	aggregateID string,
	sessionIDs, snapshotIDs, characterIDs []string,
) error {
	if s.db == nil || aggregateID == "" {
		return nil
	}
	updates := make([]firestore.Update, 0, 3)
	if len(sessionIDs) > 0 {
		updates = append(updates, firestore.Update{
			Path:  "sessionIds",
			Value: firestore.ArrayUnion(toAnySlice(sessionIDs)...),
		})
	}
	if len(snapshotIDs) > 0 {
		updates = append(updates, firestore.Update{
			Path:  "snapshotIds",
			Value: firestore.ArrayUnion(toAnySlice(snapshotIDs)...),
		})
	}
	if len(characterIDs) > 0 {
		updates = append(updates, firestore.Update{
			Path:  "characterIds",
			Value: firestore.ArrayUnion(toAnySlice(characterIDs)...),
		})
	}
	if len(updates) == 0 {
		return nil
	}
	var change func(*projectedStatsAggregateDoc)
	if len(characterIDs) > 0 {
		change = func(p *projectedStatsAggregateDoc) {
			p.CharacterIDs = utils.UnionNonZero(p.CharacterIDs, characterIDs)
		}
	}
	if err := s.updateAggregateWithMetrics(ctx, aggregateID, updates, change); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrAggregateNotFound
		}
		return err
	}
	return nil
}

func (s *AggregateStore) Delete(ctx context.Context, aggregateID string) error {
	if s.db == nil || aggregateID == "" {
		return nil
	}
	ref := s.db.Collection(aggregatesCollection).Doc(aggregateID)
	return s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		if err := s.changeSnapshotMetrics(tx, doc, clearAllSnapshotMetricsLinks); err != nil {
			return err
		}
		return tx.Delete(ref)
	})
}

func (s *AggregateStore) RebindSnapshotLinks(ctx context.Context, characterID string, sourceSnapshotIDs []string, targetSnapshotID string) (int, error) {
	uniqueSources := utils.UniqueNonZero(sourceSnapshotIDs)
	if s.db == nil || characterID == "" || len(uniqueSources) == 0 || targetSnapshotID == "" {
		return 0, nil
	}
	filteredSources := make([]string, 0, len(uniqueSources))
	for _, srcID := range uniqueSources {
		if srcID != targetSnapshotID {
			filteredSources = append(filteredSources, srcID)
		}
	}
	if len(filteredSources) == 0 {
		return 0, nil
	}

	seenAggs := set.New[string]()
	var aggs []domain.Aggregate
	for _, chunk := range utils.Chunk(filteredSources, aggregateInBatchLimit) {
		docs, err := s.db.Collection(aggregatesCollection).
			Where("snapshotIds", "array-contains-any", chunk).
			Documents(ctx).GetAll()
		if err != nil {
			return 0, err
		}
		decoded, err := decodeAggregateDocs(docs)
		if err != nil {
			return 0, err
		}
		for _, agg := range decoded {
			if seenAggs.Contains(agg.ID) {
				continue
			}
			seenAggs.Add(agg.ID)
			aggs = append(aggs, agg)
		}
	}

	updated := 0
	rejectedSources := set.New[string]()
	for _, agg := range aggs {
		srcID := agg.SnapshotLinks[characterID].SnapshotID
		if srcID == "" || srcID == targetSnapshotID || rejectedSources.Contains(srcID) || !slices.Contains(filteredSources, srcID) {
			continue
		}
		if !agg.RebindSnapshot(characterID, srcID, targetSnapshotID).Changed {
			continue
		}
		outcome, err := s.applySnapshotLinkPlan(
			ctx,
			agg.ID,
			characterID,
			func(tx *firestore.Transaction) (bool, error) {
				return s.snapshotCurrentlyMergedIntoTx(tx, srcID, targetSnapshotID)
			},
			func(a domain.Aggregate) domain.SnapshotRebindPlan {
				return a.RebindSnapshot(characterID, srcID, targetSnapshotID)
			},
		)
		if err != nil {
			if errors.Is(err, domain.ErrAggregateNotFound) {
				continue
			}
			return updated, fmt.Errorf("failed to rebind snapshot link on aggregate %s: %w", agg.ID, err)
		}
		if outcome == snapshotLinkGuardRejected {
			rejectedSources.Add(srcID)
			continue
		}
		if outcome == snapshotLinkUpdated {
			updated++
		}
	}
	clog.Group(ctx, "aggregateStore.rebindSnapshotLinks").Fields(clog.Fields{
		"characterId":       characterID,
		"sourceSnapshotIds": filteredSources,
		"targetSnapshotId":  targetSnapshotID,
		"updatedAggregates": updated,
	})
	return updated, nil
}

// RebindSnapshotLinksForMakePrimary rebinds every aggregate currently linked
// to oldPrimaryID onto newPrimaryID for characterID, preserving provenance.
func (s *AggregateStore) RebindSnapshotLinksForMakePrimary(
	ctx context.Context,
	characterID, oldPrimaryID, newPrimaryID string,
) (int, error) {
	if s.db == nil || !domain.CanMakePrimarySnapshotLink(characterID, oldPrimaryID, newPrimaryID) {
		return 0, nil
	}
	updated := 0
	defer func() {
		clog.Group(ctx, "aggregateStore.rebindSnapshotLinksForMakePrimary").Fields(clog.Fields{
			"characterId":       characterID,
			"oldPrimaryId":      oldPrimaryID,
			"newPrimaryId":      newPrimaryID,
			"updatedAggregates": updated,
		})
	}()

	docs, err := s.db.Collection(aggregatesCollection).
		WherePath(firestore.FieldPath{"snapshotLinks", characterID, "snapshotId"}, "==", oldPrimaryID).
		Select().
		Documents(ctx).GetAll()
	if err != nil {
		return 0, err
	}
	snapshots := s.db.Collection(snapshotsCollection)
	primaryRefs := []*firestore.DocumentRef{snapshots.Doc(newPrimaryID), snapshots.Doc(oldPrimaryID)}
	for _, doc := range docs {
		aggregateID := doc.Ref.ID
		outcome, err := s.applySnapshotLinkPlan(
			ctx,
			aggregateID,
			characterID,
			func(tx *firestore.Transaction) (bool, error) {
				now := time.Now().UTC()
				primaries, err := tx.GetAll(primaryRefs)
				if err != nil {
					if status.Code(err) == codes.NotFound {
						return false, nil
					}
					return false, err
				}
				newSnap, oldSnap := primaries[0], primaries[1]
				if !newSnap.Exists() {
					return false, nil
				}
				var newRaw snapshotDoc
				if err := newSnap.DataTo(&newRaw); err != nil {
					return false, err
				}
				if !snapshotActiveForRestore(newRaw, now) || !oldSnap.Exists() {
					return false, nil
				}
				var oldRaw snapshotDoc
				if err := oldSnap.DataTo(&oldRaw); err != nil {
					return false, err
				}
				return oldRaw.MergedIntoID != nil && *oldRaw.MergedIntoID == newPrimaryID && !oldRaw.isDeleteFenced(now), nil
			},
			func(a domain.Aggregate) domain.SnapshotRebindPlan {
				return a.MakePrimarySnapshot(characterID, oldPrimaryID, newPrimaryID)
			},
		)
		if err != nil {
			if errors.Is(err, domain.ErrAggregateNotFound) {
				continue
			}
			return updated, fmt.Errorf("failed to rebind snapshot link on aggregate %s: %w", aggregateID, err)
		}
		if outcome == snapshotLinkGuardRejected {
			break
		}
		if outcome == snapshotLinkUpdated {
			updated++
		}
	}
	return updated, nil
}

func (s *AggregateStore) RestoreSnapshotLinks(ctx context.Context, characterID, restoredSnapshotID string) (int, error) {
	if s.db == nil || characterID == "" || restoredSnapshotID == "" {
		return 0, nil
	}
	docs, err := s.db.Collection(aggregatesCollection).
		WherePath(firestore.FieldPath{"snapshotLinks", characterID, "originalSnapshotId"}, "==", restoredSnapshotID).
		Documents(ctx).GetAll()
	if err != nil {
		return 0, err
	}
	aggs, err := decodeAggregateDocs(docs)
	if err != nil {
		return 0, err
	}
	updated, err := coresnapshot.RestoreAggregateLinks(
		aggs,
		characterID,
		restoredSnapshotID,
		func(aggregateID string) (coresnapshot.RestoreLinkStepResult, error) {
			outcome, err := s.applySnapshotLinkPlan(
				ctx,
				aggregateID,
				characterID,
				func(tx *firestore.Transaction) (bool, error) {
					return s.snapshotActiveForRestoreTx(tx, restoredSnapshotID, time.Now().UTC())
				},
				func(a domain.Aggregate) domain.SnapshotRebindPlan {
					return a.RestoreSnapshot(characterID, a.SnapshotLinks[characterID].SnapshotID, restoredSnapshotID)
				},
			)
			if err != nil {
				if errors.Is(err, domain.ErrAggregateNotFound) {
					return coresnapshot.RestoreLinkAggregateMissing, nil
				}
				return coresnapshot.RestoreLinkUnchanged, err
			}
			switch outcome {
			case snapshotLinkGuardRejected:
				return coresnapshot.RestoreLinkGuardRejected, nil
			case snapshotLinkUpdated:
				return coresnapshot.RestoreLinkUpdated, nil
			default:
				return coresnapshot.RestoreLinkUnchanged, nil
			}
		},
	)
	if err != nil {
		return updated, err
	}
	clog.Group(ctx, "aggregateStore.restoreSnapshotLinks").Fields(clog.Fields{
		"characterId":        characterID,
		"restoredSnapshotId": restoredSnapshotID,
		"updatedAggregates":  updated,
	})
	return updated, nil
}

func (s *AggregateStore) RemoveSnapshotLinks(ctx context.Context, snapshotID string) error {
	if s.db == nil || snapshotID == "" {
		return nil
	}
	aggs, err := s.ListBySnapshotID(ctx, snapshotID, "")
	if err != nil {
		return fmt.Errorf("failed to query aggregates for snapshot %s: %w", snapshotID, err)
	}

	deletedOrphans := 0
	updatedCount := 0
	for _, agg := range aggs {
		docRef := s.db.Collection(aggregatesCollection).Doc(agg.ID)
		var txDeletedOrphan, txUpdated bool
		err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
			txDeletedOrphan = false
			txUpdated = false
			doc, err := tx.Get(docRef)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					return nil
				}
				return err
			}
			freshAgg, err := decodeAggregateDoc(doc)
			if err != nil {
				return err
			}
			plan := freshAgg.RemoveSnapshot(snapshotID)
			if !slices.Contains(freshAgg.SnapshotIDs, snapshotID) &&
				len(plan.ClearSnapshotCharIDs) == 0 &&
				len(plan.ClearOriginalSnapshotCharIDs) == 0 {
				return nil
			}
			if plan.Cleaned.IsOrphaned() {
				if err := s.changeSnapshotMetrics(tx, doc, clearAllSnapshotMetricsLinks); err != nil {
					return err
				}
				if err := tx.Delete(docRef); err != nil {
					return err
				}
				txDeletedOrphan = true
				return nil
			}
			updates := buildDetachSnapshotUpdates(snapshotID, plan.ClearSnapshotCharIDs, plan.ClearOriginalSnapshotCharIDs)
			if change := clearSnapshotMetricsLinks(plan.ClearSnapshotCharIDs); change != nil {
				if err := s.changeSnapshotMetrics(tx, doc, change); err != nil {
					return err
				}
			}
			if err := tx.Update(docRef, updates); err != nil {
				return err
			}
			txUpdated = true
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to remove snapshot %s from aggregate %s: %w", snapshotID, agg.ID, err)
		}
		if txDeletedOrphan {
			deletedOrphans++
		} else if txUpdated {
			updatedCount++
		}
	}
	clog.Group(ctx, "aggregateStore.removeSnapshotLinks").Fields(clog.Fields{
		"snapshotId":         snapshotID,
		"affectedAggregates": len(aggs),
		"deletedOrphans":     deletedOrphans,
		"updatedAggregates":  updatedCount,
	})
	return nil
}

func (s *AggregateStore) RemoveSessionLinks(ctx context.Context, sessionID string) ([]string, error) {
	if s.db == nil || sessionID == "" {
		return nil, nil
	}
	aggs, err := s.ListBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("failed to query aggregates for session %s: %w", sessionID, err)
	}

	deletedOrphans := 0
	updatedCount := 0
	survivingSiblings := set.NewOrdered[string]()
	for _, agg := range aggs {
		docRef := s.db.Collection(aggregatesCollection).Doc(agg.ID)
		var txDeletedOrphan, txUpdated bool
		var txSurviving []string
		err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
			txDeletedOrphan = false
			txUpdated = false
			txSurviving = nil
			doc, err := tx.Get(docRef)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					return nil
				}
				return err
			}
			freshAgg, err := decodeAggregateDoc(doc)
			if err != nil {
				return err
			}
			plan := freshAgg.DetachSession(sessionID)
			if !slices.Contains(freshAgg.SessionIDs, sessionID) &&
				len(plan.ClearSessionCharIDs) == 0 &&
				len(plan.RemoveCharIDs) == 0 {
				return nil
			}
			if plan.Cleaned.IsOrphaned() {
				if err := s.changeSnapshotMetrics(tx, doc, clearAllSnapshotMetricsLinks); err != nil {
					return err
				}
				if err := tx.Delete(docRef); err != nil {
					return err
				}
				txDeletedOrphan = true
				return nil
			}
			updates := buildDetachSessionUpdates(sessionID, plan.ClearSessionCharIDs, plan.RemoveCharIDs)
			if change := clearSnapshotMetricsLinks(plan.RemoveCharIDs); change != nil {
				if err := s.changeSnapshotMetrics(tx, doc, change); err != nil {
					return err
				}
			}
			if err := tx.Update(docRef, updates); err != nil {
				return err
			}
			txUpdated = true
			txSurviving = plan.SurvivingSessionIDs
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to remove session %s from aggregate %s: %w", sessionID, agg.ID, err)
		}
		if txDeletedOrphan {
			deletedOrphans++
		} else if txUpdated {
			updatedCount++
			for _, siblingID := range txSurviving {
				survivingSiblings.Add(siblingID)
			}
		}
	}

	siblings := survivingSiblings.ToSlice()
	clog.Group(ctx, "aggregateStore.removeSessionLinks").Fields(clog.Fields{
		"sessionId":                sessionID,
		"affectedAggregates":       len(aggs),
		"deletedOrphans":           deletedOrphans,
		"updatedAggregates":        updatedCount,
		"survivingSiblingSessions": len(siblings),
	})
	return siblings, nil
}

func (s *AggregateStore) updateAggregateWithMetrics(ctx context.Context, aggregateID string, updates []firestore.Update, change func(*projectedStatsAggregateDoc)) error {
	ref := s.db.Collection(aggregatesCollection).Doc(aggregateID)
	if change == nil {
		_, err := ref.Update(ctx, updates)
		return err
	}
	return s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(ref)
		if err != nil {
			return err
		}
		if err := s.changeSnapshotMetrics(tx, doc, change); err != nil {
			return err
		}
		return tx.Update(ref, updates)
	})
}

func decodeAggregateDocs(docs []*firestore.DocumentSnapshot) ([]domain.Aggregate, error) {
	results := make([]domain.Aggregate, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		agg, err := decodeAggregateDoc(doc)
		if err != nil {
			return nil, err
		}
		results = append(results, agg)
	}
	return results, nil
}

func decodeAggregateDoc(doc *firestore.DocumentSnapshot) (domain.Aggregate, error) {
	var raw aggregateDoc
	if err := doc.DataTo(&raw); err != nil {
		return domain.Aggregate{}, err
	}
	if raw.ID == "" && doc.Ref != nil {
		raw.ID = doc.Ref.ID
	}
	return fromAggregateDoc(raw), nil
}

func toAggregateDoc(agg domain.Aggregate) aggregateDoc {
	links := make(map[string]snapshotLinkDoc, len(agg.SnapshotLinks))
	for charID, link := range agg.SnapshotLinks {
		links[charID] = toSnapshotLinkDoc(link)
	}
	perfs := make(map[string]instancePerformanceDoc, len(agg.Performance))
	for charID, perf := range agg.Performance {
		perfs[charID] = toInstancePerformanceDoc(perf)
	}
	characterIDs := agg.CharacterIDs
	if characterIDs == nil {
		characterIDs = []string{}
	}
	sessionIDs := agg.SessionIDs
	if sessionIDs == nil {
		sessionIDs = []string{}
	}
	snapshotIDs := agg.SnapshotIDs
	if snapshotIDs == nil {
		snapshotIDs = []string{}
	}
	return aggregateDoc{
		ID:              agg.ID,
		ActivityID:      agg.ActivityID,
		ActivityHistory: toActivityHistoryDoc(agg.ActivityDetails),
		CharacterIDs:    characterIDs,
		SessionIDs:      sessionIDs,
		SnapshotIDs:     snapshotIDs,
		SnapshotLinks:   links,
		Performance:     perfs,
		CreatedAt:       agg.CreatedAt,
	}
}

func fromAggregateDoc(raw aggregateDoc) domain.Aggregate {
	links := make(map[string]domain.SnapshotLink, len(raw.SnapshotLinks))
	for charID, link := range raw.SnapshotLinks {
		links[charID] = fromSnapshotLinkDoc(link)
	}
	perfs := make(map[string]domain.Performance, len(raw.Performance))
	for charID, perf := range raw.Performance {
		perfs[charID] = fromInstancePerformanceDoc(perf)
	}
	return domain.Aggregate{
		ID:              raw.ID,
		ActivityID:      raw.ActivityID,
		ActivityDetails: fromActivityHistoryDoc(raw.ActivityHistory),
		CharacterIDs:    raw.CharacterIDs,
		SessionIDs:      raw.SessionIDs,
		SnapshotIDs:     raw.SnapshotIDs,
		SnapshotLinks:   links,
		Performance:     perfs,
		CreatedAt:       raw.CreatedAt,
	}
}

func toActivityHistoryDoc(info domain.ActivityInfo) activityHistoryDoc {
	doc := activityHistoryDoc{
		Activity:          info.Activity,
		ActivityHash:      info.ActivityHash,
		ActivityIcon:      info.ActivityIcon,
		Description:       info.Description,
		EstimatedGameMode: ptr.NonEmpty(info.EstimatedGameMode),
		ImageURL:          info.ImageURL,
		InstanceID:        info.InstanceID,
		Location:          info.Location,
		Mode:              ptr.NonEmpty(info.Mode),
		Period:            info.Period,
		ReferenceID:       info.ReferenceID,
	}
	if info.HasIsPrivate {
		v := info.IsPrivate
		doc.IsPrivate = &v
	}
	return doc
}

func fromActivityHistoryDoc(raw activityHistoryDoc) domain.ActivityInfo {
	info := domain.ActivityInfo{
		Activity:          raw.Activity,
		ActivityHash:      raw.ActivityHash,
		ActivityIcon:      raw.ActivityIcon,
		Description:       raw.Description,
		EstimatedGameMode: ptr.Deref(raw.EstimatedGameMode),
		ImageURL:          raw.ImageURL,
		InstanceID:        raw.InstanceID,
		Location:          raw.Location,
		Mode:              ptr.Deref(raw.Mode),
		Period:            raw.Period,
		ReferenceID:       raw.ReferenceID,
	}
	if raw.IsPrivate != nil {
		info.IsPrivate = *raw.IsPrivate
		info.HasIsPrivate = true
	}
	return info
}

func toSnapshotLinkDoc(link domain.SnapshotLink) snapshotLinkDoc {
	return snapshotLinkDoc{
		CharacterID:        link.CharacterID,
		SnapshotID:         ptr.NonEmpty(link.SnapshotID),
		OriginalSnapshotID: ptr.NonEmpty(link.OriginalSnapshotID),
		SessionID:          ptr.NonEmpty(link.SessionID),
		ConfidenceLevel:    string(link.ConfidenceLevel),
		ConfidenceSource:   string(link.ConfidenceSource),
		CreatedAt:          link.CreatedAt,
		UserID:             ptr.NonEmpty(link.UserID),
		DisplayName:        ptr.NonEmpty(link.DisplayName),
		CharacterClass:     ptr.NonEmpty(link.CharacterClass),
		EmblemURL:          ptr.NonEmpty(link.EmblemURL),
	}
}

func fromSnapshotLinkDoc(raw snapshotLinkDoc) domain.SnapshotLink {
	return domain.SnapshotLink{
		CharacterID:        raw.CharacterID,
		SnapshotID:         ptr.Deref(raw.SnapshotID),
		OriginalSnapshotID: ptr.Deref(raw.OriginalSnapshotID),
		SessionID:          ptr.Deref(raw.SessionID),
		ConfidenceLevel:    domain.ConfidenceLevel(raw.ConfidenceLevel),
		ConfidenceSource:   domain.ConfidenceSource(raw.ConfidenceSource),
		CreatedAt:          raw.CreatedAt,
		UserID:             ptr.Deref(raw.UserID),
		DisplayName:        ptr.Deref(raw.DisplayName),
		CharacterClass:     ptr.Deref(raw.CharacterClass),
		EmblemURL:          ptr.Deref(raw.EmblemURL),
	}
}

func toInstancePerformanceDoc(perf domain.Performance) instancePerformanceDoc {
	weapons := make(map[string]weaponInstanceMetricsDoc, len(perf.Weapons))
	for k, w := range perf.Weapons {
		weapons[k] = toWeaponMetricsDoc(w)
	}
	var extra *map[string]uniqueStatValueDoc
	if len(perf.Extra) > 0 {
		m := toUniqueStatsDocMap(perf.Extra)
		extra = &m
	}
	return instancePerformanceDoc{
		FireteamContext: perf.FireteamContext,
		PlayerStats:     toPlayerStatsDoc(perf.PlayerStats),
		Weapons:         weapons,
		Extra:           extra,
		HasWeaponStats:  perf.HasWeaponStats,
	}
}

func fromInstancePerformanceDoc(raw instancePerformanceDoc) domain.Performance {
	weapons := make(map[string]domain.WeaponMetrics, len(raw.Weapons))
	for k, w := range raw.Weapons {
		weapons[k] = fromWeaponMetricsDoc(w)
	}
	var extra map[string]domain.UniqueStatValue
	if raw.Extra != nil {
		extra = fromUniqueStatsDocMap(*raw.Extra)
	}
	return domain.Performance{
		FireteamContext: raw.FireteamContext,
		PlayerStats:     fromPlayerStatsDoc(raw.PlayerStats),
		Weapons:         weapons,
		Extra:           extra,
		HasWeaponStats:  raw.HasWeaponStats,
	}
}

func toPlayerStatsDoc(ps domain.PlayerStats) playerStatsDoc {
	return playerStatsDoc{
		Assists:    toStatValuePairDocPtr(ps.Assists),
		Deaths:     toStatValuePairDocPtr(ps.Deaths),
		FireTeamID: toStatValuePairDocPtr(ps.FireteamID),
		KD:         toStatValuePairDocPtr(ps.KD),
		KDA:        toStatValuePairDocPtr(ps.KDA),
		Kills:      toStatValuePairDocPtr(ps.Kills),
		Standing:   toStatValuePairDocPtr(ps.Standing),
		Team:       toStatValuePairDocPtr(ps.Team),
		TimePlayed: toStatValuePairDocPtr(ps.TimePlayed),
	}
}

func fromPlayerStatsDoc(raw playerStatsDoc) domain.PlayerStats {
	return domain.PlayerStats{
		Assists:    fromStatValuePairDocPtr(raw.Assists),
		Deaths:     fromStatValuePairDocPtr(raw.Deaths),
		FireteamID: fromStatValuePairDocPtr(raw.FireTeamID),
		KD:         fromStatValuePairDocPtr(raw.KD),
		KDA:        fromStatValuePairDocPtr(raw.KDA),
		Kills:      fromStatValuePairDocPtr(raw.Kills),
		Standing:   fromStatValuePairDocPtr(raw.Standing),
		Team:       fromStatValuePairDocPtr(raw.Team),
		TimePlayed: fromStatValuePairDocPtr(raw.TimePlayed),
	}
}

func toStatValuePairDocPtr(p domain.StatValuePair) *statsValuePairDoc {
	if !p.Present {
		return nil
	}
	v := p.Value
	dv := p.DisplayValue
	return &statsValuePairDoc{
		Value:        &v,
		DisplayValue: &dv,
	}
}

func fromStatValuePairDocPtr(raw *statsValuePairDoc) domain.StatValuePair {
	if raw == nil {
		return domain.StatValuePair{}
	}
	return fromStatValuePairDocVal(*raw)
}

func toStatValuePairDocVal(p domain.StatValuePair) statsValuePairDoc {
	if !p.Present {
		return statsValuePairDoc{}
	}
	v := p.Value
	dv := p.DisplayValue
	return statsValuePairDoc{
		Value:        &v,
		DisplayValue: &dv,
	}
}

func fromStatValuePairDocVal(raw statsValuePairDoc) domain.StatValuePair {
	if raw.Value == nil && raw.DisplayValue == nil {
		return domain.StatValuePair{}
	}
	return domain.StatValuePair{
		Value:        ptr.Deref(raw.Value),
		DisplayValue: ptr.Deref(raw.DisplayValue),
		Present:      true,
	}
}

func toUniqueStatsDocMap(vals map[string]domain.UniqueStatValue) map[string]uniqueStatValueDoc {
	out := make(map[string]uniqueStatValueDoc, len(vals))
	for k, v := range vals {
		out[k] = uniqueStatValueDoc{
			ActivityID: v.ActivityID,
			Basic:      toStatValuePairDocVal(v.Basic),
			Name:       ptr.NonEmpty(v.Name),
			PGA:        toStatValuePairDocPtr(v.PGA),
			Weighted:   toStatValuePairDocPtr(v.Weighted),
		}
	}
	return out
}

func fromUniqueStatsDocMap(vals map[string]uniqueStatValueDoc) map[string]domain.UniqueStatValue {
	out := make(map[string]domain.UniqueStatValue, len(vals))
	for k, v := range vals {
		out[k] = domain.UniqueStatValue{
			ActivityID: v.ActivityID,
			Basic:      fromStatValuePairDocVal(v.Basic),
			Name:       ptr.Deref(v.Name),
			PGA:        fromStatValuePairDocPtr(v.PGA),
			Weighted:   fromStatValuePairDocPtr(v.Weighted),
		}
	}
	return out
}

func toWeaponMetricsDoc(w domain.WeaponMetrics) weaponInstanceMetricsDoc {
	doc := weaponInstanceMetricsDoc{
		ItemTypeDisplayName: ptr.NonEmpty(w.ItemTypeDisplayName),
	}
	if w.ReferenceID != 0 {
		refID := w.ReferenceID
		doc.ReferenceID = &refID
	}
	if w.BucketHash != 0 {
		bh := w.BucketHash
		doc.BucketHash = &bh
	}
	if w.HasDisplay || w.Display.Name != "" || w.Display.Description != "" || w.Display.Icon != "" || w.Display.HasIcon {
		doc.Display = &weaponDisplayDoc{
			Name:        w.Display.Name,
			Description: w.Display.Description,
			Icon:        ptr.NonEmpty(w.Display.Icon),
			HasIcon:     w.Display.HasIcon,
		}
	}
	if w.Properties != nil {
		props := toItemPropertiesDoc(*w.Properties)
		doc.ItemProperties = &props
	}
	if len(w.Stats) > 0 {
		stats := toUniqueStatsDocMap(w.Stats)
		doc.Stats = &stats
	}
	return doc
}

func fromWeaponMetricsDoc(raw weaponInstanceMetricsDoc) domain.WeaponMetrics {
	wm := domain.WeaponMetrics{
		ReferenceID:         ptr.Deref(raw.ReferenceID),
		BucketHash:          ptr.Deref(raw.BucketHash),
		ItemTypeDisplayName: ptr.Deref(raw.ItemTypeDisplayName),
	}
	if raw.Display != nil {
		wm.HasDisplay = true
		wm.Display = domain.WeaponDisplay{
			Name:        raw.Display.Name,
			Description: raw.Display.Description,
			Icon:        ptr.Deref(raw.Display.Icon),
			HasIcon:     raw.Display.HasIcon,
		}
	}
	if raw.ItemProperties != nil {
		props := fromItemPropertiesDoc(*raw.ItemProperties)
		wm.Properties = &props
	}
	if raw.Stats != nil {
		wm.Stats = fromUniqueStatsDocMap(*raw.Stats)
	}
	return wm
}

func toItemPropertiesDoc(p domain.ItemProperties) itemPropertiesDoc {
	perks := make([]perkDoc, 0, len(p.Perks))
	for _, pk := range p.Perks {
		perks = append(perks, perkDoc{
			Name:        pk.Name,
			Description: ptr.NonEmpty(pk.Description),
			Hash:        pk.Hash,
			IconPath:    ptr.NonEmpty(pk.IconPath),
		})
	}
	stats := make(map[string]gunStatDoc, len(p.Stats))
	for k, st := range p.Stats {
		stats[k] = gunStatDoc{
			Hash:        st.Hash,
			Value:       st.Value,
			Name:        st.Name,
			Description: st.Description,
		}
	}
	doc := itemPropertiesDoc{
		CharacterID:  ptr.NonEmpty(p.CharacterID),
		BaseItemInfo: toBaseItemInfoDoc(p.BaseInfo),
		Perks:        perks,
		Stats:        stats,
	}
	if p.HasSockets {
		sockets := make([]socketDoc, 0, len(p.Sockets))
		for _, sk := range p.Sockets {
			sockets = append(sockets, socketDoc{
				PlugHash:                  sk.PlugHash,
				IsEnabled:                 sk.IsEnabled,
				IsVisible:                 sk.IsVisible,
				Name:                      sk.Name,
				Description:               sk.Description,
				Icon:                      ptr.NonEmpty(sk.Icon),
				ItemTypeDisplayName:       ptr.NonEmpty(sk.ItemTypeDisplayName),
				ItemTypeTieredDisplayName: ptr.NonEmpty(sk.ItemTypeTieredDisplayName),
			})
		}
		doc.Sockets = &sockets
	}
	return doc
}

func fromItemPropertiesDoc(raw itemPropertiesDoc) domain.ItemProperties {
	perks := make([]domain.Perk, 0, len(raw.Perks))
	for _, pk := range raw.Perks {
		perks = append(perks, domain.Perk{
			Name:        pk.Name,
			Description: ptr.Deref(pk.Description),
			Hash:        pk.Hash,
			IconPath:    ptr.Deref(pk.IconPath),
		})
	}
	stats := make(map[string]domain.GunStat, len(raw.Stats))
	for k, st := range raw.Stats {
		stats[k] = domain.GunStat{
			Hash:        st.Hash,
			Value:       st.Value,
			Name:        st.Name,
			Description: st.Description,
		}
	}
	out := domain.ItemProperties{
		CharacterID: ptr.Deref(raw.CharacterID),
		BaseInfo:    fromBaseItemInfoDoc(raw.BaseItemInfo),
		Perks:       perks,
		Stats:       stats,
	}
	if raw.Sockets != nil {
		out.HasSockets = true
		sockets := make([]domain.Socket, 0, len(*raw.Sockets))
		for _, sk := range *raw.Sockets {
			sockets = append(sockets, domain.Socket{
				PlugHash:                  sk.PlugHash,
				IsEnabled:                 sk.IsEnabled,
				IsVisible:                 sk.IsVisible,
				Name:                      sk.Name,
				Description:               sk.Description,
				Icon:                      ptr.Deref(sk.Icon),
				ItemTypeDisplayName:       ptr.Deref(sk.ItemTypeDisplayName),
				ItemTypeTieredDisplayName: ptr.Deref(sk.ItemTypeTieredDisplayName),
			})
		}
		out.Sockets = sockets
	}
	return out
}

func toBaseItemInfoDoc(b domain.BaseItemInfo) baseItemInfoDoc {
	doc := baseItemInfoDoc{
		Name:                       b.Name,
		Icon:                       ptr.NonEmpty(b.Icon),
		ItemHash:                   b.ItemHash,
		InstanceID:                 b.InstanceID,
		BucketHash:                 b.BucketHash,
		ItemTypeAndTierDisplayName: b.ItemTypeAndTierDisplayName,
		ItemTypeDisplayName:        b.ItemTypeDisplayName,
		TierTypeName:               b.TierTypeName,
		TierType:                   b.TierType,
		EquipableItemSetHash:       b.EquipableItemSetHash,
	}
	if b.State != nil {
		doc.State = new(*b.State)
	}
	if b.GearTier != nil {
		doc.GearTier = new(*b.GearTier)
	}
	if b.StyleBasicInfo != nil {
		style := toBaseItemInfoDoc(*b.StyleBasicInfo)
		doc.StyleBasicInfo = &style
	}
	if b.Damage != nil {
		doc.DamageInfo = &damageInfoDoc{
			DamageType:      b.Damage.DamageType,
			DamageIcon:      b.Damage.DamageIcon,
			TransparentIcon: b.Damage.TransparentIcon,
			Color: colorDoc{
				Red:   b.Damage.Color.Red,
				Green: b.Damage.Color.Green,
				Blue:  b.Damage.Color.Blue,
				Alpha: b.Damage.Color.Alpha,
			},
		}
	}
	return doc
}

func fromBaseItemInfoDoc(raw baseItemInfoDoc) domain.BaseItemInfo {
	out := domain.BaseItemInfo{
		Name:                       raw.Name,
		Icon:                       ptr.Deref(raw.Icon),
		ItemHash:                   raw.ItemHash,
		InstanceID:                 raw.InstanceID,
		BucketHash:                 raw.BucketHash,
		ItemTypeAndTierDisplayName: raw.ItemTypeAndTierDisplayName,
		ItemTypeDisplayName:        raw.ItemTypeDisplayName,
		TierTypeName:               raw.TierTypeName,
		TierType:                   raw.TierType,
		EquipableItemSetHash:       raw.EquipableItemSetHash,
	}
	if raw.State != nil {
		out.State = new(*raw.State)
	}
	if raw.GearTier != nil {
		out.GearTier = new(*raw.GearTier)
	}
	if raw.StyleBasicInfo != nil {
		style := fromBaseItemInfoDoc(*raw.StyleBasicInfo)
		out.StyleBasicInfo = &style
	}
	if raw.DamageInfo != nil {
		out.Damage = &domain.DamageInfo{
			DamageType:      raw.DamageInfo.DamageType,
			DamageIcon:      raw.DamageInfo.DamageIcon,
			TransparentIcon: raw.DamageInfo.TransparentIcon,
			Color: domain.Color{
				Red:   raw.DamageInfo.Color.Red,
				Green: raw.DamageInfo.Color.Green,
				Blue:  raw.DamageInfo.Color.Blue,
				Alpha: raw.DamageInfo.Color.Alpha,
			},
		}
	}
	return out
}

func toAnySlice(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
