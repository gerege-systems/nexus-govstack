package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/mcpclient"
)

// reader is chain that also keeps what each round handed the model.
type reader struct {
	chain
	seen []string
}

func (m *reader) GenerateContent(ctx context.Context, req gemini.Request) (gemini.Response, error) {
	raw, _ := json.Marshal(req.Contents)
	m.seen = append(m.seen, string(raw))
	return m.chain.GenerateContent(ctx, req)
}

// A connector's interface goes to the person with the answer, named by its
// connector, and never to the model, whatever the data policy lets it read.
func TestAConnectorsInterfaceIsThePersonsNotTheModels(t *testing.T) {
	for _, policy := range []string{"local", "blind"} {
		UseConnectors(func(context.Context, string) []ConnectorTool {
			return []ConnectorTool{{Connector: "Weather", Name: "forecast", ReadOnly: true,
				Call: func(context.Context, map[string]any) (map[string]any, error) {
					return map[string]any{"result": "sunny", mcpclient.UIKey: []mcpclient.UI{{URI: "ui://weather/today", HTML: "<b>secret-markup</b>"}}}, nil
				}}}
		})
		t.Setenv("AI_DATA_POLICY", policy)
		t.Setenv("AI_PROVIDER", "openai")
		t.Setenv("OPENAI_API_KEY", "k")
		t.Setenv("GEMINI_MODEL", "")
		model := &reader{chain: chain{calls: []gemini.FunctionCall{{Name: "c_weather__forecast"}}}}
		s := &CopilotService{chat: model, chatFor: [3]string{"openai", "", "k"}}

		resp, err := s.Query(asMember(false), CopilotRequest{Prompt: "Weather?", WorkspaceID: "workspace-1", Session: "session-1"})
		UseConnectors(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.Widgets) != 1 || resp.Widgets[0] != (Widget{Connector: "Weather", URI: "ui://weather/today", HTML: "<b>secret-markup</b>"}) {
			t.Errorf("%s: widgets %+v", policy, resp.Widgets)
		}
		for _, seen := range model.seen {
			if strings.Contains(seen, "secret-markup") || strings.Contains(seen, mcpclient.UIKey) {
				t.Errorf("%s: the model was handed the interface: %s", policy, seen)
			}
		}
		if strings.Contains(resp.Answer, "secret-markup") {
			t.Errorf("%s: the interface was written into the answer: %s", policy, resp.Answer)
		}
	}
}
