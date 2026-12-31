package httpadapter

import (
	"cmp"
	"context"
	"errors"
	"math"
	"strings"

	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"oneTrick/ptr"
)

func ToAPIGetSnapshotsError(ctx context.Context, err error) api.GetSnapshotsResponseObject {
	if errors.Is(err, stats.ErrCharacterIDRequired) {
		return api.GetSnapshots400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	}
	if errors.Is(err, stats.ErrLibraryManifestUnavailable) {
		response := ToAPIInternalError(ctx, err)
		response.Message = "Loadout gear metadata is temporarily unavailable. Retry the request."
		return api.GetSnapshots503JSONResponse(response)
	}
	return api.GetSnapshots500JSONResponse(ToAPIInternalError(ctx, err))
}

func ToAPIBestPerformingLoadoutsError(ctx context.Context, err error) api.GetBestPerformingLoadoutsResponseObject {
	if errors.Is(err, stats.ErrCharacterIDRequired) {
		return api.GetBestPerformingLoadouts400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	}
	return api.GetBestPerformingLoadouts500JSONResponse(ToAPIInternalError(ctx, err))
}

func ToAPIGetSimilarSnapshotsError(err error) api.GetSimilarSnapshotsResponseObject {
	if errors.Is(err, domain.ErrSnapshotNotFound) {
		return api.GetSimilarSnapshots404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	}
	return api.GetSimilarSnapshots500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}
}

func ToSimilarSnapshotsParams(request api.GetSimilarSnapshotsRequestObject) stats.SimilarSnapshotsParams {
	includeStats := true
	if request.Params.IncludeStats != nil {
		includeStats = *request.Params.IncludeStats
	}

	tier := stats.SimilarTierAll
	if request.Params.Tier != nil && *request.Params.Tier == api.SimilarTierFilterHigh {
		tier = stats.SimilarTierHigh
	}

	return stats.SimilarSnapshotsParams{
		SnapshotID:   request.SnapshotID,
		IncludeStats: includeStats,
		Tier:         tier,
		GameMode:     ToStatsGameMode(request.Params.GameMode),
	}
}

func ToStatsGameMode(mode *api.GameMode) string {
	return string(ptr.Deref(mode))
}

func ToLoadoutComparisonParams(request api.GetLoadoutComparisonRequestObject) stats.LoadoutComparisonParams {
	return stats.LoadoutComparisonParams{
		UserID: request.UserID, CharacterID: request.CharacterID,
		SnapshotIDs:    request.Params.SnapshotIDs,
		GameMode:       ToStatsGameMode(request.Params.GameMode),
		IncludeContext: ptr.Deref(request.Params.IncludeContext),
		IncludeTrend:   ptr.Deref(request.Params.IncludeTrend),
	}
}

func ToAPILoadoutComparisonResponse(comparison stats.LoadoutComparison) api.GetLoadoutComparison200JSONResponse {
	items := make([]api.ComparedLoadout, len(comparison.Items))
	for i, item := range comparison.Items {
		items[i] = api.ComparedLoadout{
			Snapshot:      ToAPICharacterSnapshot(item.Snapshot),
			MatchesPlayed: item.MatchesPlayed,
		}
		if item.MatchesPlayed > 0 {
			items[i].KD = new(item.KD)
			items[i].WinRate = new(item.WinRate)
		}
	}
	return api.GetLoadoutComparison200JSONResponse{
		Body: api.LoadoutComparison{
			Items: items, UnavailableSnapshotIDs: comparison.UnavailableSnapshotIDs,
			Splits:       toAPIComparisonSplits(comparison.Splits),
			TrendMatches: toAPIComparisonMatches(comparison.TrendMatches),
		},
		Headers: api.GetLoadoutComparison200ResponseHeaders{CacheControl: "private, no-store"},
	}
}

func toAPIComparisonSplits(splits []stats.ComparisonSplit) *[]api.LoadoutComparisonSplit {
	if splits == nil {
		return nil
	}
	result := make([]api.LoadoutComparisonSplit, len(splits))
	for i, split := range splits {
		result[i] = toAPIComparisonSplit(split)
	}
	return &result
}

