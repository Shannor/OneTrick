package snapshot

import (
	"context"
	"oneTrick/api"
)

func CreateForTest(svc Service, ctx context.Context, userID string, snap api.CharacterSnapshot) (*string, error) {
	return svc.(*service).create(ctx, userID, snap)
}

func MakeLoadoutForTest(kinInst string, kinHash int64, enInst string, enHash int64, subHash int64, powInst string, powHash int64) api.Loadout {
	return makeLoadout(kinInst, kinHash, enInst, enHash, subHash, powInst, powHash)
}
