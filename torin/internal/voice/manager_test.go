package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/torin/torin/internal/core"
	"github.com/torin/torin/internal/storage"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ---- fakes ----

type fakeVoiceRepo struct {
	mu       sync.Mutex
	configs  map[int64]storage.VoiceConfiguration
	channels map[int64]storage.TempVoiceChannel
}

func newFakeVoiceRepo() *fakeVoiceRepo {
	return &fakeVoiceRepo{
		configs:  make(map[int64]storage.VoiceConfiguration),
		channels: make(map[int64]storage.TempVoiceChannel),
	}
}

func (f *fakeVoiceRepo) GetConfig(_ context.Context, guildID int64) (*storage.VoiceConfiguration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.configs[guildID]
	if !ok {
		return nil, core.ErrNotFound
	}
	return &c, nil
}
func (f *fakeVoiceRepo) UpsertConfig(_ context.Context, cfg storage.VoiceConfiguration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs[cfg.GuildID] = cfg
	return nil
}
func (f *fakeVoiceRepo) CreateTempChannel(_ context.Context, tc storage.TempVoiceChannel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channels[tc.ChannelID] = tc
	return nil
}
func (f *fakeVoiceRepo) GetTempChannel(_ context.Context, channelID int64) (*storage.TempVoiceChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tc, ok := f.channels[channelID]
	if !ok {
		return nil, core.ErrNotFound
	}
	return &tc, nil
}
func (f *fakeVoiceRepo) ListTracked(_ context.Context, guildID int64) ([]storage.TempVoiceChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.TempVoiceChannel
	for _, tc := range f.channels {
		if tc.GuildID == guildID && tc.Status != storage.VoiceDeleted {
			out = append(out, tc)
		}
	}
	return out, nil
}
func (f *fakeVoiceRepo) ListEmpty(_ context.Context) ([]storage.TempVoiceChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.TempVoiceChannel
	for _, tc := range f.channels {
		if tc.Status == storage.VoiceEmpty {
			out = append(out, tc)
		}
	}
	return out, nil
}
func (f *fakeVoiceRepo) MarkEmpty(_ context.Context, channelID int64, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tc := f.channels[channelID]
	tc.Status = storage.VoiceEmpty
	tc.LastEmptyAt = &at
	f.channels[channelID] = tc
	return nil
}
func (f *fakeVoiceRepo) MarkActive(_ context.Context, channelID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tc := f.channels[channelID]
	tc.Status = storage.VoiceActive
	tc.LastEmptyAt = nil
	f.channels[channelID] = tc
	return nil
}
func (f *fakeVoiceRepo) DeleteTempChannel(_ context.Context, channelID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.channels, channelID)
	return nil
}
func (f *fakeVoiceRepo) UpdateOwner(_ context.Context, channelID, ownerID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tc, ok := f.channels[channelID]
	if !ok {
		return core.ErrNotFound
	}
	tc.OwnerID = ownerID
	f.channels[channelID] = tc
	return nil
}

type fakeDiscordVoice struct {
	mu           sync.Mutex
	nextID       int64
	moved        []int64 // channel IDs users were moved to
	deleted      []int64
	memberCounts map[int64]int
	exists       map[int64]bool
	listResult   []core.VoiceChannelInfo
	createErr    error
	displayNames map[int64]string
}

func (f *fakeDiscordVoice) CreateVoiceChannel(_ context.Context, _, _ int64, _ string) (int64, error) {
	if f.createErr != nil {
		return 0, f.createErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	return f.nextID, nil
}
func (f *fakeDiscordVoice) MoveMember(_ context.Context, _, _, channelID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moved = append(f.moved, channelID)
	return nil
}
func (f *fakeDiscordVoice) DeleteChannel(_ context.Context, channelID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, channelID)
	return nil
}
func (f *fakeDiscordVoice) ChannelMemberCount(_ context.Context, _, channelID int64) (int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ex, ok := f.exists[channelID]; ok && !ex {
		return 0, false, nil
	}
	return f.memberCounts[channelID], true, nil
}
func (f *fakeDiscordVoice) ListVoiceChannels(_ context.Context, _ int64) ([]core.VoiceChannelInfo, error) {
	return f.listResult, nil
}
func (f *fakeDiscordVoice) ResolveDisplayName(_ context.Context, _, userID int64) (string, error) {
	if n, ok := f.displayNames[userID]; ok {
		return n, nil
	}
	return fmt.Sprintf("user-%d", userID), nil
}
func (f *fakeDiscordVoice) PostPanel(_ context.Context, _, _, _ int64, _ string) error {
	return nil
}
func (f *fakeDiscordVoice) DeleteChannelAndChat(_ context.Context, _, channelID, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, channelID)
	return nil
}

