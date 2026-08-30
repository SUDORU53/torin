package discord

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/torin/torin/internal/voicepanel"
)

func TestRenderPanelV2(t *testing.T) {
	v := &VoiceActions{}
	panel := &voicepanel.Panel{
		Header:    "Заголовок",
		OwnerName: "Иван",
		Sections: []voicepanel.Section{
			{
				Groups: [][]voicepanel.Button{
					{
						{Emoji: "👍", Label: "Yes", Action: "yes"},
						{Emoji: "👎", Label: "No", Action: "no"},
					},
				},
			},
		},
	}
	comps := v.renderPanel(panel, 123456789, "")
	if len(comps) != 1 {
		t.Fatalf("want 1 component (container), got %d", len(comps))
	}
	b, err := json.Marshal(comps)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	t.Logf("V2 payload:\n%s", s)
	for _, want := range []string{`"type":17`, `accent_color`, `"type":10`, `"type":1`, `"type":2`, `torinvp:yes:123456789`} {
		if !strings.Contains(s, want) {
			t.Errorf("marshaled V2 json missing %s", want)
		}
	}
	_ = discordgo.Button{}
}

func TestPanelActions(t *testing.T) {
	actions := allActions()
	if len(actions) < 14 {
		t.Fatalf("allActions() len = %d, want >= 14", len(actions))
	}
}
