package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAIPromptCarriesTheTaskStatementAndSchema(t *testing.T) {
	prompt := aiPrompt(aiAskInput{Task: "optimize", SQL: "SELECT * FROM orders", Plan: "Seq Scan"}, "TABLE public.orders\n  id integer PK\n  INDEX orders_pkey (id)\n")
	for _, want := range []string{"faster", "SELECT * FROM orders", "Seq Scan", "orders_pkey", "no data"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt misses %q:\n%s", want, prompt)
		}
	}
	fix := aiPrompt(aiAskInput{Task: "fix", SQL: "SELECT a, count(*) FROM t", Error: "column a must appear in the GROUP BY clause"}, "")
	if !strings.Contains(fix, "GROUP BY clause") || !strings.Contains(fix, "No schema was shared") {
		t.Errorf("fix prompt:\n%s", fix)
	}
}

func TestFirstSQLBlockTakesTheStatementToInsert(t *testing.T) {
	answer := "Here you go:\n\n```sql\nSELECT 1\nFROM dual\n```\n\nIt returns one row."
	if got := firstSQLBlock(answer); got != "SELECT 1\nFROM dual" {
		t.Fatalf("got %q", got)
	}
	if got := firstSQLBlock("No statement needed."); got != "" {
		t.Fatalf("got %q", got)
	}
}

// A key saved for one provider must not be sent to another. The settings
// form offers to keep the saved key, so a change of provider that carried it
// over would put an Anthropic key in an OpenAI request.
func TestChangingProviderDoesNotKeepTheOtherProvidersKey(t *testing.T) {
	s, identity := personalServer(t)
	save := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		s.saveAISettings(w, personalRequest(identity, body))
		return w
	}
	if w := save(`{"provider":"anthropic","apiKey":"sk-ant-secret","shareSchema":true}`); w.Code != 200 {
		t.Fatalf("saving the first provider: %d %s", w.Code, w.Body.String())
	}
	if w := save(`{"provider":"openai","shareSchema":true}`); w.Code != 400 {
		t.Fatalf("switching provider without a key: want 400, got %d %s", w.Code, w.Body.String())
	}
	settings, err := s.store.AISettings(context.Background(), identity.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Provider != "anthropic" {
		t.Fatalf("the refused change was saved anyway: %q", settings.Provider)
	}
	if w := save(`{"provider":"anthropic","model":"claude-sonnet-5","shareSchema":false}`); w.Code != 200 {
		t.Fatalf("keeping the key of the same provider: %d %s", w.Code, w.Body.String())
	}
	if w := save(`{"provider":"openai","apiKey":"sk-openai-own","shareSchema":true}`); w.Code != 200 {
		t.Fatalf("switching provider with its own key: %d %s", w.Code, w.Body.String())
	}
	settings, err = s.store.AISettings(context.Background(), identity.UserID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := s.vault.Decrypt(settings.Ciphertext, settings.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "sk-openai-own" {
		t.Fatalf("the stored key is %q", plain)
	}
}