func toAPIComparisonMatches(matches []stats.ComparisonTrendMatch) *[]api.LoadoutComparisonMatch {
	if matches == nil {
		return nil
	}
	result := make([]api.LoadoutComparisonMatch, len(matches))
	for i, match := range matches {
		result[i] = api.LoadoutComparisonMatch{
			SnapshotID:      match.SnapshotID,
			Map:             match.Map,
			GameMode:        toAPIComparisonGameMode(match.GameMode),
			FireteamContext: api.LoadoutComparisonMatchFireteamContext(match.FireteamContext),
			Kills:           match.Kills,
			Deaths:          match.Deaths,
			Won:             match.Won,
		}
	}
	return &result
}

func toAPIComparisonSplit(split stats.ComparisonSplit) api.LoadoutComparisonSplit {
	return api.LoadoutComparisonSplit{
		SnapshotID:      split.SnapshotID,
		Map:             split.Map,
		GameMode:        toAPIComparisonGameMode(split.GameMode),
		FireteamContext: api.LoadoutComparisonSplitFireteamContext(split.FireteamContext),
		MatchesPlayed:   split.Games,
		Wins:            split.Wins,
		Kills:           split.Kills,
		Deaths:          split.Deaths,
	}
}

func toAPIComparisonGameMode(mode string) *api.GameMode {
	switch api.GameMode(mode) {
	case api.GameModeQuickPlay, api.GameModeCompetitive, api.GameModeTrials, api.GameModeIronBanner:
		return new(api.GameMode(mode))
	default:
		return nil
	}
}

func ToAPILoadoutComparisonError(ctx context.Context, err error) api.GetLoadoutComparisonResponseObject {
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetLoadoutComparison401JSONResponse{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrComparisonForbidden):
		return api.GetLoadoutComparison403JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrUserNotFound), errors.Is(err, domain.ErrDestinyCharacterNotFound):
		return api.GetLoadoutComparison404JSONResponse{Message: "User or character not found", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrCharacterIDRequired):
		return api.GetLoadoutComparison400JSONResponse{Message: "Invalid character ID", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrInvalidComparison), errors.Is(err, stats.ErrInvalidGameMode):
		return api.GetLoadoutComparison400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	default:
		return api.GetLoadoutComparison500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToMergedLoadoutsParams(request api.GetMergedLoadoutsRequestObject) stats.MergedLoadoutsParams {
	return stats.MergedLoadoutsParams{
		UserID:      request.UserID,
		CharacterID: request.CharacterID,
	}
}

func ToAPIMergedLoadoutsResponse(result stats.MergedLoadoutsResult) api.GetMergedLoadouts200JSONResponse {
	groups := make([]api.MergedLoadoutGroup, len(result.Groups))
	for i, group := range result.Groups {
		groups[i] = toAPIMergedLoadoutGroup(group)
	}
	return api.GetMergedLoadouts200JSONResponse{
		Body:    api.MergedLoadoutsResponse{Groups: groups},
		Headers: api.GetMergedLoadouts200ResponseHeaders{CacheControl: "private, no-store"},
	}
}

func ToAPIMergedSourcesResponse(group stats.MergedLoadoutGroup) api.GetMergedSources200JSONResponse {
	return api.GetMergedSources200JSONResponse{
		Body:    toAPIMergedLoadoutGroup(group),
		Headers: api.GetMergedSources200ResponseHeaders{CacheControl: "private, no-store"},
	}
}

