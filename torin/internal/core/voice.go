package core

// VoiceChannelInfo describes one voice channel's current capacity,
// shared between internal/discord (producer) and internal/voice
// (consumer) so neither package depends on the other directly.
type VoiceChannelInfo struct {
	ChannelID int64
	UserLimit int // 0 = unlimited
	UserCount int
}
