-- +goose Up
ALTER TABLE streams ADD COLUMN abr_enabled INTEGER NOT NULL DEFAULT 0 CHECK (abr_enabled IN (0, 1));
ALTER TABLE streams ADD COLUMN abr_ladder TEXT NOT NULL DEFAULT '[{"height":720,"video_bitrate_kbps":3000},{"height":480,"video_bitrate_kbps":1200},{"height":360,"video_bitrate_kbps":600}]';
