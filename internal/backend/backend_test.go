package backend

import "testing"

func TestParseRef(t *testing.T) {
	r, err := ParseRef("op://Vault Name/Item/field")
	if err != nil || r.Scheme != "op" || r.Path != "Vault Name/Item/field" {
		t.Fatalf("got %+v, %v", r, err)
	}
	if r.String() != "op://Vault Name/Item/field" {
		t.Fatalf("String() = %s", r)
	}
	for _, bad := range []string{"", "local", "://x", "local://", "Local://x", "1x://y"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}
