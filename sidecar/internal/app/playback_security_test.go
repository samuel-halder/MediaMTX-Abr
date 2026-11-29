package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"mtxui/internal/store"
)

func TestPublicHLSWithoutKey(t *testing.T) {
	h := newHarness(t, nil, fast)
	ctx := t.Context()
	if err := h.st.SetMeta(ctx, playbackPolicyMeta, `{"domains":["player.example.com"],"key":"old-secret"}`); err != nil {
		t.Fatal(err)
	}
	stream, err := h.st.CreateStream(ctx, store.Stream{Name: "test", Title: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.routes["/test/index.m3u8"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Error("obsolete query was forwarded to MediaMTX")
		}
		_, _ = io.WriteString(w, "#EXTM3U\nstream.m3u8\n")
	}
	h.mu.Unlock()
	const path = "/api/v1/public/hls/test/index.m3u8"
	play := func(method, query, from string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, origin+path+query, nil)
		r.Header.Set("Origin", from)
		h.public.ServeHTTP(w, r)
		return w
	}
	if got := play(http.MethodGet, "", ""); got.Code != http.StatusNotFound {
		t.Fatalf("private stream: %d", got.Code)
	}
	public := true
	if err := h.st.PatchStream(ctx, stream.ID, store.StreamPatch{Public: &public}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, query, from string
		code                int
		cors                string
	}{
		{http.MethodGet, "", "", http.StatusOK, ""},
		{http.MethodGet, "?playback_key=legacy", "", http.StatusOK, ""},
		{http.MethodGet, "", "https://player.example.com", http.StatusOK, "https://player.example.com"},
		{http.MethodGet, "", "https://other.example.com", http.StatusForbidden, ""},
		{http.MethodOptions, "", "https://player.example.com", http.StatusNoContent, "https://player.example.com"},
	} {
		got := play(test.method, test.query, test.from)
		if got.Code != test.code || got.Header().Get("Access-Control-Allow-Origin") != test.cors {
			t.Errorf("%s %q from %q: %d %s", test.method, test.query, test.from, got.Code, got.Body)
		}
	}
}
