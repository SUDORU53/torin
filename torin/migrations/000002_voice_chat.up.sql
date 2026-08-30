-- Voice management panel: link each temp voice channel to its "text in
-- voice" chat channel where the management panel is posted (panel phase).
ALTER TABLE temp_voice_channels
    ADD COLUMN chat_channel_id BIGINT;
