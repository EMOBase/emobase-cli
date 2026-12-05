package keycloak

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestCreateUser(t *testing.T) {
	var method, path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms/ibb/users":
			method, path = r.Method, r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	if err := New(srv.URL, "admin", "pass").CreateUser(t.Context(), "ibb", "jdoe", "jdoe@example.org", "s3cret", true); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/admin/realms/ibb/users" {
		t.Fatalf("request = %s %s", method, path)
	}
	if body["username"] != "jdoe" || body["email"] != "jdoe@example.org" ||
		body["enabled"] != true || body["emailVerified"] != true {
		t.Fatalf("body = %#v", body)
	}
	credentials, ok := body["credentials"].([]any)
	if !ok || len(credentials) != 1 {
		t.Fatalf("credentials = %#v", body["credentials"])
	}
	credential, ok := credentials[0].(map[string]any)
	if !ok || credential["type"] != "password" || credential["value"] != "s3cret" || credential["temporary"] != true {
		t.Fatalf("credential = %#v", credentials[0])
	}
}

func TestCreateUserWithoutEmail(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realms/master/protocol/openid-connect/token":
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":300}`))
		case "/admin/realms/ibb/users":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	if err := New(srv.URL, "admin", "pass").CreateUser(t.Context(), "ibb", "jdoe", "", "s3cret", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["email"]; ok {
		t.Fatalf("email must be omitted: %#v", body)
	}
	if _, ok := body["emailVerified"]; ok {
		t.Fatalf("emailVerified must be omitted without an email: %#v", body)
	}
	credentials := body["credentials"].([]any)
	credential := credentials[0].(map[string]any)
	if credential["temporary"] != false {
		t.Fatalf("credential = %#v", credential)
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

	if err := New(srv.URL, "admin", "pass").ResetUserPassword(t.Context(), "ibb", "coco", "new-pass", true); err != nil {
		t.Fatal(err)
	}
	if reset["type"] != "password" || reset["value"] != "new-pass" || reset["temporary"] != true {
		t.Fatalf("reset body = %#v", reset)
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
