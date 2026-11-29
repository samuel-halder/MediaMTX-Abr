// Package abr defines the protocol shared by the sidecar and the transcoder.
package abr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Rung sets the height and target video bitrate of a transcoded rendition.
type Rung struct {
	Height           int `json:"height"`
	VideoBitrateKbps int `json:"video_bitrate_kbps"`
}

// Stream is one live input desired by the sidecar.
type Stream struct {
	Name   string `json:"name"`
	Port   int    `json:"port"`
	Ladder []Rung `json:"ladder"`
}

// Status describes the worker state for one stream.
type Status struct {
	State        string `json:"state"`
	SourceHeight int    `json:"sourceHeight,omitempty"`
	Rungs        []Rung `json:"rungs,omitempty"`
}

// DefaultLadder returns a fresh copy of the default encoded renditions.
func DefaultLadder() []Rung {
	return []Rung{{720, 3000}, {480, 1200}, {360, 600}}
}

// Validate bounds the ladder and rejects duplicate heights.
func Validate(ladder []Rung) error {
	if len(ladder) > 5 {
		return errors.New("up to five encoded rungs are supported")
	}
	heights := make(map[int]bool, len(ladder))
	for _, rung := range ladder {
		if rung.Height < 144 || rung.Height > 2160 || rung.Height%2 != 0 ||
			rung.VideoBitrateKbps < 100 || rung.VideoBitrateKbps > 50000 {
			return errors.New("each rung needs an even height from 144 to 2160 and a bitrate from 100 to 50000 kbps")
		}
		if heights[rung.Height] {
			return errors.New("rung heights must be unique")
		}
		heights[rung.Height] = true
	}
	return nil
}

// Select returns the renditions below the source, ordered by descending height.
func Select(ladder []Rung, height int) []Rung {
	var out []Rung
	for _, rung := range ladder {
		if rung.Height < height {
			out = append(out, rung)
		}
	}
	slices.SortFunc(out, func(a, b Rung) int { return b.Height - a.Height })
	return out
}

// Directory maps a validated stream name to a flat, collision-resistant directory name.
func Directory(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

// Heartbeat is the worker readiness file in the shared output volume.
const Heartbeat = "worker-heartbeat"

// WorkerReady reports whether the worker has polled the sidecar recently.
func WorkerReady(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, Heartbeat))
	return err == nil && time.Since(info.ModTime()) < 15*time.Second
}
