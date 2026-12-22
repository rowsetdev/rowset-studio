package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/auth"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/config"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

func newAuthTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	data, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "rowset.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = data.Close() })
	hash, err := auth.HashPassword("secure-password")
	if err != nil {
		t.Fatal(err)
	}
	org := domain.Organization{ID: "org-1", Name: "Test", CreatedAt: store.NowString()}
	role := domain.Role{ID: "role-1", OrgID: org.ID, Name: "admin"}
	user := domain.User{ID: "user-1", OrgID: org.ID, Email: "admin@example.com", PasswordHash: hash, Status: "active", CreatedAt: store.NowString()}
	if err := data.CreateOrganizationWithAdmin(context.Background(), org, role, user); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{RequestBodyLimitBytes: 1 << 20, SecureCookies: false}
	server := New(cfg, data, auth.NewIssuer("test-secret-that-is-at-least-thirty-two-bytes", ""), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	return server, server.Handler()
}

func TestRefreshCookieRestoresReloadedSessionAndRotates(t *testing.T) {
	server, handler := newAuthTestServer(t)
	user, err := server.store.User(context.Background(), "user-1")
	if err != nil {
		t.Fatal(err)
	}
	loginResponse := httptest.NewRecorder()
	server.issueSession(loginResponse, httptest.NewRequest(http.MethodPost, "/api/auth/local", nil), domain.Identity{UserID: user.ID, OrgID: user.OrgID, Email: user.Email, Role: "admin"}, user.PasswordHash, nil)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login: %d %s", loginResponse.Code, loginResponse.Body.String())
	}
	cookies := loginResponse.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != refreshCookie || !cookies[0].HttpOnly || cookies[0].Path != "/api/auth" {
		t.Fatalf("bad refresh cookie: %#v", cookies)
	}
	var loginBody struct {
		AccessToken string          `json:"accessToken"`
		User        domain.Identity `json:"user"`
	}
	if err := json.Unmarshal(loginResponse.Body.Bytes(), &loginBody); err != nil {
		t.Fatal(err)
	}
	if loginBody.AccessToken == "" || loginBody.User.UserID != "user-1" {
		t.Fatalf("bad login response: %#v", loginBody)
	}

	refresh := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	refresh.AddCookie(cookies[0])
	refreshResponse := httptest.NewRecorder()
	handler.ServeHTTP(refreshResponse, refresh)
	if refreshResponse.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", refreshResponse.Code, refreshResponse.Body.String())
	}
	rotated := refreshResponse.Result().Cookies()
	if len(rotated) != 1 || rotated[0].Value == cookies[0].Value {
		t.Fatal("refresh token was not rotated")
	}

	replay := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	replay.AddCookie(cookies[0])
	replayResponse := httptest.NewRecorder()
	handler.ServeHTTP(replayResponse, replay)
	if replayResponse.Code != http.StatusNoContent {
		t.Fatalf("replayed refresh token response: %d", replayResponse.Code)
	}

	me := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	me.Header.Set("Authorization", "Bearer "+loginBody.AccessToken)
	meResponse := httptest.NewRecorder()
	handler.ServeHTTP(meResponse, me)
	if meResponse.Code != http.StatusOK {
		t.Fatalf("access token failed: %d %s", meResponse.Code, meResponse.Body.String())
	}
}

func TestRefreshWithoutSessionIsQuietNoContent(t *testing.T) {
	_, handler := newAuthTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("refresh without session: status=%d body=%q", response.Code, response.Body.String())
	}
}

// A page on another localhost port is the same site as Studio, so its
// browser sends the refresh cookie; the origin check refuses it before the
// token is used, and Studio's own requests still refresh.
func TestRefreshCookieIsRefusedFromAnotherOrigin(t *testing.T) {
	server, handler := newAuthTestServer(t)
	user, err := server.store.User(context.Background(), "user-1")
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRecorder()
	server.issueSession(login, httptest.NewRequest(http.MethodPost, "/api/auth/local", nil), domain.Identity{UserID: user.ID, OrgID: user.OrgID, Email: user.Email, Role: "admin"}, user.PasswordHash, nil)
	cookie := login.Result().Cookies()[0]
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("refresh cookie SameSite = %v, want Strict", cookie.SameSite)
	}
	post := func(path, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Host = "127.0.0.1:4321"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, origin := range []string{"http://127.0.0.1:3000", "http://localhost:4321", "https://evil.example"} {
		if w := post("/api/auth/refresh", origin, cookie); w.Code != http.StatusForbidden {
			t.Fatalf("refresh from %s: %d", origin, w.Code)
		}
		if w := post("/api/auth/logout", origin, cookie); w.Code != http.StatusForbidden {
			t.Fatalf("logout from %s: %d", origin, w.Code)
		}
	}
	// The refused requests did not use the token: Studio's own refresh works.
	w := post("/api/auth/refresh", "http://127.0.0.1:4321", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("same-origin refresh after refused ones: %d %s", w.Code, w.Body.String())
	}
	if w := post("/api/auth/refresh", "", w.Result().Cookies()[0]); w.Code != http.StatusOK {
		t.Fatalf("refresh without Origin: %d", w.Code)
	}
}
