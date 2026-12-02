// Package keycloak is a minimal Keycloak admin API client: it checks that a
// realm is reachable, looks up a client and manages redirect URIs.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Client talks to a Keycloak server's public and admin endpoints.
type Client struct {
	Base     string
	User     string
	Password string
	HTTP     *http.Client
}

// New builds a client. base is KEYCLOAK_PUBLIC_URL, e.g.
// http://localhost:8181/keycloak.
func New(base, user, password string) *Client {
	return &Client{
		Base:     strings.TrimRight(base, "/"),
		User:     user,
		Password: password,
		HTTP:     &http.Client{Timeout: 15 * time.Second},
	}
}

// RealmReachable checks the public OIDC discovery document, which needs no
// admin credentials.
func (c *Client) RealmReachable(ctx context.Context, realm string) (bool, error) {
	u := fmt.Sprintf("%s/realms/%s/.well-known/openid-configuration", c.Base, url.PathEscape(realm))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return false, fmt.Errorf("GET %s: %s", u, resp.Status)
}

func (c *Client) token(ctx context.Context) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "password")
	form.Set("client_id", "admin-cli")
	form.Set("username", c.User)
	form.Set("password", c.Password)
	u := c.Base + "/realms/master/protocol/openid-connect/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("admin token: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("admin token: empty access_token")
	}
	return out.AccessToken, nil
}

func (c *Client) adminDo(ctx context.Context, method, path string, body any, out any) (int, error) {
	token, err := c.token(ctx)
	if err != nil {
		return 0, err
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, err
		}
	}
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	return resp.StatusCode, nil
}

// ClientSecret returns the current secret of a confidential client.
func (c *Client) ClientSecret(ctx context.Context, realm, clientID string) (string, error) {
	rep, err := c.ClientByID(ctx, realm, clientID)
	if err != nil {
		return "", err
	}
	if rep == nil {
		return "", fmt.Errorf("client %q not found in realm %q", clientID, realm)
	}
	var out struct {
		Value string `json:"value"`
	}
	path := fmt.Sprintf("/admin/realms/%s/clients/%s/client-secret",
		url.PathEscape(realm), url.PathEscape(rep.ID))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &out); err != nil {
		return "", err
	}
	if out.Value == "" {
		return "", fmt.Errorf("Keycloak returned an empty client secret for %q", clientID)
	}
	return out.Value, nil
}

// ResetUserPassword sets a permanent password for an existing user.
func (c *Client) ResetUserPassword(ctx context.Context, realm, username, password string) error {
	user, err := c.UserByUsername(ctx, realm, username)
	if err != nil {
		return err
	}
	if user == nil {
		return fmt.Errorf("user %q not found in realm %q", username, realm)
	}
	body := map[string]any{
		"type":      "password",
		"value":     password,
		"temporary": false,
	}
	path := fmt.Sprintf("/admin/realms/%s/users/%s/reset-password",
		url.PathEscape(realm), url.PathEscape(user.ID))
	_, err = c.adminDo(ctx, http.MethodPut, path, body, nil)
	return err
}

// Realms lists the realm names visible to the admin account.
func (c *Client) Realms(ctx context.Context) ([]string, error) {
	var reps []struct {
		Realm string `json:"realm"`
	}
	if _, err := c.adminDo(ctx, http.MethodGet, "/admin/realms", nil, &reps); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(reps))
	for _, rep := range reps {
		if strings.TrimSpace(rep.Realm) != "" {
			names = append(names, rep.Realm)
		}
	}
	sort.Strings(names)
	return names, nil
}

// ClientSummary is the client list entry used by interactive selection.
type ClientSummary struct {
	ID       string `json:"id"`
	ClientID string `json:"clientId"`
}

// Clients lists a realm's clients.
func (c *Client) Clients(ctx context.Context, realm string) ([]ClientSummary, error) {
	var reps []ClientSummary
	path := fmt.Sprintf("/admin/realms/%s/clients?briefRepresentation=true&max=1000",
		url.PathEscape(realm))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &reps); err != nil {
		return nil, err
	}
	sort.Slice(reps, func(i, j int) bool { return reps[i].ClientID < reps[j].ClientID })
	return reps, nil
}

