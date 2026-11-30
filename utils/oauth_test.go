package utils

import "testing"

func TestMaskOAuthCode(t *testing.T) {
	if got := MaskOAuthCode(""); got != "<empty>" {
		t.Fatalf("expected <empty>, got %q", got)
	}
	if got := MaskOAuthCode("12345678"); got != "***" {
		t.Fatalf("expected ***, got %q", got)
	}
	if got := MaskOAuthCode("abcd12345678wxyz"); got != "abcd...wxyz" {
		t.Fatalf("expected abcd...wxyz, got %q", got)
	}
}