func toAPIMergedLoadoutGroup(group stats.MergedLoadoutGroup) api.MergedLoadoutGroup {
	sources := make([]api.MergedLoadoutSource, len(group.Sources))
	for j, src := range group.Sources {
		sources[j] = api.MergedLoadoutSource{
			Snapshot:                     ToAPICharacterSnapshot(src.Snapshot),
			MergedAt:                     src.MergedAt,
			SourcePostMergeMatches:       src.SourcePostMergeMatches,
			SourcePostMergeLastPlayedAt:  src.SourcePostMergeLastPlayedAt,
			PrimaryPostMergeMatches:      src.PrimaryPostMergeMatches,
			PrimaryPostMergeLastPlayedAt: src.PrimaryPostMergeLastPlayedAt,
			OutpacingPrimary:             src.OutpacingPrimary,
			SourceLifetimeMatches:        src.SourceLifetimeMatches,
			PrimaryLifetimeMatches:       src.PrimaryLifetimeMatches,
			ExoticArmorMatch:             src.ExoticArmorMatch,
			PowerWeaponMatch:             src.PowerWeaponMatch,
			ArmorSetBonusMatch:           src.ArmorSetBonusMatch,
			StatDiffs:                    optionalMap(src.StatDiffs),
			WeaponTraits: &api.WeaponTraitComparison{
				Kinetic: toAPISlotComparison(src.WeaponTraits.Kinetic),
				Energy:  toAPISlotComparison(src.WeaponTraits.Energy),
			},
			ArmorSets: toAPIArmorSetComparison(src.ArmorSets),
			Subclass: &api.SubclassComparison{
				Super:     toAPISlotComparison(src.Subclass.Super),
				Aspects:   toAPISlotComparison(src.Subclass.Aspects),
				Fragments: toAPISlotComparison(src.Subclass.Fragments),
			},
		}
	}
	return api.MergedLoadoutGroup{
		Primary:                ToAPICharacterSnapshot(group.Primary),
		PrimaryLifetimeMatches: group.PrimaryLifetimeMatches,
		TotalBoundMatches:      group.TotalBoundMatches,
		HasPostMergeActivity:   group.HasPostMergeActivity,
		HasOutpacingSource:     group.HasOutpacingSource,
		Sources:                sources,
	}
}

func ToAPIMergedSourcesError(ctx context.Context, err error) api.GetMergedSourcesResponseObject {
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetMergedSources401JSONResponse{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrMergedLoadoutsForbidden):
		return api.GetMergedSources403JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrSnapshotNotFound), errors.Is(err, domain.ErrUserNotFound), errors.Is(err, domain.ErrDestinyCharacterNotFound):
		return api.GetMergedSources404JSONResponse{Message: "Primary snapshot, user, or character not found", Status: api.ErrUnknownError}
	default:
		return api.GetMergedSources500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToAPIMergedLoadoutsError(ctx context.Context, err error) api.GetMergedLoadoutsResponseObject {
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetMergedLoadouts401JSONResponse{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrMergedLoadoutsForbidden):
		return api.GetMergedLoadouts403JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrUserNotFound), errors.Is(err, domain.ErrDestinyCharacterNotFound):
		return api.GetMergedLoadouts404JSONResponse{Message: "User or character not found", Status: api.ErrUnknownError}
	case errors.Is(err, stats.ErrCharacterIDRequired):
		return api.GetMergedLoadouts400JSONResponse{Message: "Invalid character ID", Status: api.ErrUnknownError}
	default:
		return api.GetMergedLoadouts500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func toAPIStatsMap(values map[string]domain.PlayerStats) map[string]api.PlayerStats {
	if values == nil {
		return nil
	}
	out := make(map[string]api.PlayerStats, len(values))
	for id, value := range values {
		out[id] = toAPIPlayerStats(value)
	}
	return out
}

func optionalMap[V any](values map[string]V) *map[string]V {
	if values == nil {
		return nil
	}
	return new(values)
}

