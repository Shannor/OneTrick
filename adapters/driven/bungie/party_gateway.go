package bungie

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"oneTrick/clients/bungie"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"oneTrick/ptr"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type FireteamManifestReader interface {
	CharacterManifestReader
	ProgressionManifestReader
}

var (
	_ fireteam.PartyReader            = (*PartyGateway)(nil)
	_ fireteam.CurrentCharacterReader = (*PartyGateway)(nil)
)

type PartyGateway struct {
	client   bungie.ClientWithResponsesInterface
	manifest FireteamManifestReader
}

func NewPartyGateway(client bungie.ClientWithResponsesInterface, manifest FireteamManifestReader) *PartyGateway {
	return &PartyGateway{
		client:   client,
		manifest: manifest,
	}
}

func (g *PartyGateway) GetParty(
	ctx context.Context,
	primaryMembershipID int64,
	membershipType int64,
) (fireteam.PartySnapshot, error) {
	const logGroup = "bungieParty.getPartyMembers"
	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"primaryMembershipId": primaryMembershipID,
		"membershipType":      membershipType,
	})

	components := []int32{componentTransitory, componentCharacters}
	profile, err := g.fetchProfile(ctx, logGroup, primaryMembershipID, membershipType, components)
	if err != nil {
		return fireteam.PartySnapshot{}, err
	}
	observedAt := time.Now().UTC()

	ids := make([]string, 0)
	partyMembers := make([]fireteam.PartyMember, 0)
	if transitory := profile.ProfileTransitoryData; transitory != nil && transitory.Data != nil && transitory.Data.PartyMembers != nil {
		members := *transitory.Data.PartyMembers
		ids = make([]string, 0, len(members))
		partyMembers = make([]fireteam.PartyMember, 0, len(members))
		for _, m := range members {
			mID := ptr.Deref(m.MembershipId)
			ids = append(ids, mID)
			partyMembers = append(partyMembers, fireteam.PartyMember{
				MembershipID: mID,
				DisplayName:  ptr.Deref(m.DisplayName),
			})
		}
	}

	var currentCharID string
	var characters []domain.Character
	if profile.Characters != nil && profile.Characters.Data != nil {
		data := *profile.Characters.Data
		currentCharID = resolveCurrentCharacter(data)
		characters = g.hydrateOptionalCharacters(ctx, logGroup, data)
	}

	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"partySize":          len(ids),
		"currentCharacterId": currentCharID,
	})
	return fireteam.PartySnapshot{
		MembershipIDs:      ids,
		PartyMembers:       partyMembers,
		CurrentCharacterID: currentCharID,
		Characters:         characters,
		ObservedAt:         observedAt,
	}, nil
}

func (g *PartyGateway) ResolveCurrentCharacter(
	ctx context.Context,
	primaryMembershipID int64,
	membershipType int64,
	includeCompRank bool,
) (fireteam.LiveCharacterProfile, error) {
	const logGroup = "bungieParty.resolveCurrentCharacter"
	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"primaryMembershipId": primaryMembershipID,
		"membershipType":      membershipType,
		"includeCompRank":     includeCompRank,
	})

	components := []int32{componentCharacters}
	if includeCompRank {
		components = []int32{componentCharacters, componentCharacterProgressions, componentMetrics}
	}
	profile, err := g.fetchProfile(ctx, logGroup, primaryMembershipID, membershipType, components)
	if err != nil {
		return fireteam.LiveCharacterProfile{}, err
	}
	observedAt := time.Now().UTC()
	if profile.Characters == nil || profile.Characters.Data == nil {
		return fireteam.LiveCharacterProfile{}, domain.ErrDestinyUnavailable
	}

	data := *profile.Characters.Data
	currentCharID := resolveCurrentCharacter(data)
	if currentCharID == "" {
		return fireteam.LiveCharacterProfile{}, domain.ErrDestinyUnavailable
	}

	result := fireteam.LiveCharacterProfile{
		CurrentCharacterID: currentCharID,
		Characters:         g.hydrateOptionalCharacters(ctx, logGroup, data),
		ObservedAt:         observedAt,
	}

	if includeCompRank {
		var progDef *domain.ProgressionManifest
		if g.manifest != nil {
			def, found, manifestErr := g.manifest.GetProgression(ctx, compProgressionHashInt64)
			if manifestErr != nil {
				clog.Group(ctx, logGroup).Warning("progressionManifestUnavailable", clog.Fields{"err": manifestErr.Error()})
			} else if found {
				progDef = &def
			}
		}
		snap, hasComp := extractCompetitiveRank(ctx, profile, currentCharID, progDef, time.Now().UTC())
		result.CompRank = snap
		result.HasCompRank = hasComp
	}

	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"currentCharacterId": currentCharID,
		"hasCompRank":        result.HasCompRank,
	})
	return result, nil
}

func (g *PartyGateway) fetchProfile(
	ctx context.Context,
	logGroup string,
	primaryMembershipID int64,
	membershipType int64,
	components []int32,
) (*bungie.DestinyResponsesDestinyProfileResponse, error) {
	params := &bungie.Destiny2GetProfileParams{
		Components: &components,
	}
	start := time.Now()
	resp, err := g.client.Destiny2GetProfileWithResponse(ctx, int32(membershipType), primaryMembershipID, params)
	clog.Group(ctx, logGroup).Set("profileRequestMs", time.Since(start).Milliseconds())
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", domain.ErrDestinyUnavailable, err)
	}
	if resp == nil {
		return nil, domain.ErrDestinyUnavailable
	}

	var env bungieEnvelope
	if resp.JSON200 != nil {
		env = bungieEnvelope{
			ErrorCode:       resp.JSON200.ErrorCode,
			ThrottleSeconds: resp.JSON200.ThrottleSeconds,
			ErrorStatus:     resp.JSON200.ErrorStatus,
			Message:         resp.JSON200.Message,
		}
	}
	headers := httpResponseHeaders(resp.HTTPResponse)
	if err := checkBungieResponseWithHeaders(ctx, logGroup, resp.StatusCode(), headers, resp.Body, env); err != nil {
		if resp.StatusCode() >= http.StatusInternalServerError && !errors.Is(err, domain.ErrBungieThrottled) &&
			!errors.Is(err, domain.ErrPrivateProfile) && !errors.Is(err, domain.ErrDestinyUnavailable) {
			wrapped := fmt.Errorf("%w: %w", domain.ErrDestinyUnavailable, err)
			return nil, domain.WithRetryAfter(wrapped, extractRetryAfterSeconds(headers, env))
		}
		return nil, err
	}
	if resp.JSON200 == nil || resp.JSON200.Response == nil {
		return nil, domain.ErrDestinyUnavailable
	}
	return resp.JSON200.Response, nil
}

func (g *PartyGateway) hydrateOptionalCharacters(
	ctx context.Context,
	logGroup string,
	data map[string]bungie.CharacterComponent,
) []domain.Character {
	if g.manifest == nil || len(data) == 0 {
		return nil
	}
	chars, err := hydrateCharacters(ctx, data, g.manifest)
	if err != nil {
		clog.Group(ctx, logGroup).Warning("characterHydrationFailed", clog.Fields{"err": err.Error()})
		return nil
	}
	return chars
}
