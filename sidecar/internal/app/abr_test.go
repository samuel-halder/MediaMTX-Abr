package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mtxui/internal/abr"
	"mtxui/internal/credentials"
	"mtxui/internal/store"
)

func TestABRPath(t *testing.T) {
	for _, path := range []string{"EN/master.m3u8", "stage/EN/v0_1024.ts"} {
		if _, _, ok := abrPath(path); !ok {
			t.Errorf("rejected %q", path)
		}
	}
	for _, path := range []string{
		"../master.m3u8", "EN/../master.m3u8", "EN/%2e%2e/v1.m3u8", "EN//master.m3u8",
		"/EN/master.m3u8", "EN/status.json", "EN/v0.m3u8.tmp", "all/master.m3u8", "-i;sh/master.m3u8",
	} {
		if _, _, ok := abrPath(path); ok {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestABRPrivacyAndDesired(t *testing.T) {
	h := newHarness(t, map[string]string{"MTXUI_STACK_SUBNET": "172.29.42.0/24"}, fast)
	setup := h.do(http.MethodPost, "/api/v1/setup", map[string]any{
		"token": h.token, "username": "admin", "password": "correct horse battery",
		"ingest": map[string]bool{"rtsp": true},
	})
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", setup.Code, setup.Body)
	}
	h.srv.d.Settings.ABRDir = t.TempDir()
	h.srv.d.ABRSecret = "worker-test-secret"
	st, err := h.st.CreateStream(t.Context(), store.Stream{Name: "EN", Title: "EN", ABREnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.paths = `[{"name":"EN","online":true}]`
	h.mu.Unlock()
	h.hub.Poll(context.Background())
	dir := filepath.Join(h.srv.d.Settings.ABRDir, abr.Directory(st.Name))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "master.m3u8"), []byte("#EXTM3U\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := func(handler http.Handler, path, addr, auth string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, origin+path, nil)
		r.RemoteAddr = addr
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	const master = "/abr/EN/master.m3u8"
	const inside = "172.29.42.10:6000"
	const outside = "198.51.100.8:6000"
	const desired = "/internal/abr/desired"
	if got := request(h.public, master, outside, ""); got.Code != http.StatusNotFound {
		t.Fatalf("private asset: %d", got.Code)
	}
	if got := h.do("GET", master, nil); got.Code != http.StatusOK {
		t.Fatalf("signed in: %d %s", got.Code, got.Body)
	}
	key, _, err := h.creds.Add(t.Context(), credentials.Spec{
		Name: "abr-view", Actions: []string{"read"}, Paths: []string{st.Name},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := request(h.public, master, outside, "Bearer abr-view:"+key); got.Code != http.StatusOK {
		t.Fatalf("playback key: %d", got.Code)
	}
	if err := h.st.SetMeta(t.Context(), playbackPolicyMeta, `{"domains":[],"key":"old-secret"}`); err != nil {
		t.Fatal(err)
	}
	public := true
	if err := h.st.PatchStream(t.Context(), st.ID, store.StreamPatch{Public: &public}); err != nil {
		t.Fatal(err)
	}
	if got := request(h.public, master, outside, ""); got.Code != http.StatusOK || got.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("public asset: %d %v", got.Code, got.Header())
	}
	if got := request(h.public, "/abr/EN/%2e%2e/master.m3u8", outside, ""); got.Code != http.StatusNotFound {
		t.Fatalf("traversal: %d", got.Code)
	}
	internal := h.srv.Internal()
	for _, test := range []struct{ addr, auth string }{
		{inside, ""}, {inside, "Bearer incorrect"}, {outside, "Bearer worker-test-secret"},
	} {
		if got := request(internal, desired, test.addr, test.auth); got.Code != http.StatusNotFound {
			t.Fatalf("desired: %d", got.Code)
		}
	}
	got := request(internal, desired, inside, "Bearer worker-test-secret")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"name":"EN"`) || !strings.Contains(got.Body.String(), `"video_bitrate_kbps":3000`) {
		t.Fatalf("desired: %d %s", got.Code, got.Body)
	}
}