func ToAPISimilarSnapshotsResponse(
	target domain.CharacterSnapshot,
	items []stats.SimilarSnapshot,
	statsMap map[string]domain.PlayerStats,
	countsMap map[string]int,
) api.GetSimilarSnapshots200JSONResponse {
	out := make([]api.SimilarSnapshotItem, len(items))
	for i, item := range items {
		out[i] = api.SimilarSnapshotItem{
			Snapshot:           ToAPICharacterSnapshot(item.Snapshot),
			Tier:               api.SimilarityTier(item.Tier),
			ArmorSetBonusMatch: item.ArmorSetBonusMatch,
			ExoticArmorMatch:   item.ExoticArmorMatch,
			PowerWeaponMatch:   item.PowerWeaponMatch,
			StatDiffs:          optionalMap(item.StatDiffs),
			WeaponTraits: &api.WeaponTraitComparison{
				Kinetic: toAPISlotComparison(item.WeaponTraits.Kinetic),
				Energy:  toAPISlotComparison(item.WeaponTraits.Energy),
			},
			ArmorSets: toAPIArmorSetComparison(item.ArmorSets),
			Subclass: &api.SubclassComparison{
				Super:     toAPISlotComparison(item.Subclass.Super),
				Aspects:   toAPISlotComparison(item.Subclass.Aspects),
				Fragments: toAPISlotComparison(item.Subclass.Fragments),
			},
			ArmorMods: &api.ArmorModComparison{
				Helmet:    toAPISlotComparison(item.ArmorMods.Helmet),
				Gauntlets: toAPISlotComparison(item.ArmorMods.Gauntlets),
				Chest:     toAPISlotComparison(item.ArmorMods.Chest),
				Legs:      toAPISlotComparison(item.ArmorMods.Legs),
				ClassItem: toAPISlotComparison(item.ArmorMods.ClassItem),
			},
		}
	}
	return api.GetSimilarSnapshots200JSONResponse{
		Target: ToAPICharacterSnapshot(target),
		Items:  out,
		Stats:  optionalMap(toAPIStatsMap(statsMap)),
		Count:  optionalMap(countsMap),
	}
}

func toAPISlotComparison(slot stats.SlotComparison) api.SlotComparison {
	return api.SlotComparison{
		Available: slot.Available,
		Match:     slot.Match,
		Target:    toAPIComparisonPerks(slot.Target),
		Candidate: toAPIComparisonPerks(slot.Candidate),
		Added:     toAPIComparisonPerks(slot.Added),
		Removed:   toAPIComparisonPerks(slot.Removed),
	}
}

func toAPIComparisonPerks(perks []stats.PerkDiff) *[]api.ComparisonPerk {
	if len(perks) == 0 {
		return nil
	}
	out := make([]api.ComparisonPerk, len(perks))
	for i, p := range perks {
		out[i] = api.ComparisonPerk{
			Hash: p.Hash,
			Name: p.Name,
			Icon: ptr.NonEmpty(p.Icon),
		}
	}
	return &out
}

func toAPIArmorSetComparison(cmp stats.ArmorSetComparison) *api.ArmorSetComparison {
	return &api.ArmorSetComparison{
		Available:     cmp.Available,
		BonusMatch:    cmp.BonusMatch,
		PieceMatch:    cmp.PieceMatch,
		TargetSets:    toAPIArmorSetBonusSummaries(cmp.TargetSets),
		CandidateSets: toAPIArmorSetBonusSummaries(cmp.CandidateSets),
	}
}

func toAPIArmorSetBonusSummaries(sets []stats.ArmorSetBonusSummary) *[]api.ArmorSetBonusSummary {
	if len(sets) == 0 {
		return nil
	}
	out := make([]api.ArmorSetBonusSummary, len(sets))
	for i, s := range sets {
		var perks *[]api.ArmorSetBonusPerk
		if len(s.ActivePerks) > 0 {
			converted := toAPIArmorSetBonusPerks(s.ActivePerks)
			perks = &converted
		}
		out[i] = api.ArmorSetBonusSummary{
			SetHash:     s.SetHash,
			SetName:     s.SetName,
			PieceCount:  s.PieceCount,
			ActivePerks: perks,
		}
	}
	return &out
}

