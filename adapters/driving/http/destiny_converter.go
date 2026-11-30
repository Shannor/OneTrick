package httpadapter

import (
	"oneTrick/api"
	"oneTrick/core/domain"
)

func ToAPICharacters(chars []domain.Character) []api.Character {
	out := make([]api.Character, 0, len(chars))
	for _, c := range chars {
		out = append(out, ToAPICharacter(c))
	}
	return out
}
