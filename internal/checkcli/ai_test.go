package checkcli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/witkitlab/witshield/internal/ai"
	"github.com/witkitlab/witshield/internal/domain"
)

func TestExplainOutputTokenLimit(t *testing.T) {
	for _, test := range []struct {
		name  string
		value string
		want  int
	}{
		{"default", "", 1200},
		{"explicit override", "4096", 4096},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("WITSHIELD_AI_MAX_OUTPUT_TOKENS", test.value)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Limit int `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Limit != test.want {
					t.Errorf("request max_tokens = %d, want %d (decode error: %v)", request.Limit, test.want, err)
				}
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"解释正文"}}]}`)
			}))
			defer server.Close()

			cfg := ai.Config{Protocol: domain.AIProtocolOpenAIChat, BaseURL: server.URL, Model: "fixture"}
			answer, err := Explain(context.Background(), cfg, domain.Report{})
			if err != nil || answer != "解释正文" {
				t.Fatalf("Explain returned %q, %v", answer, err)
			}
		})
	}
}
