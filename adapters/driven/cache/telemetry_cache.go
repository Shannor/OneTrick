package cache

import (
	"container/list"
	"context"
	"oneTrick/core/telemetry"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const DefaultTelemetryCacheMaxEntries = 256

type TelemetryCacheOption func(*TelemetryCache)

func WithTelemetryCacheMaxEntries(maxEntries int) TelemetryCacheOption {
	return func(c *TelemetryCache) {
		if maxEntries > 0 {
			c.maxEntries = maxEntries
		}
	}
}

func WithTelemetryCacheClock(now func() time.Time) TelemetryCacheOption {
	return func(c *TelemetryCache) {
		if now != nil {
			c.now = now
		}
	}
}

type telemetryQueryKey struct {
	userID      string
	characterID string
	snapshotID  string
	gameMode    telemetry.GameMode
	fromUnix    int64
	fromNanos   int
	hasFrom     bool
	toUnix      int64
	toNanos     int
	hasTo       bool
	limit       int
}

func buildTelemetryQueryKey(q telemetry.Query) telemetryQueryKey {
	key := telemetryQueryKey{
		userID:      q.UserID,
		characterID: q.CharacterID,
		snapshotID:  q.SnapshotID,
		gameMode:    q.GameMode,
		limit:       q.Limit,
	}
	if !q.From.IsZero() {
		from := q.From.UTC()
		key.hasFrom = true
		key.fromUnix = from.Unix()
		key.fromNanos = from.Nanosecond()
	}
	if !q.To.IsZero() {
		to := q.To.UTC()
		key.hasTo = true
		key.toUnix = to.Unix()
		key.toNanos = to.Nanosecond()
	}
	return key
}

type telemetryCacheEntry struct {
	key       telemetryQueryKey
	result    telemetry.Result
	expiresAt time.Time
}

// TelemetryCache wraps a telemetry.Service with a bounded short-TTL in-memory LRU cache
// keyed by normalized telemetry.Query and indexed by characterID for fast write invalidation.
type TelemetryCache struct {
	inner      telemetry.Service
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu       sync.Mutex
	lru      *list.List
	byKey    map[telemetryQueryKey]*list.Element
	byChar   map[string]map[telemetryQueryKey]*list.Element
	inFlight map[string]int
	epochs   map[string]uint64
}

var _ telemetry.Service = (*TelemetryCache)(nil)

func NewTelemetryCache(inner telemetry.Service, ttl time.Duration, opts ...TelemetryCacheOption) *TelemetryCache {
	c := &TelemetryCache{
		inner:      inner,
		ttl:        ttl,
		maxEntries: DefaultTelemetryCacheMaxEntries,
		now:        time.Now,
		lru:        list.New(),
		byKey:      make(map[telemetryQueryKey]*list.Element),
		byChar:     make(map[string]map[telemetryQueryKey]*list.Element),
		inFlight:   make(map[string]int),
		epochs:     make(map[string]uint64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *TelemetryCache) GetCharacterTelemetry(ctx context.Context, query telemetry.Query) (telemetry.Result, error) {
	if c.ttl <= 0 {
		clog.Group(ctx, "telemetryCache.getCharacterTelemetry").Set("enabled", false)
		return c.inner.GetCharacterTelemetry(ctx, query)
	}

	q, err := query.NormalizeAndValidate()
	if err != nil {
		return telemetry.Result{}, err
	}

	key := buildTelemetryQueryKey(q)
	now := c.now()

	c.mu.Lock()
	if elem, ok := c.byKey[key]; ok {
		entry := elem.Value.(*telemetryCacheEntry)
		if now.Before(entry.expiresAt) {
			c.lru.MoveToFront(elem)
			res := entry.result
			c.mu.Unlock()
			clog.Group(ctx, "telemetryCache.getCharacterTelemetry").Fields(clog.Fields{
				"characterId": q.CharacterID,
				"cached":      true,
			})
			return res, nil
		}
		c.removeElementLocked(elem)
	}
	c.inFlight[q.CharacterID]++
	startEpoch := c.epochs[q.CharacterID]
	c.mu.Unlock()

	var res telemetry.Result
	func() {
		var finished bool
		defer func() {
			if finished {
				return
			}
			c.mu.Lock()
			c.releaseInFlightLocked(q.CharacterID)
			c.mu.Unlock()
		}()
		res, err = c.inner.GetCharacterTelemetry(ctx, q)
		finished = true
	}()

	c.mu.Lock()
	currentEpoch := c.epochs[q.CharacterID]
	c.releaseInFlightLocked(q.CharacterID)

	if err != nil {
		c.mu.Unlock()
		clog.Group(ctx, "telemetryCache.getCharacterTelemetry").Fields(clog.Fields{
			"characterId": q.CharacterID,
			"cached":      false,
		})
		return telemetry.Result{}, err
	}

	// Skip caching if the character was invalidated while this read was in flight.
	if currentEpoch == startEpoch {
		c.storeLocked(key, res, c.now())
	}
	c.mu.Unlock()

	clog.Group(ctx, "telemetryCache.getCharacterTelemetry").Fields(clog.Fields{
		"characterId": q.CharacterID,
		"cached":      false,
	})
	return res, nil
}

func (c *TelemetryCache) InvalidateCharacter(characterID string) {
	if c == nil || c.ttl <= 0 || characterID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.inFlight[characterID] > 0 {
		c.epochs[characterID]++
	}
	charEntries, ok := c.byChar[characterID]
	if !ok {
		return
	}
	for _, elem := range charEntries {
		c.removeFromCollectionsLocked(elem)
	}
	delete(c.byChar, characterID)
}

func (c *TelemetryCache) InvalidateAll() {
	if c == nil || c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	for charID, count := range c.inFlight {
		if count > 0 {
			c.epochs[charID]++
		}
	}
	clear(c.byKey)
	clear(c.byChar)
	c.lru.Init()
}

func (c *TelemetryCache) releaseInFlightLocked(characterID string) {
	c.inFlight[characterID]--
	if c.inFlight[characterID] <= 0 {
		delete(c.inFlight, characterID)
		delete(c.epochs, characterID)
	}
}

func (c *TelemetryCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byKey)
}

func (c *TelemetryCache) storeLocked(key telemetryQueryKey, res telemetry.Result, now time.Time) {
	if elem, exists := c.byKey[key]; exists {
		entry := elem.Value.(*telemetryCacheEntry)
		entry.result = res
		entry.expiresAt = now.Add(c.ttl)
		c.lru.MoveToFront(elem)
		return
	}

	if len(c.byKey) >= c.maxEntries {
		c.evictExpiredLocked(now)
	}
	for len(c.byKey) >= c.maxEntries {
		tail := c.lru.Back()
		if tail == nil {
			break
		}
		c.removeElementLocked(tail)
	}

	entry := &telemetryCacheEntry{
		key:       key,
		result:    res,
		expiresAt: now.Add(c.ttl),
	}
	elem := c.lru.PushFront(entry)
	c.byKey[key] = elem
	charEntries := c.byChar[key.characterID]
	if charEntries == nil {
		charEntries = make(map[telemetryQueryKey]*list.Element)
		c.byChar[key.characterID] = charEntries
	}
	charEntries[key] = elem
}

func (c *TelemetryCache) evictExpiredLocked(now time.Time) {
	for elem := c.lru.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*telemetryCacheEntry)
		if !now.Before(entry.expiresAt) {
			c.removeElementLocked(elem)
		}
		elem = prev
	}
}

func (c *TelemetryCache) removeElementLocked(elem *list.Element) {
	entry := c.removeFromCollectionsLocked(elem)
	charEntries := c.byChar[entry.key.characterID]
	if charEntries == nil {
		return
	}
	delete(charEntries, entry.key)
	if len(charEntries) == 0 {
		delete(c.byChar, entry.key.characterID)
	}
}

func (c *TelemetryCache) removeFromCollectionsLocked(elem *list.Element) *telemetryCacheEntry {
	entry := elem.Value.(*telemetryCacheEntry)
	c.lru.Remove(elem)
	delete(c.byKey, entry.key)
	return entry
}
