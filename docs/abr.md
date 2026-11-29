# Adaptive bitrate streaming

Enable **ABR (auto bitrate)** in a stream's settings and save. When the stream is live, the ABR worker
copies the source video to the top HLS rendition and encodes only the ladder entries below the source
height. The default ladder offers 720p at 3000 kbps, 480p at 1200 kbps, and 360p at 600 kbps.
A 720p source produces 720p passthrough plus 480p and 360p. Removing all rows produces passthrough only.

The stream page shows the current state and copy buttons for the adaptive HLS URL and source WebRTC URL.
On supported browsers, **Auto** selects an HLS rendition based on bandwidth and **Quality** can pin a level.
Native HLS players handle quality selection themselves.

## Prepare the stream

Enable RTSP under **Configuration → Quick setup**. The worker reads via RTSP over the Docker network
regardless of the encoder's ingest protocol. You can keep the public RTSP port closed when external clients
do not need it. In OBS use H.264, a 2-second keyframe interval, CBR, and no B-frames for clean switching
and maximum browser compatibility. The source rendition retains the encoder's keyframes and codec.
The worker copies AAC audio or encodes it to AAC once and serves it as a shared audio rendition.

Each lower rendition adds CPU load. Measure live encoding on the deployment host before enabling ABR on
several high-resolution or high-frame-rate streams. Reduce the number or size of rungs if encoding cannot
keep up. The worker runs idle when there are no live streams with ABR enabled.

`ABR_ENCODER` defaults to `libx264` and this release implements software encoding. A future hardware
deployment can use a Compose override to pass a VAAPI render device such as `/dev/dri/renderD128` to
the worker, or request NVIDIA GPU access through the NVIDIA Container Toolkit for NVENC. Those paths
also require a compatible FFmpeg image and changes to the worker's filter and encoder options.

## Viewing and DNS

With one hostname, the adaptive URL is `https://DOMAIN/abr/EN/master.m3u8`. To give it a separate
hostname, set `VIEW_DOMAIN=mtxv.example.org` in `.env` and create an additional A record pointing to the
server. Both names need working HTTPS. The default Compose deployment uses the sidecar's ACME manager.
The [deployment script](../deploy.sh) installs Nginx and uses Certbot for both names instead.

Public watch pages and external playback can use the viewer hostname. Signed-in private browser
playback uses the UI hostname. A private ABR URL in an external player needs a read key on each request
as HTTP Basic credentials (key name and secret) or as `Authorization: Bearer NAME:SECRET`. Choose a
player that sends the header for playlists and segments. Do not put the key in the URL.

## Troubleshooting

- **RTSP required** means the worker cannot read from MediaMTX until RTSP is enabled.
- **Waiting for stream** means no live source has been detected. A holding screen does not start the worker.
- **Transcoder error** means the worker will retry. Check `docker compose logs abr`.
- If the higher rendition stutters or switching is uneven, check OBS's keyframe interval and available CPU.
- To test locally, run `./dev up` using Bash and Docker, open the UI at `http://127.0.0.1:18080`,
  and create a managed stream named `test` if needed. Enable ABR for it to use the bundled test publisher.
