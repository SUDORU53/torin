package setup

import (
	"context"
	"errors"
	"testing"

	"github.com/torin/torin/internal/storage"
)

type fakeActions struct {
	everyone  int64
	manage    bool
	manageErr error

	catID, textID, voiceID  int64
	createdCategory         string
	textParent, voiceParent int64
	privateChan             int64
}

func (f *fakeActions) CreateCategory(guildID int64, name string) (int64, error) {
	f.createdCategory = name
	f.catID = 100
	return f.catID, nil
}
func (f *fakeActions) CreateTextChannel(guildID, parentID int64, name string) (int64, error) {
	f.textParent = parentID
	f.textID = 101
	return f.textID, nil
}
func (f *fakeActions) CreateVoiceChannel(guildID, parentID int64, name string) (int64, error) {
	f.voiceParent = parentID
	f.voiceID = 102
	return f.voiceID, nil
}
func (f *fakeActions) SetChannelPrivate(channelID, everyoneRoleID int64) error {
	f.privateChan = channelID
	return nil
}
func (f *fakeActions) EveryoneRoleID(guildID int64) (int64, error) { return f.everyone, nil }
func (f *fakeActions) HasManageGuild(guildID, userID int64) (bool, error) {
	return f.manage, f.manageErr
}

type fakeSettings struct{ modLogGuild, modLogChan int64 }

func (s *fakeSettings) UpdateModLogChannel(_ context.Context, guildID, channelID int64) error {
	s.modLogGuild, s.modLogChan = guildID, channelID
	return nil
}

type fakeVoice struct{ cfg storage.VoiceConfiguration }

func (v *fakeVoice) UpsertConfig(_ context.Context, cfg storage.VoiceConfiguration) error {
	v.cfg = cfg
	return nil
}

func TestRunBootstrapsServer(t *testing.T) {
	a := &fakeActions{everyone: 555, manage: true}
	s := &fakeSettings{}
	v := &fakeVoice{}
	svc := New(a, s, v, nil)

	res, err := svc.Run(context.Background(), 42, 7)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if a.createdCategory != "TORIN" {
		t.Errorf("category name = %q, want TORIN", a.createdCategory)
	}
	if a.textParent != a.catID || a.voiceParent != a.catID {
		t.Errorf("channels not nested under category: textParent=%d voiceParent=%d cat=%d",
			a.textParent, a.voiceParent, a.catID)
	}
	if a.privateChan != a.textID {
		t.Errorf("mod-log not set private: privateChan=%d want %d", a.privateChan, a.textID)
	}
	if s.modLogGuild != 42 || s.modLogChan != a.textID {
		t.Errorf("mod-log not persisted: %+v", s)
	}
	if v.cfg.CreateChannelID == nil || *v.cfg.CreateChannelID != a.voiceID {
		t.Errorf("voice hub not persisted: %+v", v.cfg)
	}
	if res.CategoryID != a.catID || res.ModLogChanID != a.textID || res.VoiceHubID != a.voiceID {
		t.Errorf("result = %+v", res)
	}
}

func TestRunRequiresManageGuild(t *testing.T) {
	a := &fakeActions{manage: false}
	svc := New(a, &fakeSettings{}, &fakeVoice{}, nil)

	if _, err := svc.Run(context.Background(), 42, 7); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Run() error = %v, want ErrNotAuthorized", err)
	}
}

func TestRunPropagatesManageError(t *testing.T) {
	a := &fakeActions{manageErr: errors.New("boom")}
	svc := New(a, &fakeSettings{}, &fakeVoice{}, nil)

	if _, err := svc.Run(context.Background(), 42, 7); err == nil || err.Error() != "boom" {
		t.Fatalf("Run() error = %v, want boom", err)
	}
}
