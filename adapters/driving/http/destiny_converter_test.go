package httpadapter

import (
	"oneTrick/core/domain"
	"testing"
)

func TestDestinyConverters(t *testing.T) {
	chars := ToAPICharacters([]domain.Character{{ID: "c-1", Class: "Hunter", Light: 2010}})
	if len(chars) != 1 || chars[0].Id != "c-1" || chars[0].Class != "Hunter" {
		t.Fatalf("unexpected converted characters: %+v", chars)
	}
}
