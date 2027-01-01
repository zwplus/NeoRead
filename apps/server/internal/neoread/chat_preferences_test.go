package neoread

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatPreferencePersistence(t *testing.T) {
	root := testLibraryDir(t)
	open := func() *Server {
		t.Helper()
		store, err := OpenStore(root)
		if err != nil {
			t.Fatal(err)
		}
		return NewServer(store, "test-secret", "")
	}
	s := open()
	closeServer := func() { s.Close(); s.Store.DB.Close() }
	defer closeServer()
	config := func(method, body string) AIConfig {
		t.Helper()
		out := request(t, s, method, "/api/ai/config", strings.NewReader(body))
		if out.Code != 200 {
			t.Fatal(out.Code, out.Body.String())
		}
		c := decodeBody[AIConfig](t, out.Body.Bytes())
		if c.DefaultChatSystemPrompt != defaultChatSystemPrompt || c.DefaultChatSystemPrompt == "" {
			t.Fatal("missing built-in preference")
		}
		return c
	}
	for _, c := range []AIConfig{config("GET", ""), config("PUT", `{"translationPrompt":"保留术语"}`)} {
		if c.ChatSystemPrompt != nil {
			t.Fatal("fresh or legacy config should inherit the default")
		}
	}
	config("PUT", `{"chatSystemPrompt":"  只用短句  ","defaultChatSystemPrompt":"ignored"}`)
	closeServer()
	s = open()
	long := strings.Repeat("字", 6001)
	if out := request(t, s, "PUT", "/api/ai/config", strings.NewReader(jsonText(AIConfig{ChatSystemPrompt: &long}))); out.Code != 400 {
		t.Fatal(out.Code)
	}
	for _, c := range []AIConfig{config("GET", ""), config("PUT", "{}")} {
		if c.ChatSystemPrompt == nil || *c.ChatSystemPrompt != "只用短句" || c.TranslationPrompt == nil || *c.TranslationPrompt != "保留术语" {
			t.Fatal("lost independent preferences")
		}
	}
	config("PUT", `{"chatSystemPrompt":""}`)
	closeServer()
	s = open()
	if c := config("GET", ""); c.ChatSystemPrompt != nil || s.aiConfig().DefaultChatSystemPrompt != "" {
		t.Fatal("reset should remove the override and inherit the current default")
	}
}

func TestChatPreferenceScope(t *testing.T) {
	custom := "CUSTOM-PREFERENCE"
	for _, kind := range []string{"", "book", "paper"} {
		chat := &chatInput{readingKind: kind, SessionID: "session"}
		if kind != "" {
			chat.DocumentID = "doc"
			chat.Agent = &documentAgent{}
		}
		in := AIInput{Chat: chat}
		for _, tools := range []chatTools{{}, {documents: true, library: true, web: true}} {
			chat.systemPreference = nil
			base := in.chatSystemPrompt(tools)
			chat.systemPreference = &custom
			if strings.Count(base, defaultChatSystemPrompt) != 1 || in.chatSystemPrompt(tools) != strings.Replace(base, defaultChatSystemPrompt, custom, 1) {
				t.Fatalf("wrong preference or changed built-in rules for %q", kind)
			}
		}
	}
	for _, in := range []AIInput{{}, {SystemPrompt: translationSystemPrompt}, {SystemPrompt: skillDraftSystemPrompt}, {SystemPrompt: venueLookupInstructions, Chat: &chatInput{systemPreference: &custom}}} {
		system := in.systemPrompt()
		if in.Chat != nil {
			system = in.chatSystemPrompt(chatTools{web: true})
		}
		if strings.Contains(system, custom) || strings.Contains(system, defaultChatSystemPrompt) {
			t.Fatal("preference leaked into internal task")
		}
	}
}

func TestChatPreferenceNextTurn(t *testing.T) {
	piTestRuntime(t)
	s, _ := prepareConversationFixture(t)
	defer s.Close()
	const custom = "CUSTOM-PREFERENCE"
	const translation = "TRANSLATION-ONLY"
	systems := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			respond(w, 200, map[string]any{"data": []any{map[string]string{"id": "test"}}})
			return
		}
		var body struct {
			Messages []toolCompletionMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) < 2 {
			t.Error("missing messages", err)
			w.WriteHeader(400)
			return
		}
		var system string
		for _, m := range body.Messages {
			if m.Role == "system" || m.Role == "developer" {
				text, ok := m.Content.(string)
				if !ok {
					t.Errorf("expected system text, got %T", m.Content)
				}
				system += text
			} else if strings.Contains(jsonText(m.Content), custom) {
				t.Error("preference leaked into history")
			}
		}
		select {
		case systems <- system:
		default:
			t.Error("unexpected model request")
		}
		writeAPIReply(w, "回答")
	}))
	defer upstream.Close()
	configureDocumentAPI(t, s, upstream.URL)
	session := createSessionTest(t, s)
	for _, want := range []string{defaultChatSystemPrompt, custom, defaultChatSystemPrompt} {
		c := publicConfig(s.aiConfig())
		prompt := ""
		if want == custom {
			prompt = custom
		}
		style := translation
		c.ChatSystemPrompt = &prompt
		c.TranslationPrompt = &style
		if out := request(t, s, "PUT", "/api/ai/config", strings.NewReader(jsonText(c))); out.Code != 200 {
			t.Fatal(out.Code, out.Body.String())
		}
		run := awaitRunTest(t, s, startSessionTest(t, s, session, "解释这段"))
		if run.Status != "completed" {
			t.Fatal(run.Status, run.Error)
		}
		select {
		case system := <-systems:
			if strings.Count(system, want) != 1 || strings.Contains(system, translation) ||
				strings.Contains(system, custom) != (want == custom) ||
				strings.Contains(system, defaultChatSystemPrompt) != (want == defaultChatSystemPrompt) ||
				!strings.Contains(system, "你是 NeoRead") {
				t.Fatalf("wrong system message on %s turn (%d bytes)", run.Status, len(system))
			}
		default:
			t.Fatalf("no provider request for run %+v", run.ChatRun)
		}
	}
}
