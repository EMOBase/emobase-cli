package keycloak

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms/ibb/clients":
			if r.URL.Query().Get("clientId") != "ibb-client" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`[{"id":"client-uuid","clientId":"ibb-client"}]`))
		case "/admin/realms/ibb/clients/client-uuid/client-secret":
			_, _ = w.Write([]byte(`{"type":"secret","value":"the-secret"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	got, err := New(srv.URL, "admin", "pass").ClientSecret(t.Context(), "ibb", "ibb-client")
	if err != nil {
		t.Fatal(err)
	}
	if got != "the-secret" {
		t.Fatalf("secret = %q", got)
	}
}

func TestResetUserPassword(t *testing.T) {
	var reset map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms/ibb/users":
			_, _ = w.Write([]byte(`[{"id":"user-uuid","username":"coco"}]`))
		case "/admin/realms/ibb/users/user-uuid":
			_, _ = w.Write([]byte(`{"id":"user-uuid","username":"coco"}`))
		case "/admin/realms/ibb/users/user-uuid/reset-password":
			if err := json.NewDecoder(r.Body).Decode(&reset); err != nil {
				t.Fatal(err)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	if err := New(srv.URL, "admin", "pass").ResetUserPassword(t.Context(), "ibb", "coco", "new-pass"); err != nil {
		t.Fatal(err)
	}
	if reset["type"] != "password" || reset["value"] != "new-pass" || reset["temporary"] != false {
		t.Fatalf("reset body = %#v", reset)
	}
}

func TestLists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms":
			_, _ = w.Write([]byte(`[{"realm":"master"},{"realm":"ibb"}]`))
		case "/admin/realms/ibb/clients":
			_, _ = w.Write([]byte(`[{"id":"b","clientId":"z-client"},{"id":"a","clientId":"a-client"}]`))
		case "/admin/realms/ibb/users":
			_, _ = w.Write([]byte(`[{"id":"u2","username":"zeta"},{"id":"u1","username":"coco"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	kc := New(srv.URL, "admin", "pass")
	realms, err := kc.Realms(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(realms, ",") != "ibb,master" {
		t.Fatalf("realms = %v", realms)
	}
	clients, err := kc.Clients(t.Context(), "ibb")
	if err != nil {
		t.Fatal(err)
	}
	if len(clients) != 2 || clients[0].ClientID != "a-client" {
		t.Fatalf("clients = %#v", clients)
	}
	users, err := kc.Users(t.Context(), "ibb")
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].Username != "coco" {
		t.Fatalf("users = %#v", users)
	}
}

func TestRealmExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms/ibb":
			_, _ = w.Write([]byte(`{"realm":"ibb"}`))
		case "/admin/realms/missing":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	kc := New(srv.URL, "admin", "pass")
	exists, err := kc.RealmExists(t.Context(), "ibb")
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("ibb should exist")
	}
	exists, err = kc.RealmExists(t.Context(), "missing")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("missing should not exist")
	}
}

func TestMatchesOrigin(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		origin   string
		want     bool
	}{
		{"exact", []string{"http://localhost:9090"}, "http://localhost:9090", true},
		{"exact with slash", []string{"http://localhost:9090/"}, "http://localhost:9090", true},
		{"trailing slash on origin", []string{"http://localhost:9090"}, "http://localhost:9090/", true},
		{"wildcard covers subpath", []string{"http://localhost:9090/*"}, "http://localhost:9090", true},
		{"wildcard covers child", []string{"http://localhost:9090/*"}, "http://localhost:9090/app", true},
		{"wildcard does not cover lookalike", []string{"http://localhost:9090/*"}, "http://localhost:9090-other", false},
		{"global wildcard", []string{"*"}, "https://anything.example.org", true},
		{"different port", []string{"http://localhost:9091"}, "http://localhost:9090", false},
		{"different scheme", []string{"https://portal.example.org"}, "http://portal.example.org", false},
		{"empty patterns", nil, "http://localhost:9090", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MatchesOrigin(tt.patterns, tt.origin); got != tt.want {
				t.Fatalf("MatchesOrigin(%v, %q) = %v, want %v", tt.patterns, tt.origin, got, tt.want)
			}
		})
	}
}