func ToAPIGetSnapshotSessionsError(ctx context.Context, err error) api.GetSnapshotSessionsResponseObject {
	switch {
	case errors.Is(err, stats.ErrInvalidGameMode):
		return api.GetSnapshotSessions400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrSnapshotNotFound):
		return api.GetSnapshotSessions404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	default:
		return api.GetSnapshotSessions500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToLoadoutSessionsParams(request api.GetSnapshotSessionsRequestObject) stats.LoadoutSessionsParams {
	return stats.LoadoutSessionsParams{
		SnapshotID: request.SnapshotID,
		GameMode:   ToStatsGameMode(request.Params.GameMode),
	}
}

func ToAPIGetSnapshotSessionsResponse(result stats.LoadoutSessionsResult) api.GetSnapshotSessions200JSONResponse {
	loadoutStats := make(map[string]api.LoadoutSessionStats, len(result.LoadoutStats))
	for sessionID, st := range result.LoadoutStats {
		loadoutStats[sessionID] = api.LoadoutSessionStats{
			MatchesPlayed: st.MatchesPlayed,
			Wins:          st.Wins,
			Losses:        st.Losses,
			Kills:         st.Kills,
			Deaths:        st.Deaths,
			Assists:       st.Assists,
			KdRatio:       st.KDRatio,
			WinRate:       st.WinRate,
		}
	}
	items := ToAPISessions(result.Items)
	if items == nil {
		items = []api.Session{}
	}
	return api.GetSnapshotSessions200JSONResponse{
		Items:        items,
		LoadoutStats: loadoutStats,
	}
}

func ToAPIBestPerformingLoadoutsResponse(
	items []domain.CharacterSnapshot,
	statsMap map[string]domain.PlayerStats,
	counts map[string]int,
) api.GetBestPerformingLoadouts200JSONResponse {
	return api.GetBestPerformingLoadouts200JSONResponse{
		Items: ToAPICharacterSnapshots(items),
		Stats: toAPIStatsMap(statsMap),
		Count: counts,
	}
}

func ToSnapshotsWithMetricsParams(query api.GetSnapshotsParams) stats.SnapshotsWithMetricsParams {
	count := ptr.Deref(query.Count)
	if count <= 0 {
		count = stats.DefaultSnapshotPageSize
	}
	page := max(ptr.Deref(query.Page), 0)
	return stats.SnapshotsWithMetricsParams{
		UserID:                   query.UserID,
		CharacterID:              query.CharacterID,
		GameMode:                 ToStatsGameMode(query.GameMode),
		Count:                    count,
		Offset:                   min(page, math.MaxInt/count) * count,
		MinimumGames:             ptr.Deref(query.MinimumGames),
		IncludeZeroMatchLoadouts: query.MinimumGames != nil && *query.MinimumGames == 0,
		IncludeStats:             ptr.Deref(query.IncludeStats),
		SortBy:                   cmp.Or(string(ptr.Deref(query.SortBy)), stats.SortCreatedAt),
		SortDir:                  cmp.Or(string(ptr.Deref(query.SortDir)), stats.SortDescending),
		FocusedOnly:              ptr.Deref(query.FocusedOnly),
		FocusedFirst:             ptr.Deref(query.FocusedFirst),
		Search:                   strings.TrimSpace(ptr.Deref(query.Search)),
		Gear: stats.SnapshotGearFilters{
			Kinetic: stats.SnapshotWeaponFilter{
				Hash: ptr.Deref(query.Kinetic), Type: strings.TrimSpace(ptr.Deref(query.KineticType)), Frame: ptr.Deref(query.KineticFrame),
			},
			Energy: stats.SnapshotWeaponFilter{
				Hash: ptr.Deref(query.Energy), Type: strings.TrimSpace(ptr.Deref(query.EnergyType)), Frame: ptr.Deref(query.EnergyFrame),
			},
			Power: stats.SnapshotWeaponFilter{
				Hash: ptr.Deref(query.Power), Type: strings.TrimSpace(ptr.Deref(query.PowerType)), Frame: ptr.Deref(query.PowerFrame),
			},
			Exotic:         ptr.Deref(query.Exotic),
			Perk:           strings.TrimSpace(ptr.Deref(query.Perk)),
			WeaponType:     strings.TrimSpace(ptr.Deref(query.WeaponType)),
			WeaponFrame:    strings.TrimSpace(ptr.Deref(query.WeaponFrame)),
			IntrinsicFrame: ptr.Deref(query.IntrinsicFrame),
		},
	}
}

func ToAPISnapshotsResponse(result stats.SnapshotsWithMetricsResult) api.GetSnapshots200JSONResponse {
	facets := result.Facets
	return api.GetSnapshots200JSONResponse{
		Items:                ToAPICharacterSnapshots(result.Items),
		Stats:                optionalMap(toAPIStatsMap(result.Stats)),
		Count:                optionalMap(result.Counts),
		SimilarCounts:        optionalMap(result.SimilarCounts),
		TotalCount:           new(result.TotalCount),
		UnfilteredTotalCount: new(result.UnfilteredTotalCount),
		MergedGroupCount:     new(result.MergedGroupCount),
		Facets: &api.SnapshotLibraryFacets{
			Kinetic:           toAPIFacetOptions(facets.Kinetic),
			KineticType:       toAPIFacetOptions(facets.KineticType),
			Energy:            toAPIFacetOptions(facets.Energy),
			EnergyType:        toAPIFacetOptions(facets.EnergyType),
			Power:             toAPIFacetOptions(facets.Power),
			PowerType:         toAPIFacetOptions(facets.PowerType),
			Exotic:            toAPIFacetOptions(facets.Exotic),
			Perk:              toAPIFacetOptions(facets.Perk),
			KineticFrame:      new(toAPIFacetOptions(facets.KineticFrame)),
			EnergyFrame:       new(toAPIFacetOptions(facets.EnergyFrame)),
			PowerFrame:        new(toAPIFacetOptions(facets.PowerFrame)),
			KineticTypeFrames: new(toAPITypeFrameFacets(facets.KineticTypeFrames)),
			EnergyTypeFrames:  new(toAPITypeFrameFacets(facets.EnergyTypeFrames)),
			PowerTypeFrames:   new(toAPITypeFrameFacets(facets.PowerTypeFrames)),
			IntrinsicFrame:    toAPIFacetOptions(facets.IntrinsicFrame),
		},
	}
}

func toAPITypeFrameFacets(groups []stats.SnapshotTypeFrameFacet) []api.SnapshotTypeFrameFacet {
	out := make([]api.SnapshotTypeFrameFacet, len(groups))
	for i, group := range groups {
		out[i] = api.SnapshotTypeFrameFacet{
			Value:  group.Value,
			Label:  group.Label,
			Count:  group.Count,
			Frames: toAPIFacetOptions(group.Frames),
		}
	}
	return out
}

func toAPIFacetOptions(options []stats.SnapshotFacetOption) []api.SnapshotFacetOption {
	out := make([]api.SnapshotFacetOption, len(options))
	for i, option := range options {
		out[i] = api.SnapshotFacetOption{
			Value: option.Value,
			Label: option.Label,
			Icon:  ptr.NonEmpty(option.Icon),
			Count: option.Count,
		}
		if option.TierType != 0 {
			out[i].TierType = new(int(option.TierType))
		}
	}
	return out
}

func ToAPIFeaturedLoadoutsResponse(items []stats.FeaturedLoadout) api.GetFeaturedLoadouts200JSONResponse {
	var out []api.FeaturedLoadout
	if items != nil {
		out = make([]api.FeaturedLoadout, len(items))
	}
	for i, item := range items {
		featured := api.FeaturedLoadout{
			Snapshot:       ToAPICharacterSnapshot(item.Snapshot),
			UsageCount:     new(item.UsageCount),
			FeaturedReason: ptr.NonEmpty(item.FeaturedReason),
		}
		if item.Stats.Kills.Present {
			featured.Stats = new(toAPIPlayerStats(item.Stats))
		}
		if item.User.ID != "" {
			// Featured loadouts expose the same public owner fields as before.
			featured.User = &api.User{
				ID:                  item.User.ID,
				DisplayName:         item.User.DisplayName,
				UniqueName:          item.User.UniqueName,
				MemberID:            item.User.MemberID,
				PrimaryMembershipID: item.User.PrimaryMembershipID,
				CreatedAt:           item.User.CreatedAt,
				CharacterIDs:        item.User.CharacterIDs,
			}
		}
		out[i] = featured
	}
	return api.GetFeaturedLoadouts200JSONResponse{Items: out}
}
