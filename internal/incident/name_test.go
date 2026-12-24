package incident

import "testing"

func TestCheckServiceName(t *testing.T) {
	for _, good := range []string{"checkout", "shop-postgres", "a", "V2.api_x"} {
		if err := CheckServiceName(good); err != nil {
			t.Errorf("CheckServiceName(%q) = %v, want nil", good, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "../etc", "a/b", `a\b`, "a^ORname=b", `a"b`, "a b", "-window", "a\n"} {
		if err := CheckServiceName(bad); err == nil {
			t.Errorf("CheckServiceName(%q) = nil, want an error", bad)
		}
	}
}
