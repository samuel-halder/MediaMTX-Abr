package abr

import (
	"fmt"
	"strconv"
	"strings"
)

// Source is the probed input video and optional audio.
type Source struct {
	Width   int
	Height  int
	FPS     string
	Video   string
	Audio   string
	Bitrate int
}

// Args builds FFmpeg arguments for source passthrough, scaled renditions, and shared audio.
func Args(input, encoder string, source Source, ladder []Rung) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-rtsp_transport", "tcp", "-timeout", "5000000", "-i", input}
	if len(ladder) > 0 {
		var filter strings.Builder
		if len(ladder) > 1 {
			fmt.Fprintf(&filter, "[0:v:0]split=%d", len(ladder))
			for i := range ladder {
				fmt.Fprintf(&filter, "[in%d]", i)
			}
			filter.WriteByte(';')
		}
		for i, rung := range ladder {
			label := "0:v:0"
			if len(ladder) > 1 {
				label = fmt.Sprintf("in%d", i)
			}
			fmt.Fprintf(&filter, "[%s]scale=-2:%d,format=yuv420p[out%d];", label, rung.Height, i)
		}
		args = append(args, "-filter_complex", strings.TrimSuffix(filter.String(), ";"))
	}
	args = append(args, "-map", "0:v:0", "-c:v:0", "copy")
	variants := []string{"v:0"}
	for i, rung := range ladder {
		n := strconv.Itoa(i + 1)
		kbps := strconv.Itoa(rung.VideoBitrateKbps) + "k"
		args = append(args, "-map", fmt.Sprintf("[out%d]", i), "-c:v:"+n, encoder,
			"-preset:v:"+n, "veryfast", "-b:v:"+n, kbps, "-maxrate:v:"+n, kbps,
			"-bufsize:v:"+n, strconv.Itoa(2*rung.VideoBitrateKbps)+"k", "-sc_threshold:v:"+n, "0",
			"-force_key_frames:v:"+n, "expr:gte(t,n_forced*2)")
		variants = append(variants, "v:"+n)
	}
	if source.Audio != "" {
		codec := "aac"
		if source.Audio == "aac" {
			codec = "copy"
		}
		args = append(args, "-map", "0:a:0", "-c:a", codec)
		for i := range variants {
			variants[i] += ",agroup:audio"
		}
		variants = append(variants, "a:0,agroup:audio,default:yes")
	}
	return append(args, "-f", "hls", "-hls_time", "2", "-hls_list_size", "6", "-hls_start_number_source", "epoch_us",
		"-hls_flags", "delete_segments+independent_segments+temp_file", "-hls_segment_filename", "v%v_%d.ts",
		"-master_pl_name", "ffmpeg.m3u8", "-var_stream_map", strings.Join(variants, " "), "v%v.m3u8")
}

// Master builds the public playlist, including a source bandwidth estimate when RTSP provides none.
func Master(source Source, ladder []Rung) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	audio := ""
	if source.Audio != "" {
		audio = `,AUDIO="audio"`
		fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",NAME=\"Audio\",DEFAULT=YES,AUTOSELECT=YES,URI=\"v%d.m3u8\"\n", len(ladder)+1)
	}
	bitrate := source.Bitrate
	if bitrate <= 0 {
		bitrate = max(400000, source.Width*source.Height*4)
	}
	if audio != "" {
		bitrate += 192000
	}
	fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d%s\nv0.m3u8\n", bitrate, source.Width, source.Height, audio)
	for i, rung := range ladder {
		width := 2 * ((source.Width*rung.Height + source.Height) / (2 * source.Height))
		bitrate := rung.VideoBitrateKbps * 1000
		if audio != "" {
			bitrate += 192000
		}
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d%s\nv%d.m3u8\n", bitrate, width, rung.Height, audio, i+1)
	}
	return b.String()
}