// ---- tests ----

func TestHandleVoiceStateCreatesTempChannel(t *testing.T) {
	repo := newFakeVoiceRepo()
	createCh := int64(999)
	_ = repo.UpsertConfig(context.Background(), storage.VoiceConfiguration{
		GuildID: 1, CreateChannelID: &createCh, NamingTemplate: "{owner}'s room",
	})
	dv := &fakeDiscordVoice{}
	m := New(repo, dv, testLogger())

	evt := core.Event{
		Type: core.EventVoiceStateUpdate, GuildID: 1, UserID: 42,
		Payload: core.VoiceStatePayload{ChannelID: createCh},
	}
	if err := m.HandleVoiceState(context.Background(), evt); err != nil {
		t.Fatalf("HandleVoiceState() error = %v", err)
	}
	if len(dv.moved) != 1 {
		t.Fatalf("expected the user to be moved once, moved = %v", dv.moved)
	}
	if len(repo.channels) != 1 {
		t.Fatalf("expected one tracked temp channel, got %d", len(repo.channels))
	}
}

func TestHandleVoiceStateNoConfigIsNoOp(t *testing.T) {
	repo := newFakeVoiceRepo()
	dv := &fakeDiscordVoice{}
	m := New(repo, dv, testLogger())

	evt := core.Event{Type: core.EventVoiceStateUpdate, GuildID: 1, UserID: 42,
		Payload: core.VoiceStatePayload{ChannelID: 5}}
	if err := m.HandleVoiceState(context.Background(), evt); err != nil {
		t.Fatalf("HandleVoiceState() error = %v", err)
	}
	if len(dv.moved) != 0 {
		t.Fatal("unconfigured guild should never move members")
	}
}

func TestCheckEmptyDeletesChannelWhenZeroMembers(t *testing.T) {
	repo := newFakeVoiceRepo()
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 5, GuildID: 1, OwnerID: 42, Status: storage.VoiceActive})
	dv := &fakeDiscordVoice{memberCounts: map[int64]int{5: 0}, exists: map[int64]bool{5: true}}
	m := New(repo, dv, testLogger())

	evt := core.Event{Type: core.EventVoiceStateUpdate, GuildID: 1, UserID: 42,
		Payload: core.VoiceStatePayload{ChannelID: 0, PreviousChannelID: 5}}
	if err := m.HandleVoiceState(context.Background(), evt); err != nil {
		t.Fatalf("HandleVoiceState() error = %v", err)
	}
	if len(dv.deleted) != 1 || dv.deleted[0] != 5 {
		t.Fatalf("voice channel should be deleted when it becomes empty, deleted=%v", dv.deleted)
	}
	if _, err := repo.GetTempChannel(context.Background(), 5); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("tracking should be deleted when the empty channel is removed")
	}
}

func TestCheckEmptyDeletesTrackingWhenChannelGone(t *testing.T) {
	repo := newFakeVoiceRepo()
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 5, GuildID: 1, OwnerID: 42})
	dv := &fakeDiscordVoice{exists: map[int64]bool{5: false}}
	m := New(repo, dv, testLogger())

	evt := core.Event{Type: core.EventVoiceStateUpdate, GuildID: 1, UserID: 42,
		Payload: core.VoiceStatePayload{PreviousChannelID: 5}}
	_ = m.HandleVoiceState(context.Background(), evt)

	if _, err := repo.GetTempChannel(context.Background(), 5); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("tracking should be dropped when the channel no longer exists")
	}
}

func TestCheckEmptyReactivatesOnRejoin(t *testing.T) {
	repo := newFakeVoiceRepo()
	now := time.Now()
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 5, GuildID: 1, OwnerID: 42})
	_ = repo.MarkEmpty(context.Background(), 5, now)
	dv := &fakeDiscordVoice{memberCounts: map[int64]int{5: 1}, exists: map[int64]bool{5: true}}
	m := New(repo, dv, testLogger())

	evt := core.Event{Type: core.EventVoiceStateUpdate, GuildID: 1, UserID: 7,
		Payload: core.VoiceStatePayload{ChannelID: 99, PreviousChannelID: 5}}
	_ = m.HandleVoiceState(context.Background(), evt)

	tc, _ := repo.GetTempChannel(context.Background(), 5)
	if tc.Status != storage.VoiceActive {
		t.Fatalf("Status = %v, want active after rejoin", tc.Status)
	}
}

