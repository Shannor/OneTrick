package bungie

import (
	"context"
	"fmt"
	"oneTrick/clients/bungie"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/ptr"
	"strconv"

	clog "github.com/Shannor/canonical-logger"
)

func (g *LiveLoadoutGateway) GetEquippedLoadout(
	ctx context.Context, membershipID, membershipType, characterID int64,
) (domain.Loadout, bool, error) {
	const logGroup = "bungieLoadout.getEquippedLoadout"
	clog.WithGroupField(ctx, logGroup, "characterId", characterID)

	params := &bungie.Destiny2GetCharacterParams{
		Components: new([]int32{componentCharacterEquipment, componentItemPerks, componentItemSockets}),
	}
	resp, err := g.client.Destiny2GetCharacterWithResponse(ctx, int32(membershipType), membershipID, characterID, params)
	if err != nil {
		return nil, false, err
	}
	if resp == nil {
		return nil, false, fmt.Errorf("no character response found")
	}

	var env bungieEnvelope
	if body := resp.JSON200; body != nil {
		env = bungieEnvelope{
			ErrorCode:       body.ErrorCode,
			ThrottleSeconds: body.ThrottleSeconds,
			ErrorStatus:     body.ErrorStatus,
			Message:         body.Message,
		}
	}
	if err := checkBungieResponse(ctx, logGroup, resp.StatusCode(), resp.Body, env); err != nil {
		return nil, false, err
	}
	if resp.JSON200 == nil || resp.JSON200.Response == nil {
		return nil, false, fmt.Errorf("no character response found")
	}

	character := resp.JSON200.Response
	if character.Equipment == nil || character.Equipment.Data == nil {
		return nil, false, nil
	}
	fetched, matchReady := characterEquippedItems(character, strconv.FormatInt(characterID, 10))
	if len(fetched) == 0 {
		return nil, false, nil
	}
	itemIDs, perkIDs := collectLoadoutManifestIDs(fetched)
	items, err := g.manifest.GetItemsByIDs(ctx, itemIDs)
	if err != nil {
		return nil, false, err
	}
	perks, err := g.manifest.GetPerksByIDs(ctx, perkIDs)
	if err != nil {
		return nil, false, err
	}

	loadout := assembleLoadout(fetched, items, nil, perks, nil)
	clog.WithGroupFields(ctx, logGroup, clog.Fields{
		"itemCount": len(loadout), "matchReady": matchReady,
	})
	return loadout, matchReady, nil
}

func characterEquippedItems(character *bungie.DestinyResponsesDestinyCharacterResponse, characterID string) ([]fetchedItem, bool) {
	var perks map[string]bungie.DestinyEntitiesItemsDestinyItemPerksComponent
	var sockets map[string]bungie.DestinyEntitiesItemsDestinyItemSocketsComponent
	if components := character.ItemComponents; components != nil {
		if components.Perks != nil {
			perks = ptr.Deref(components.Perks.Data)
		}
		if components.Sockets != nil {
			sockets = ptr.Deref(components.Sockets.Data)
		}
	}

	equipment := ptr.Deref(character.Equipment.Data.Items)
	fetched := make([]fetchedItem, 0, len(equipment))
	matchReady := true
	for _, item := range equipment {
		if !inventory.IsEquippedLoadoutBucket(ptr.Deref(item.BucketHash)) {
			continue
		}
		instanceID := ptr.Deref(item.ItemInstanceId)
		if instanceID == "" || ptr.Deref(item.ItemHash) == 0 {
			matchReady = false
			continue
		}
		detail := &bungie.DestinyItem{
			CharacterId: new(characterID),
			Item:        &bungie.SingleComponentResponseOfDestinyItemComponent{ItemComponent: new(item)},
		}
		if itemPerks, ok := perks[instanceID]; ok {
			detail.Perks = &bungie.SingleComponentResponseOfDestinyItemPerksComponent{Data: new(itemPerks)}
		} else {
			matchReady = false
		}
		if itemSockets, ok := sockets[instanceID]; ok {
			detail.Sockets = &bungie.SingleComponentResponseOfDestinyItemSocketsComponent{Data: new(itemSockets)}
		}
		fetched = append(fetched, fetchedItem{detail: detail, instanceID: instanceID})
	}
	return fetched, matchReady
}
