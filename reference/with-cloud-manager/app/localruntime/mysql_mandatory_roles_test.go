package localruntime

import (
	"slices"
	"strings"
	"testing"
)

func TestDecodeMySQLRoleList(t *testing.T) {
	input := "'with,comma'@'%', `with@separator`@LOCALHOST, unqualified, \"last\""
	want := []mysqlRoleIdentity{
		{User: "with,comma", Host: "%"},
		{User: "with@separator", Host: "localhost"},
		{User: "unqualified", Host: "%"},
		{User: "last", Host: "%"},
	}
	roles, err := decodeMySQLRoleList(input)
	if err != nil || !slices.Equal(roles, want) {
		t.Fatalf("role identities = %+v, %v", roles, err)
	}
	for _, input := range []string{"'unclosed", "user@host@extra", "user,", strings.Repeat("中", 33), "user\x00"} {
		if _, err := decodeMySQLRoleList(input); err == nil {
			t.Fatalf("accepted malformed role list %q", input)
		}
	}
}