func TestSweepEmptyChannelsRespectsGracePeriod(t *testing.T) {
	repo := newFakeVoiceRepo()
	_ = repo.UpsertConfig(context.Background(), storage.VoiceConfiguration{GuildID: 1, GracePeriod: time.Hour})
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 5, GuildID: 1, OwnerID: 42})
	_ = repo.MarkEmpty(context.Background(), 5, time.Now()) // just went empty, within grace

	dv := &fakeDiscordVoice{}
	m := New(repo, dv, testLogger())

	n, err := m.SweepEmptyChannels(context.Background())
	if err != nil {
		t.Fatalf("SweepEmptyChannels() error = %v", err)
	}
	if n != 0 {
		t.Fatalf("removed = %d, want 0 (still within grace period)", n)
	}
}

func TestSweepEmptyChannelsRemovesExpired(t *testing.T) {
	repo := newFakeVoiceRepo()
	_ = repo.UpsertConfig(context.Background(), storage.VoiceConfiguration{GuildID: 1, GracePeriod: time.Millisecond})
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 5, GuildID: 1, OwnerID: 42})
	_ = repo.MarkEmpty(context.Background(), 5, time.Now().Add(-time.Hour))

	dv := &fakeDiscordVoice{}
	m := New(repo, dv, testLogger())

	n, err := m.SweepEmptyChannels(context.Background())
	if err != nil {
		t.Fatalf("SweepEmptyChannels() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("removed = %d, want 1", n)
	}
	if len(dv.deleted) != 1 || dv.deleted[0] != 5 {
		t.Fatalf("expected Discord channel 5 to be deleted, deleted = %v", dv.deleted)
	}
	if _, err := repo.GetTempChannel(context.Background(), 5); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("tracking row should be removed after sweep")
	}
}

func TestRandomVoicePicksCandidateWithCapacity(t *testing.T) {
	repo := newFakeVoiceRepo()
	dv := &fakeDiscordVoice{listResult: []core.VoiceChannelInfo{
		{ChannelID: 1, UserLimit: 2, UserCount: 2}, // full
		{ChannelID: 2, UserLimit: 0, UserCount: 5}, // unlimited
	}}
	m := New(repo, dv, testLogger())

	if err := m.RandomVoice(context.Background(), 1, 42); err != nil {
		t.Fatalf("RandomVoice() error = %v", err)
	}
	if len(dv.moved) != 1 || dv.moved[0] != 2 {
		t.Fatalf("moved = %v, want [2] (only non-full channel)", dv.moved)
	}
}

func TestRandomVoiceNoCandidatesReturnsNotFound(t *testing.T) {
	repo := newFakeVoiceRepo()
	dv := &fakeDiscordVoice{listResult: []core.VoiceChannelInfo{{ChannelID: 1, UserLimit: 1, UserCount: 1}}}
	m := New(repo, dv, testLogger())

	if err := m.RandomVoice(context.Background(), 1, 42); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("RandomVoice() error = %v, want core.ErrNotFound", err)
	}
}

func TestReconcileGuildDropsGoneChannelsAndFixesStatus(t *testing.T) {
	repo := newFakeVoiceRepo()
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 1, GuildID: 1, OwnerID: 1, Status: storage.VoiceActive})
	_ = repo.CreateTempChannel(context.Background(), storage.TempVoiceChannel{ChannelID: 2, GuildID: 1, OwnerID: 2, Status: storage.VoiceActive})

	dv := &fakeDiscordVoice{
		exists:       map[int64]bool{1: false, 2: true},
		memberCounts: map[int64]int{2: 0},
	}
	m := New(repo, dv, testLogger())

	if err := m.ReconcileGuild(context.Background(), 1); err != nil {
		t.Fatalf("ReconcileGuild() error = %v", err)
	}
	if _, err := repo.GetTempChannel(context.Background(), 1); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("channel 1 (gone from Discord) should be dropped")
	}
	tc, err := repo.GetTempChannel(context.Background(), 2)
	if err != nil {
		t.Fatalf("GetTempChannel(2) error = %v", err)
	}
	if tc.Status != storage.VoiceEmpty {
		t.Fatalf("channel 2 status = %v, want empty (0 members found on reconcile)", tc.Status)
	}
}
