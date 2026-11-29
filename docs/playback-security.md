# Playback Security

Open **Playback Security** in the admin menu. Enter the websites hosting your browser player under
**Allowed domains**. Use names such as `player.example.org` or `localhost:3000`, one per line.
Add subdomains individually. Same-origin playback on the streaming server is allowed.

Copy a source or adaptive `.m3u8` URL from the stream list on that page. Source links require HLS
to be enabled in MediaMTX. Adaptive links require ABR to be active on the stream. With hls.js, the
player fetches playlists and segments using CORS. For a cross-origin native HLS video element,
set `crossorigin="anonymous"` before setting its source.

Public streams play without a key. Private streams require an authorized session or a read
credential in the Authorization header. Browsers enforce the allowed domains through CORS.
Publishing and direct RTSP, RTMP, and SRT continue to use their existing access rules.
