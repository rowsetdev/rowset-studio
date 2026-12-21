package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type shellRoundTripper func(*http.Request) (*http.Response, error)

func (transport shellRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func shellTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestShellKeepsRunningQueriesAndDraftsInTheirTabs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan string, 2)
	release := make(chan struct{})
	session := &cliSession{
		base: "http://127.0.0.1",
		client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
			var request struct{ SQL string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				return nil, err
			}
			if strings.HasPrefix(request.SQL, "wait") {
				started <- r.URL.Path
				select {
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-release:
				}
			}
			return shellTestResponse(200, fmt.Sprintf(`{"columns":["answer"],"rows":[[%q]],"rowCount":1}`, request.SQL)), nil
		})},
	}
	first := cliConnection{ID: "first", Name: "Warehouse", Engine: "postgres", Database: "reporting"}
	second := cliConnection{ID: "second", Name: "Scratch", Engine: "sqlite"}
	shell := newShellWorkspace(ctx, session, []cliConnection{first, second}, "table", 100)
	shell.addTab(first, "")
	shell.Init()
	shell.tabs[0].editor.SetValue("wait for warehouse")
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	if cmd == nil {
		t.Fatal("starting a query did not return a command")
	}
	finished := make(chan tea.Msg, 1)
	go func() { finished <- cmd() }()
	select {
	case path := <-started:
		if path != "/api/connections/first/query" {
			t.Fatal(path)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	shell.Update(tea.KeyMsg{Type: tea.KeyDown})
	shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(shell.tabs) != 2 || shell.active != 1 || shell.tabs[1].connection.ID != "second" {
		t.Fatal("the connection picker did not open a second tab")
	}
	shell.tabs[1].editor.SetValue("run in scratch")
	_, cmd = shell.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	if cmd == nil {
		t.Fatal("the second tab could not start a query")
	}
	shell.Update(cmd())
	if shell.runningCount() != 1 || shell.tabs[1].marker != "done" {
		t.Fatal("the second tab did not finish independently")
	}
	close(release)
	select {
	case result := <-finished:
		shell.Update(result)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if shell.active != 1 || shell.runningCount() != 0 {
		t.Fatal("a background result changed the active tab or left it running")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyF6})
	if shell.active != 0 || shell.tabs[0].editor.Value() != "" || shell.tabs[1].editor.Value() != "" {
		t.Fatal("executed input was not cleared")
	}
	if !strings.Contains(shell.tabs[0].transcript, "wait for warehouse") {
		t.Fatal("the background result was not kept in its originating tab")
	}
	shell.Update(tea.WindowSizeMsg{Width: 78, Height: 23})
	lines := strings.Split(shell.View(), "\n")
	if len(lines) != 23 || !strings.Contains(ansi.Strip(lines[len(lines)-1]), "[Ctrl+Q] Quit") {
		t.Fatalf("footer misses the bottom of the terminal: %d lines", len(lines))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 78 {
			t.Fatalf("the screen wraps after resize: %q", line)
		}
	}
}

func TestShellCancelsOnlyTheActiveTab(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shell := newShellWorkspace(ctx, nil, nil, "table", 100)
	first, second := cliConnection{ID: "first"}, cliConnection{ID: "second"}
	shell.addTab(first, "")
	shell.addTab(second, "")
	firstContext, cancelFirst := context.WithCancel(ctx)
	secondContext, cancelSecond := context.WithCancel(ctx)
	shell.tabs[0].cancel, shell.tabs[1].cancel = cancelFirst, cancelSecond
	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if len(shell.tabs) != 2 {
		t.Fatal("closing a running tab should keep it open")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyF8})
	if firstContext.Err() != nil || secondContext.Err() != context.Canceled {
		t.Fatal("F8 should cancel only the active tab")
	}
}

func TestCLIConcurrentQueriesRefreshSessionOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var refreshes atomic.Int32
	session := &cliSession{
		base: "http://127.0.0.1", token: "expired",
		client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/auth/refresh" {
				refreshes.Add(1)
				return shellTestResponse(200, `{"accessToken":"fresh"}`), nil
			}
			if r.Header.Get("Authorization") != "Bearer fresh" {
				return shellTestResponse(401, "{}"), nil
			}
			return shellTestResponse(200, `{"columns":["answer"],"rows":[[1]],"rowCount":1}`), nil
		})},
	}
	var queries sync.WaitGroup
	for range 8 {
		queries.Go(func() {
			result, err := session.query(ctx, cliConnection{ID: "saved", Engine: "sqlite"}, "", "SELECT 1", 100)
			if err != nil || result.RowCount != 1 {
				t.Errorf("query returned %v, %v", result, err)
			}
		})
	}
	queries.Wait()
	if count := refreshes.Load(); count != 1 {
		t.Fatalf("%d token refreshes for one expired access token", count)
	}
}

func TestShellEnterRunsAndLeavesNextPromptReady(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		return shellTestResponse(200, `{"columns":["n"],"rows":[[1]],"rowCount":1}`), nil
	})}}
	shell := newShellWorkspace(context.Background(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "a", Name: "Production", Engine: "postgres", Database: "app"}, "")
	tab := shell.tabs[0]
	shell.Init()
	tab.editor.SetValue("SELECT (")
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(tab.editor.Value(), "\n") || tab.cancel != nil {
		t.Fatal("unfinished query should continue")
	}
	tab.editor.SetValue("SELECT 1;")
	// Enter must run even when a completion menu is visible.
	shell.completion = &shellCompletion{items: []shellSuggestion{{insert: "unused"}}}
	_, cmd = shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || tab.editor.Value() != "" {
		t.Fatal("Enter should submit and clear input")
	}
	shell.Update(cmd())
	if !strings.Contains(tab.transcript, "Production [postgres · app]> SELECT 1;") || !strings.Contains(tab.transcript, "1 rows") {
		t.Fatal(tab.transcript)
	}
	if !strings.Contains(shell.View(), "Production [postgres · app]>") {
		t.Fatal("connection prompt missing")
	}
	tab.editor.SetValue("SELECT 2;")
	_, cmd = shell.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	if tab.cancel != nil || !strings.Contains(tab.editor.Value(), "\n") {
		t.Fatal("Alt+Enter should add a line")
	}
}
