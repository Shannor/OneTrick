package httpadapter

import (
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/services/user"
	"time"
)

func ToAPICharacters(chars []domain.Character) []api.Character {
	out := make([]api.Character, 0, len(chars))
	for _, c := range chars {
		out = append(out, ToAPICharacter(c))
	}
	return out
}

func ToActivityQueryMode(mode api.ActivityMode) domain.ActivityQueryMode {
	switch mode {
	case api.Competitive:
		return domain.ActivityQueryCompetitive
	case api.Quickplay:
		return domain.ActivityQueryQuickplay
	case api.IronBanner:
		return domain.ActivityQueryIronBanner
	default:
		return domain.ActivityQueryAllPvP
	}
}

func ToAPIActivityHistory(info domain.ActivityInfo) api.ActivityHistory {
	return toAPIActivityHistory(info)
}

func ToAPIActivityHistories(infos []domain.ActivityInfo) []api.ActivityHistory {
	out := make([]api.ActivityHistory, 0, len(infos))
	for _, info := range infos {
		out = append(out, toAPIActivityHistory(info))
	}
	return out
}

func ToUserFromBungieAccount(acct domain.BungieAccount, fallbackMemberID string) (user.User, int64) {
	memberships := make([]user.Membership, 0, len(acct.DestinyMemberships))
	u := user.User{
		MemberID:            acct.BungieNetMembershipID,
		DisplayName:         acct.DisplayName,
		UniqueName:          acct.UniqueName,
		PrimaryMembershipID: acct.PrimaryMembershipID,
	}
	if u.MemberID == "" {
		u.MemberID = fallbackMemberID
	}

	var membershipType int64
	for _, mem := range acct.DestinyMemberships {
		if mem.ID == "" || mem.Type == 0 {
			continue
		}
		memberships = append(memberships, user.Membership{
			ID:          mem.ID,
			Type:        mem.Type,
			DisplayName: mem.DisplayName,
		})
		if u.PrimaryMembershipID != "" && mem.ID == u.PrimaryMembershipID {
			membershipType = mem.Type
		}
		if u.PrimaryMembershipID == "" {
			u.PrimaryMembershipID = mem.ID
			membershipType = mem.Type
		}
	}

	if membershipType == 0 && len(memberships) > 0 {
		membershipType = memberships[0].Type
		if u.PrimaryMembershipID == "" {
			u.PrimaryMembershipID = memberships[0].ID
		}
	}
	if u.DisplayName == "" && len(memberships) > 0 {
		u.DisplayName = memberships[0].DisplayName
	}

	u.Memberships = memberships
	return u, membershipType
}

func ToAPIAuthResponse(token domain.OAuthToken, userID, primaryMembershipID string, timestamp time.Time) api.AuthResponse {
	return api.AuthResponse{
		AccessToken:         token.AccessToken,
		ExpiresIn:           token.ExpiresIn,
		MembershipId:        token.MembershipID,
		RefreshExpiresIn:    token.RefreshExpiresIn,
		RefreshToken:        token.RefreshToken,
		TokenType:           token.TokenType,
		Id:                  userID,
		PrimaryMembershipId: primaryMembershipID,
		Timestamp:           timestamp,
	}
}

func MaskOAuthCode(code string) string {
	if len(code) == 0 {
		return "<empty>"
	}
	if len(code) <= 8 {
		return "***"
	}
	return code[:4] + "..." + code[len(code)-4:]
}
