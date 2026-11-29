// Command mtx-abr reconciles the sidecar's desired ABR streams with local FFmpeg workers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mtxui/internal/abr"
	"mtxui/internal/pathname"
)

const output = "/abr"

type worker struct {
	cancel context.CancelFunc
	done   chan struct{}
	spec   abr.Stream
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		if !abr.WorkerReady(output) {
			os.Exit(1)
		}
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("ABR supervisor stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	encoder := os.Getenv("ABR_ENCODER")
	if encoder == "" {
		encoder = "libx264"
	}
	if encoder != "libx264" {
		return fmt.Errorf("unsupported ABR encoder %q", encoder)
	}
	b, err := os.ReadFile("/run/abr/secret")
	if err != nil || len(strings.TrimSpace(string(b))) == 0 {
		return errors.New("cannot read ABR worker secret")
	}
	return supervise(ctx, strings.TrimSpace(string(b)), encoder)
}

func supervise(ctx context.Context, secret, encoder string) error {
	entries, err := os.ReadDir(output)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && len(entry.Name()) == 64 && strings.Trim(entry.Name(), "0123456789abcdef") == "" {
			if err := os.RemoveAll(filepath.Join(output, entry.Name())); err != nil {
				return err
			}
		}
	}
	client := &http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{},
	}
	workers := map[string]worker{}
	defer func() {
		for _, w := range workers {
			w.cancel()
		}
		for _, w := range workers {
			<-w.done
		}
	}()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	lastOK := time.Now()
	for {
		desired, err := poll(ctx, client, secret)
		if err == nil {
			lastOK = time.Now()
			if err := atomicWrite(filepath.Join(output, abr.Heartbeat), nil); err != nil {
				return fmt.Errorf("writing ABR worker heartbeat: %w", err)
			}
		}
		if err == nil || time.Since(lastOK) > 15*time.Second {
			for path, w := range workers {
				spec, keep := desired[path]
				if !keep || spec.Port != w.spec.Port || !slices.Equal(w.spec.Ladder, spec.Ladder) {
					w.cancel()
					<-w.done
					delete(workers, path)
				}
			}
			for path, spec := range desired {
				if _, exists := workers[path]; !exists {
					run, cancel := context.WithCancel(ctx)
					w := worker{cancel: cancel, done: make(chan struct{}), spec: spec}
					workers[path] = w
					go func() {
						defer close(w.done)
						runStream(run, spec, secret, encoder)
					}()
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func poll(ctx context.Context, client *http.Client, secret string) (map[string]abr.Stream, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://sidecar:9081/internal/abr/desired", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("desired stream response: %s", resp.Status)
	}
	var specs []abr.Stream
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&specs); err != nil {
		return nil, err
	}
	desired := make(map[string]abr.Stream, len(specs))
	for _, spec := range specs {
		if pathname.Valid(spec.Name) != nil || spec.Name == "all" || spec.Name == "all_others" ||
			spec.Port < 1 || spec.Port > 65535 || abr.Validate(spec.Ladder) != nil {
			return nil, errors.New("invalid desired stream")
		}
		desired[spec.Name] = spec
	}
	return desired, nil
}

func probe(ctx context.Context, input string) (abr.Source, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-timeout", "5000000",
		"-show_entries", "stream=codec_type,codec_name,width,height,avg_frame_rate,bit_rate", "-of", "json", input)
	b, err := cmd.Output()
	if err != nil {
		return abr.Source{}, err
	}
	var result struct {
		Streams []struct {
			Type    string `json:"codec_type"`
			Codec   string `json:"codec_name"`
			Width   int
			Height  int
			FPS     string `json:"avg_frame_rate"`
			Bitrate string `json:"bit_rate"`
		}
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return abr.Source{}, err
	}
	var source abr.Source
	for _, stream := range result.Streams {
		switch {
		case stream.Type == "video" && source.Video == "":
			source.Width, source.Height, source.Video, source.FPS = stream.Width, stream.Height, stream.Codec, stream.FPS
			source.Bitrate, _ = strconv.Atoi(stream.Bitrate)
		case stream.Type == "audio" && source.Audio == "":
			source.Audio = stream.Codec
		}
	}
	if source.Width < 2 || source.Height < 2 {
		return abr.Source{}, errors.New("source video dimensions unavailable")
	}
	return source, nil
}

func runStream(ctx context.Context, spec abr.Stream, secret, encoder string) {
	dir := filepath.Join(output, abr.Directory(spec.Name))
	defer removeOutput(dir)
	input := (&url.URL{
		Scheme: "rtsp", User: url.UserPassword(abr.Identity, secret),
		Host: net.JoinHostPort("mediamtx", strconv.Itoa(spec.Port)), Path: "/" + spec.Name,
	}).String()
	var delay time.Duration
	for ctx.Err() == nil {
		removeOutput(dir)
		if err := os.Mkdir(dir, 0o750); err != nil {
			slog.Error("Cannot create ABR output", "stream", spec.Name, "err", err)
			return
		}
		status(dir, abr.Status{State: "starting"})
		started := time.Now()
		source, err := probe(ctx, input)
		if err == nil && ctx.Err() == nil {
			err = transcode(ctx, dir, input, encoder, source, abr.Select(spec.Ladder, source.Height))
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			delay = 0
			continue
		}
		if time.Since(started) > time.Minute {
			delay = 0
		}
		delay = min(12*time.Second, max(2*time.Second, delay*2))
		if err := os.Remove(filepath.Join(dir, "master.m3u8")); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("Cannot remove failed ABR playlist", "stream", spec.Name, "err", err)
		}
		status(dir, abr.Status{State: "error"})
		slog.Warn("ABR stream failed, retrying", "stream", spec.Name, "retry", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func removeOutput(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		slog.Error("Cannot clear ABR output", "err", err)
	}
}

func atomicWrite(path string, data []byte) error {
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func status(dir string, value abr.Status) {
	data, err := json.Marshal(value)
	if err == nil {
		err = atomicWrite(filepath.Join(dir, "status.json"), data)
	}
	if err != nil {
		slog.Error("Cannot write ABR status", "err", err)
	}
}

func transcode(ctx context.Context, dir, input, encoder string, source abr.Source, ladder []abr.Rung) error {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(run, "ffmpeg", abr.Args(input, encoder, source, ladder)...) //nolint:gosec // fixed executable, validated stream path and ladder, no shell
	cmd.Dir = dir
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	refresh := time.Now().Add(15 * time.Second)
	ready := false
	for {
		select {
		case <-ctx.Done():
			cancel()
			<-wait
			return ctx.Err()
		case err := <-wait:
			if err == nil {
				err = errors.New("FFmpeg finished")
			}
			return err
		case now := <-tick.C:
			if !ready {
				count := 1 + len(ladder)
				if source.Audio != "" {
					count++
				}
				ready = true
				for i := range count {
					info, err := os.Stat(filepath.Join(dir, fmt.Sprintf("v%d.m3u8", i)))
					if err != nil || info.Size() == 0 {
						ready = false
						break
					}
				}
				if ready {
					if err := atomicWrite(filepath.Join(dir, "master.m3u8"), []byte(abr.Master(source, ladder))); err != nil {
						cancel()
						<-wait
						return err
					}
				}
			}
			if ready {
				status(dir, abr.Status{State: "transcoding", SourceHeight: source.Height, Rungs: ladder})
			}
			if !ready && now.Sub(refresh) > 30*time.Second {
				cancel()
				<-wait
				return errors.New("HLS playlists did not become ready")
			}
			if ready && now.After(refresh) {
				refresh = now.Add(15 * time.Second)
				next, err := probe(ctx, input)
				if err == nil && (next.Width != source.Width || next.Height != source.Height ||
					next.Video != source.Video || next.Audio != source.Audio) {
					cancel()
					<-wait
					return nil
				}
			}
		}
	}
}
