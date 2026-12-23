package coremanager

import "testing"

func TestVersionAndPlatformValidation(t *testing.T) {
	for _, v := range []string{"v1.14.4", "v26.11.9", "1.14.0-beta.1"} {
		if !ValidVersion(v) {
			t.Fatalf("valid tag rejected: %s", v)
		}
	}
	for _, v := range []string{"latest", "../../bin/sh", "v1.2.3/evil", "v1.2.3?x", "v1.2.3\n"} {
		if ValidVersion(v) {
			t.Fatalf("unsafe tag accepted: %q", v)
		}
	}
	for _, c := range []string{"xray", "sing-box"} {
		for _, a := range []string{"amd64", "arm64"} {
			if _, err := assetName(c, "v1.14.4", "linux", a); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := assetName("xray", "v1.2.3", "windows", "amd64"); err == nil {
		t.Fatal("unsupported platform accepted")
	}
}

func TestOfficialAssetBoundary(t *testing.T) {
	a := Asset{Name: "core.zip", URL: "https://github.com/XTLS/Xray-core/releases/download/v26.11.9/core.zip"}
	if !officialAsset("xray", "v26.11.9", a) {
		t.Fatal("official asset rejected")
	}
	for _, u := range []string{"http://github.com/XTLS/Xray-core/releases/download/v26.11.9/core.zip", "https://evil.test/XTLS/Xray-core/releases/download/v26.11.9/core.zip", "https://github.com/other/repo/releases/download/v26.11.9/core.zip", "https://github.com/XTLS/Xray-core/releases/download/v26.11.8/core.zip", "https://github.com/XTLS/Xray-core/releases/download/v26.11.9/core.zip?download=1"} {
		a.URL = u
		if officialAsset("xray", "v26.11.9", a) {
			t.Fatalf("untrusted asset accepted: %s", u)
		}
	}
}
