package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/domain"
	coreuser "oneTrick/core/user"
	"oneTrick/ptr"
)

func ToAPIGetUserResponse(u domain.User) api.GetUser200JSONResponse {
	return api.GetUser200JSONResponse{
		DisplayName:  u.DisplayName,
		UniqueName:   u.UniqueName,
		Id:           u.ID,
		MembershipId: u.PrimaryMembershipID,
		Characters:   ToAPICharacters(u.Characters),
	}
}

func ToAPIGetUserError(err error) api.GetUserResponseObject {
	switch {
	case errors.Is(err, coreuser.ErrNotFound):
		return api.GetUser404JSONResponse{
			Message: "user not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, domain.ErrDestinyUnavailable), errors.Is(err, domain.ErrBungieThrottled):
		return api.GetUser503JSONResponse{
			Message: "Destiny 2 API is temporarily unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return api.GetUser500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func ToAPISearchResponse(results []coreuser.SearchResult, hasMore bool) api.Search200JSONResponse {
	out := make([]api.SearchUserResult, 0, len(results))
	for _, r := range results {
		altNames := r.AlternateNames
		if altNames == nil {
			altNames = []string{}
		}
		item := api.SearchUserResult{
			IsRecorded:            r.IsRecorded,
			UserID:                ptr.NonEmpty(r.UserID),
			BungieNetMembershipID: ptr.NonEmpty(r.BungieNetMembershipID),
			PrimaryMembershipID:   r.PrimaryMembershipID,
			DisplayName:           r.DisplayName,
			UniqueName:            r.UniqueName,
			IconPath:              ptr.NonEmpty(r.IconPath),
			AlternateNames:        altNames,
		}
		if r.PrimaryMembershipType > 0 {
			item.PrimaryMembershipType = new(r.PrimaryMembershipType)
		}
		if r.IsRecorded {
			chars := ToAPICharacters(r.Characters)
			item.Characters = &chars
		}
		out = append(out, item)
	}
	return api.Search200JSONResponse{
		Results: out,
		HasMore: hasMore,
	}
}

func ToAPIBackfillAllUsersCharacterIDsResponse(res coreuser.BackfillResult) api.BackfillAllUsersCharacterIds200JSONResponse {
	return api.BackfillAllUsersCharacterIds200JSONResponse{
		Updated: int32(res.Updated),
		Failed:  int32(res.Failed),
	}
}

func ToAPIBackfillAllUsersCharacterIDsError(err error) api.BackfillAllUsersCharacterIdsResponseObject {
	return api.BackfillAllUsersCharacterIds500JSONResponse{
		Message: err.Error(),
		Status:  api.ErrInternalSystemDown,
	}
}
