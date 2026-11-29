package abr

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSelect(t *testing.T) {
	for _, test := range []struct {
		height int
		want   []Rung
	}{
		{1080, DefaultLadder()},
		{720, DefaultLadder()[1:]},
		{480, DefaultLadder()[2:]},
		{800, DefaultLadder()},
		{240, nil},
	} {
		if got := Select(DefaultLadder(), test.height); !slices.Equal(got, test.want) {
			t.Errorf("height %d: got %+v, want %+v", test.height, got, test.want)
		}
	}
}

func TestValidateLadder(t *testing.T) {
	for _, ladder := range [][]Rung{{{720, 2400}, {720, 3000}}, {{721, 2400}}, {{360, 0}}, make([]Rung, 6)} {
		if Validate(ladder) == nil {
			t.Errorf("accepted %+v", ladder)
		}
	}
	if err := Validate(DefaultLadder()); err != nil {
		t.Fatal(err)
	}
}

func TestFFmpegArgs(t *testing.T) {
	source := Source{Width: 1280, Height: 720, Video: "h264", Audio: "opus"}
	ladder := Select(DefaultLadder(), source.Height)
	args := strings.Join(Args("rtsp://mediamtx:8554/cam", "libx264", source, ladder), " ")
	for _, want := range []string{
		"-rtsp_transport tcp", "split=2", "scale=-2:480", "scale=-2:360",
		"-c:v:0 copy", "-c:v:1 libx264", "-c:v:2 libx264", "-b:v:1 1200k",
		"-force_key_frames:v:1 expr:gte(t,n_forced*2)", "-c:a aac", "a:0,agroup:audio",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %q", want, args)
		}
	}
	if strings.Contains(args, "scale=-2:720") || strings.Count(args, "-c:a ") != 1 {
		t.Fatalf("unexpected source scaling or duplicate audio encoder: %s", args)
	}
	master := Master(source, ladder)
	for _, want := range []string{"1280x720", "854x480", "640x360", "URI=\"v3.m3u8\""} {
		if !strings.Contains(master, want) {
			t.Errorf("missing %s in %s", want, master)
		}
	}
	source.Audio = ""
	single := strings.Join(Args("rtsp://mediamtx:8554/cam", "libx264", source, nil), " ")
	if strings.Contains(single, "-filter_complex") || strings.Contains(single, "-c:a") {
		t.Errorf("passthrough: %s", single)
	}
}

// TestFFmpegHLS tests the actual muxer when an FFmpeg binary is available to the test runner.
func TestFFmpegHLS(t *testing.T) {
	binary := os.Getenv("MTXUI_ABR_TEST_FFMPEG")
	if binary == "" {
		t.Skip("set MTXUI_ABR_TEST_FFMPEG to test the FFmpeg muxer")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "source.mkv")
	makeSource := exec.CommandContext(t.Context(), binary, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=25", "-f", "lavfi", "-i", "sine=sample_rate=48000",
		"-t", "7", "-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-c:a", "libopus", input)
	if b, err := makeSource.CombinedOutput(); err != nil {
		t.Fatalf("make source: %v %s", err, b)
	}
	source := Source{Width: 1280, Height: 720, Video: "h264", Audio: "opus"}
	args := Args(input, "libx264", source, Select(DefaultLadder(), source.Height))
	// A local file exercises the exact output options without needing an RTSP server.
	args = append(slices.Clone(args[:4]), args[8:]...)
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("encode HLS: %v %s", err, b)
	}
	for _, name := range []string{"v0.m3u8", "v1.m3u8", "v2.m3u8", "v3.m3u8"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !strings.Contains(string(b), "#EXTINF:") {
			t.Errorf("playlist %s: %v %s", name, err, b)
		}
	}
}
