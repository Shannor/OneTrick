package stats

import "context"

type CharacterMatchStat struct {
	SnapshotID string
	SessionID  string
	Kills      int
	Deaths     int
	Assists    int
	Won        bool
}

// SnapshotMatchTotals contains the additive stats used to rank snapshots.
type SnapshotMatchTotals struct {
	Games    int
	Kills    int
	Deaths   int
	Assists  int
	Wins     int
	Sessions int
}

func (t SnapshotMatchTotals) WithMatch(match CharacterMatchStat) SnapshotMatchTotals {
	return t.adjustMatch(match, 1)
}

func (t SnapshotMatchTotals) WithoutMatch(match CharacterMatchStat) SnapshotMatchTotals {
	return t.adjustMatch(match, -1)
}

func (t SnapshotMatchTotals) adjustMatch(match CharacterMatchStat, direction int) SnapshotMatchTotals {
	t.Games += direction
	t.Kills += direction * match.Kills
	t.Deaths += direction * match.Deaths
	t.Assists += direction * match.Assists
	if match.Won {
		t.Wins += direction
	}
	return t
}

type Store interface {
	StreamComparisonMatches(ctx context.Context, characterID, gameMode string, snapshotIDs []string, visit func(ComparisonMatch)) error
	ListCharacterMatchStats(ctx context.Context, characterID string, gameMode string) ([]CharacterMatchStat, error)
	GetSnapshotMatchTotals(ctx context.Context, characterID, gameMode string) (map[string]SnapshotMatchTotals, error)
}
