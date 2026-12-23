package flags_pkg

import "testing"

func TestContainersNeverInheritsLegacyRemotePermission(t *testing.T) {
	old := GlobalConfig
	t.Cleanup(func() { GlobalConfig = old })
	for _, q := range []struct {
		enabled bool
		list    string
		want    bool
	}{{false, "containers", false}, {true, "", false}, {true, "none", false}, {true, "terminal,exec", false}, {true, "containers", true}} {
		GlobalConfig = &Config{RemoteControlEnabled: q.enabled, RemotePermissions: q.list}
		if got := PermissionAllowed("containers"); got != q.want {
			t.Fatalf("%+v got %v", q, got)
		}
		if ValidateRemotePermissions(q.list) != nil {
			t.Fatal(q.list)
		}
	}
}
