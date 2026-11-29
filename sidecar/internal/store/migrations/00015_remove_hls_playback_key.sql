-- +goose Up
UPDATE meta SET value = json_remove(value, '$.key')
WHERE key = 'hls_playback_policy' AND json_valid(value);
