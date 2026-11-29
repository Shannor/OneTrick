package httpadapter

import "testing"

func TestComputeWeakETag(t *testing.T) {
	a := ComputeWeakETag([]byte(`{"id":"ses-1","matches":[]}`))
	b := ComputeWeakETag([]byte(`{"id":"ses-1","matches":[]}`))
	c := ComputeWeakETag([]byte(`{"id":"ses-2","matches":[]}`))

	if a != b {
		t.Fatalf("expected deterministic ETag, got %q vs %q", a, b)
	}
	if a == c {
		t.Fatalf("expected distinct ETags for different payloads, got %q", a)
	}
	if len(a) != 3+32+1 || a[:3] != `W/"` || a[len(a)-1] != '"' {
		t.Fatalf("unexpected weak ETag format: %q", a)
	}
}

func TestMatchesIfNoneMatch(t *testing.T) {
	etag := `W/"abcdef1234567890abcdef1234567890"`

	cases := []struct {
		name   string
		header string
		etag   string
		want   bool
	}{
		{name: "empty header", header: "", etag: etag, want: false},
		{name: "empty etag", header: etag, etag: "", want: false},
		{name: "exact weak match", header: etag, etag: etag, want: true},
		{name: "strong header matches weak etag per RFC 9110", header: `"abcdef1234567890abcdef1234567890"`, etag: etag, want: true},
		{name: "wildcard", header: "*", etag: etag, want: true},
		{name: "comma list match", header: `"other", W/"abcdef1234567890abcdef1234567890", "third"`, etag: etag, want: true},
		{name: "comma inside quoted non-matching etag", header: `"foo,bar", W/"abcdef1234567890abcdef1234567890"`, etag: etag, want: true},
		{name: "mismatch", header: `W/"00000000000000000000000000000000"`, etag: etag, want: false},
		{name: "malformed header", header: `not-an-etag`, etag: etag, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchesIfNoneMatch(tc.header, tc.etag); got != tc.want {
				t.Fatalf("MatchesIfNoneMatch(%q, %q) = %v, want %v", tc.header, tc.etag, got, tc.want)
			}
		})
	}
}
