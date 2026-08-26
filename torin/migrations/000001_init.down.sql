DROP INDEX IF EXISTS idx_policies_guild_enabled;
DROP INDEX IF EXISTS idx_temp_voice_gc;
DROP INDEX IF EXISTS idx_audit_guild_time;
DROP INDEX IF EXISTS idx_cases_guild_time;
DROP INDEX IF EXISTS idx_cases_guild_user_time;
DROP INDEX IF EXISTS idx_strikes_active;

DROP TABLE IF EXISTS temp_voice_channels;
DROP TABLE IF EXISTS voice_configuration;
DROP TABLE IF EXISTS permissions;
DROP TABLE IF EXISTS automation_policies;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS violations;
DROP TABLE IF EXISTS strikes;
DROP TABLE IF EXISTS moderation_cases;
DROP TABLE IF EXISTS guild_settings;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS guilds;
