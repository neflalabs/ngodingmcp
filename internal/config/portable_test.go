package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestStripAndMergePortable(t *testing.T) {
	oauthOn := true
	src := Config{
		Root:           "/old/root",
		Addr:           "127.0.0.1:8080",
		Token:          "portable-token",
		ClientTokens:   []ClientToken{{Label: "c1", Token: "ct1"}},
		AllowSensitive: true,
		Workspaces:     []SavedWorkspace{{Name: "old", Path: "/old/ws"}},
		WorkspaceRoots: []string{"/old/dev"},
		PublicURL:      "https://portable.example",
		TrustedProxies: []string{"10.0.0.1"},
		OAuth:          &oauthOn,
	}

	stripped := StripWorkspaces(src)
	if stripped.Root != "" || stripped.Workspaces != nil || stripped.WorkspaceRoots != nil {
		t.Fatalf("StripWorkspaces leaked workspace bindings: %+v", stripped)
	}
	if stripped.Token != "portable-token" || !stripped.AllowSensitive {
		t.Fatalf("StripWorkspaces dropped portable fields: %+v", stripped)
	}

	// Ensure mutation of stripped does not mutate src.
	stripped.ClientTokens[0].Label = "changed"
	if src.ClientTokens[0].Label != "c1" {
		t.Fatalf("StripWorkspaces did not deep-clone ClientTokens")
	}

	local := Config{
		Root:           "/new/root",
		Addr:           "0.0.0.0:9090",
		Token:          "local-token",
		ClientTokens:   []ClientToken{{Label: "loc", Token: "lt1"}},
		Workspaces:     []SavedWorkspace{{Name: "new", Path: "/new/ws"}},
		WorkspaceRoots: []string{"/new/dev"},
		PublicURL:      "https://local.example",
		TrustedProxies: []string{"127.0.0.1"},
	}

	mergedDefault := MergePortable(local, StripWorkspaces(src), MergeOptions{})
	if mergedDefault.Root != "/new/root" || !reflect.DeepEqual(mergedDefault.Workspaces, local.Workspaces) || !reflect.DeepEqual(mergedDefault.WorkspaceRoots, local.WorkspaceRoots) {
		t.Fatalf("MergePortable failed to preserve local workspaces: %+v", mergedDefault)
	}
	if mergedDefault.Token != "portable-token" || mergedDefault.Addr != "127.0.0.1:8080" || mergedDefault.PublicURL != "https://portable.example" {
		t.Fatalf("MergePortable default should apply portable auth/network: %+v", mergedDefault)
	}

	mergedKeep := MergePortable(local, StripWorkspaces(src), MergeOptions{
		KeepLocalAuth:    true,
		KeepLocalNetwork: true,
	})
	if mergedKeep.Token != "local-token" || mergedKeep.Addr != "0.0.0.0:9090" || mergedKeep.PublicURL != "https://local.example" {
		t.Fatalf("MergePortable failed to preserve local auth/network flags: %+v", mergedKeep)
	}
	if !mergedKeep.AllowSensitive {
		t.Fatalf("MergePortable dropped portable AllowSensitive flag")
	}
}

func TestFilterPortableEnv(t *testing.T) {
	raw := strings.Join([]string{
		"# comment",
		"GH_TOKEN=ghp_123",
		"SSH_AUTH_SOCK=/tmp/ssh-123/agent.456",
		"NGODINGMCP_ADDR=0.0.0.0:9090",
		"CUSTOM_DIR=/home/user/bin",
		"",
	}, "\n")

	filtered, skipped, warnings := FilterPortableEnv(raw)
	if strings.Contains(filtered, "SSH_AUTH_SOCK") {
		t.Fatalf("expected SSH_AUTH_SOCK to be stripped, got:\n%s", filtered)
	}
	if !strings.Contains(filtered, "GH_TOKEN=ghp_123") {
		t.Fatalf("expected GH_TOKEN to be kept, got:\n%s", filtered)
	}
	if len(skipped) != 1 || skipped[0] != "env:SSH_AUTH_SOCK" {
		t.Fatalf("unexpected skipped list: %v", skipped)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings (NGODINGMCP_ADDR and CUSTOM_DIR), got %v", warnings)
	}
}
