package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"mtxui/internal/audit"
)

const playbackPolicyMeta = "hls_playback_policy"

type playbackPolicy struct {
	Domains []string `json:"domains"`
}

type playbackLink struct {
	Public bool   `json:"public"`
	Name   string `json:"name"`
	HLS    string `json:"hls"`
	ABR    string `json:"abr,omitempty"`
}

func (s *Server) playbackPolicy(ctx context.Context) (playbackPolicy, error) {
	policy := playbackPolicy{Domains: []string{}}
	value, found, err := s.d.Store.Meta(ctx, playbackPolicyMeta)
	if err == nil && found {
		err = json.Unmarshal([]byte(value), &policy)
	}
	return policy, err
}

var playbackDomain = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*(?::[0-9]{1,5})?$`)

func originHost(value string) string {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	return strings.ToLower(u.Host)
}

func (s *Server) playbackSecurityGet(w http.ResponseWriter, r *http.Request) {
	policy, err := s.playbackPolicy(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Cannot read playback security settings.")
		return
	}
	streams, err := s.d.Store.Streams(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Cannot read streams.")
		return
	}
	origin := s.d.Settings.ViewOrigin()
	if origin == "" {
		origin = s.d.Settings.Origin()
	}
	links := []playbackLink{}
	for _, stream := range streams {
		parts := strings.Split(stream.Name, "/")
		for i := range parts {
			parts[i] = url.PathEscape(parts[i])
		}
		path := strings.Join(parts, "/")

		link := playbackLink{Name: stream.Name, Public: stream.Public, HLS: origin + "/api/v1/public/hls/" + path + "/index.m3u8"}
		if stream.ABREnabled {
			link.ABR = origin + "/abr/" + path + "/master.m3u8"
		}
		links = append(links, link)
	}
	writeJSON(w, http.StatusOK, map[string]any{"domains": policy.Domains, "links": links})
}

func (s *Server) playbackSecurityPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domains []string `json:"domains"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Domains) > 50 {
		writeError(w, http.StatusBadRequest, "invalid", "Enter up to 50 allowed domains.")
		return
	}
	domains := []string{}
	for _, entry := range req.Domains {
		domain := strings.ToLower(strings.TrimSpace(entry))
		if len(domain) > 253 || !playbackDomain.MatchString(domain) {
			writeError(w, http.StatusBadRequest, "invalid", "Enter domain names such as example.org or localhost:3000.")
			return
		}
		if !slices.Contains(domains, domain) {
			domains = append(domains, domain)
		}
	}
	value, err := json.Marshal(playbackPolicy{Domains: domains})
	if err == nil {
		err = s.d.Store.SetMeta(r.Context(), playbackPolicyMeta, string(value))
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Cannot save playback security settings.")
		return
	}
	audit.Set(r.Context(), "playback.security.update", "hls", map[string]any{"domains": domains})
	w.WriteHeader(http.StatusNoContent)
}

// allowHLSOrigin applies the configured browser CORS policy before serving any media.
func (s *Server) allowHLSOrigin(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	h.Add("Vary", "Origin")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	policy, err := s.playbackPolicy(r.Context())
	if err != nil {
		http.Error(w, "Playback settings unavailable", http.StatusServiceUnavailable)
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if origin := r.Header.Get("Origin"); origin != "" {
		host := originHost(origin)
		if host == "" || (!strings.EqualFold(host, r.Host) && !slices.Contains(policy.Domains, host)) {
			http.Error(w, "Playback origin is not allowed", http.StatusForbidden)
			return false
		}
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Range")
	} else if (site == "same-site" || site == "cross-site") && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
		http.Error(w, "Cross-origin playback requires CORS", http.StatusForbidden)
		return false
	}
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Range, Authorization")
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

func (s *Server) hlsOptions(w http.ResponseWriter, r *http.Request) {
	s.allowHLSOrigin(w, r)
}
