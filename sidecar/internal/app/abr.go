package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"mtxui/internal/abr"
	"mtxui/internal/auth/clientip"
	"mtxui/internal/store"
)

func requestHost(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.Host); err == nil {
		return host
	}
	return r.Host
}

func (s *Server) viewerHost(next http.Handler) http.Handler {
	if s.d.Settings.ViewOrigin() == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(requestHost(r), s.d.Settings.ViewDomain) {
			switch {
			case (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				(strings.HasPrefix(r.URL.Path, "/abr/") ||
					strings.HasPrefix(r.URL.Path, "/s/") ||
					strings.HasPrefix(r.URL.Path, "/api/v1/public/") ||
					strings.HasPrefix(r.URL.Path, "/assets/") || r.URL.Path == "/favicon.svg"):
			case r.Method == http.MethodOptions && (strings.HasPrefix(r.URL.Path, "/abr/") || strings.HasPrefix(r.URL.Path, "/api/v1/public/hls/")):
			case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/whep/"):
			case (r.Method == http.MethodPatch || r.Method == http.MethodDelete) &&
				strings.HasPrefix(r.URL.Path, "/rtc-session/"):
			default:
				http.NotFound(w, r)
				return
			}
		} else if !strings.EqualFold(requestHost(r), s.d.Settings.PublicURL.Hostname()) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) abrOnline(path string) bool {
	var state struct {
		Online bool `json:"online"`
	}
	return s.d.Live != nil && json.Unmarshal(s.d.Live.Path(path), &state) == nil && state.Online
}

func (s *Server) abrDesired(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip, ipErr := netip.ParseAddr(host)
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err != nil || ipErr != nil || !s.d.Settings.StackSubnet.Contains(ip.Unmap()) || !ok ||
		s.d.ABRSecret == "" || subtle.ConstantTimeCompare([]byte(bearer), []byte(s.d.ABRSecret)) != 1 {
		http.NotFound(w, r)
		return
	}
	out := []abr.Stream{}
	cfg := s.readMTXConfig()
	if cfg.on("rtsp") {
		streams, err := s.d.Store.Streams(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Cannot read streams.")
			return
		}
		for _, st := range streams {
			if st.ABREnabled && s.abrOnline(st.Name) {
				out = append(out, abr.Stream{Name: st.Name, Port: cfg.port("rtspAddress", 8554), Ladder: st.ABRLadder})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// RunABRStatus records worker failures and recovery in the sidecar's Logs page.
func (s *Server) RunABRStatus(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	previous := map[string]abr.Status{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			states := s.abrStates(ctx)
			for path, status := range states {
				if status.State == previous[path].State {
					continue
				}
				switch status.State {
				case "error":
					s.d.Log.Warn("ABR worker failed, retrying", "stream", path)
				case "transcoding":
					s.d.Log.Info("ABR stream ready", "stream", path, "sourceHeight", status.SourceHeight)
				}
			}
			previous = states
		}
	}
}

type abrStateCache struct {
	mu     sync.Mutex
	at     time.Time
	states map[string]abr.Status
}

func (s *Server) abrStates(ctx context.Context) map[string]abr.Status {
	c := &s.abrCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < 2*time.Second {
		return c.states
	}
	streams, err := s.d.Store.Streams(ctx)
	if err != nil {
		return c.states
	}
	cfg := s.readMTXConfig()
	states := make(map[string]abr.Status)
	for _, st := range streams {
		if st.ABREnabled {
			states[st.Name] = s.abrStatus(st, cfg)
		}
	}
	c.at, c.states = time.Now(), states
	return states
}

func (s *Server) abrStatus(st store.Stream, cfg mtxConfig) abr.Status {
	switch {
	case !st.ABREnabled:
		return abr.Status{State: "disabled"}
	case s.d.Settings.ABRDir == "":
		return abr.Status{State: "unavailable"}
	case !cfg.on("rtsp"):
		return abr.Status{State: "rtsp_required"}
	case !s.abrOnline(st.Name):
		return abr.Status{State: "waiting"}
	case !abr.WorkerReady(s.d.Settings.ABRDir):
		return abr.Status{State: "unavailable"}
	}
	file := filepath.Join(s.d.Settings.ABRDir, abr.Directory(st.Name), "status.json")
	info, err := os.Stat(file)
	if err == nil && time.Since(info.ModTime()) < 20*time.Second {
		b, err := os.ReadFile(file)
		var status abr.Status
		if err == nil && json.Unmarshal(b, &status) == nil {
			return status
		}
	}
	return abr.Status{State: "starting"}
}

var abrFilename = regexp.MustCompile(`^(master\.m3u8|v[0-6]\.m3u8|v[0-6]_[0-9]+\.ts)$`)

func abrPath(rest string) (string, string, bool) {
	cut := strings.LastIndexByte(rest, '/')
	if cut < 1 {
		return "", "", false
	}
	path, file := rest[:cut], rest[cut+1:]
	return path, file, validStreamName(path) == nil && abrFilename.MatchString(file)
}

func (s *Server) abrFile(w http.ResponseWriter, r *http.Request) {
	path, file, ok := abrPath(param(r, "*"))
	if !ok || s.d.Settings.ABRDir == "" {
		http.NotFound(w, r)
		return
	}
	st, err := s.d.Store.StreamByName(r.Context(), path)
	if err != nil || !st.ABREnabled || !s.abrOnline(path) ||
		(!st.Public && !s.mayWatch(r, path) && !s.playbackReadKey(r, path)) {
		http.NotFound(w, r)
		return
	}
	if !s.allowHLSOrigin(w, r) {
		return
	}
	root, err := os.OpenRoot(s.d.Settings.ABRDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.Join(abr.Directory(path), file))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	contentType := "video/mp2t"
	if strings.HasSuffix(file, ".m3u8") {
		contentType = "application/vnd.apple.mpegurl"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, file, info.ModTime(), f)
}

func (s *Server) playbackReadKey(r *http.Request, path string) bool {
	if s.d.Creds == nil {
		return false
	}
	name, secret, ok := r.BasicAuth()
	if !ok {
		value, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer {
			return false
		}
		name, secret, ok = strings.Cut(value, ":")
		if !ok {
			c, found, err := s.d.Creds.ByToken(r.Context(), value)
			return err == nil && found && s.d.Creds.Check(c, "read", path, clientip.From(r.Context()).IP, time.Now()) == nil
		}
	}
	c, found, err := s.d.Creds.ByPassword(r.Context(), name, secret)
	return err == nil && found && s.d.Creds.Check(c, "read", path, clientip.From(r.Context()).IP, time.Now()) == nil
}