// UserSummary is the user list entry used by interactive selection.
type UserSummary struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// Users lists a realm's users.
func (c *Client) Users(ctx context.Context, realm string) ([]UserSummary, error) {
	var reps []UserSummary
	path := fmt.Sprintf("/admin/realms/%s/users?briefRepresentation=true&max=1000",
		url.PathEscape(realm))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &reps); err != nil {
		return nil, err
	}
	sort.Slice(reps, func(i, j int) bool { return reps[i].Username < reps[j].Username })
	return reps, nil
}

// RealmExists reports whether a realm exists.
func (c *Client) RealmExists(ctx context.Context, realm string) (bool, error) {
	path := fmt.Sprintf("/admin/realms/%s", url.PathEscape(realm))
	status, err := c.adminDo(ctx, http.MethodGet, path, nil, nil)
	if status == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ClientRep is the Keycloak client representation we care about.
type ClientRep struct {
	ID           string   `json:"id"`
	ClientID     string   `json:"clientId"`
	RedirectURIs []string `json:"redirectUris"`
}

// ClientByID finds a client by its clientId.
func (c *Client) ClientByID(ctx context.Context, realm, clientID string) (*ClientRep, error) {
	var reps []ClientRep
	path := fmt.Sprintf("/admin/realms/%s/clients?clientId=%s", url.PathEscape(realm), url.QueryEscape(clientID))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &reps); err != nil {
		return nil, err
	}
	if len(reps) == 0 {
		return nil, nil
	}
	return &reps[0], nil
}

// AddRedirectURI appends origin to the client's redirect URIs when no existing
// pattern already matches it. It is idempotent.
func (c *Client) AddRedirectURI(ctx context.Context, realm, clientID, origin string) (bool, error) {
	rep, err := c.ClientByID(ctx, realm, clientID)
	if err != nil {
		return false, err
	}
	if rep == nil {
		return false, fmt.Errorf("client %q not found in realm %q", clientID, realm)
	}
	if MatchesOrigin(rep.RedirectURIs, origin) {
		return false, nil
	}
	// Fetch the full representation, then update, so no fields are dropped.
	var full map[string]any
	path := fmt.Sprintf("/admin/realms/%s/clients/%s", url.PathEscape(realm), url.PathEscape(rep.ID))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &full); err != nil {
		return false, err
	}
	uris, _ := full["redirectUris"].([]any)
	full["redirectUris"] = append(uris, origin)
	if _, err := c.adminDo(ctx, http.MethodPut, path, full, nil); err != nil {
		return false, err
	}
	return true, nil
}

// MatchesOrigin reports whether any Keycloak redirect pattern covers origin.
// Keycloak supports an exact value, a trailing /* wildcard and a global *.
func MatchesOrigin(patterns []string, origin string) bool {
	origin = strings.TrimRight(origin, "/")
	for _, p := range patterns {
		p = strings.TrimRight(strings.TrimSpace(p), "/")
		switch {
		case p == "*" || p == origin:
			return true
		case strings.HasSuffix(p, "/*"):
			prefix := strings.TrimSuffix(p, "/*")
			if origin == prefix || strings.HasPrefix(origin, prefix+"/") {
				return true
			}
		case p == origin+"/*":
			return true
		}
	}
	return false
}

// UserRep is the subset of the Keycloak user representation we use.
type UserRep struct {
	ID              string   `json:"id"`
	Username        string   `json:"username"`
	RequiredActions []string `json:"requiredActions"`
}

// UserByUsername finds a user by exact username and returns nil when it does
// not exist. The detail request is separate because the search endpoint does
// not always include requiredActions, which is how Keycloak marks a seed
// password that has not been changed yet.
func (c *Client) UserByUsername(ctx context.Context, realm, username string) (*UserRep, error) {
	var reps []UserRep
	listPath := fmt.Sprintf("/admin/realms/%s/users?username=%s&exact=true",
		url.PathEscape(realm), url.QueryEscape(username))
	if _, err := c.adminDo(ctx, http.MethodGet, listPath, nil, &reps); err != nil {
		return nil, err
	}
	if len(reps) == 0 {
		return nil, nil
	}
	var full UserRep
	path := fmt.Sprintf("/admin/realms/%s/users/%s", url.PathEscape(realm), url.PathEscape(reps[0].ID))
	if _, err := c.adminDo(ctx, http.MethodGet, path, nil, &full); err != nil {
		return nil, err
	}
	return &full, nil
}

// VerifyAdmin checks that the configured admin credentials can obtain a token,
// which is the only way to confirm the stored admin password still works.
func (c *Client) VerifyAdmin(ctx context.Context) error {
	_, err := c.token(ctx)
	return err
}
