package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// keyCatalog is a catalog of one profile that takes key from the Secret
// Manager, its value in a header of auth.
func keyCatalog(t *testing.T, profile, baseURL, key, auth string) string {
	t.Helper()
	return writeCatalog(t, fmt.Sprintf(`{"schemaVersion": 1, "profiles": {%q: {
		"service": %q, "baseURL": %q, "readOnly": false, "key": %q, "auth": %s}}}`,
		profile, profile, baseURL, key, auth))
}

// writeVault writes a Secret Manager folder with keys, and the values of
// those values names.
func writeVault(t *testing.T, keys []vaultKey, values map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keys.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, value := range values {
		if err := os.WriteFile(filepath.Join(dir, "vault", name+".key"), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runKeyCLI(t *testing.T, env map[string]string, vault string, client HTTPDoer, args ...string) cliResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if client == nil {
		client = defaultHTTPClient()
	}
	cli := &CLI{
		In: strings.NewReader(""), Out: &stdout, Err: &stderr,
		Env: env, HomeDir: t.TempDir(), VaultDir: vault,
		CredentialStore: NewMemoryCredentialStore(), HTTPClient: client,
	}
	code := cli.Run(context.Background(), args)
	return cliResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// echo answers what it got: the path, the query and the header named in
// the X-Echo header of the request.
func echo(t *testing.T, header string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "query": r.URL.RawQuery, "auth": r.Header.Get(header)})
	}
}

func bodyOf(t *testing.T, stdout string) map[string]any {
	t.Helper()
	envelope := decodeEnvelope(t, stdout)
	if envelope["ok"] != true {
		t.Fatalf("envelope = %s", stdout)
	}
	return envelope["body"].(map[string]any)
}

func TestKeyProfileInACallGoesToItsRouteWithTheToken(t *testing.T) {
	tests := []struct {
		name, auth, header, path, wantPath, wantAuth string
	}{
		{"bearer", `{"scheme": "bearer"}`, "Authorization", "/users/me", "/pipedrive/v1/users/me", "Bearer relay-token"},
		{"basic", `{"scheme": "basic"}`, "Authorization", "/users/me", "/pipedrive/v1/users/me", "Bearer relay-token"},
		{"header", `{"scheme": "header", "header": "x-api-token"}`, "X-Api-Token", "/users/me", "/pipedrive/v1/users/me", "relay-token"},
		{"path above the base", `{"scheme": "header", "header": "x-api-token"}`, "X-Api-Token", "/../api/v2/deals", "/pipedrive/api/v2/deals", "relay-token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			relay := httptest.NewServer(echo(t, tt.header))
			t.Cleanup(relay.Close)
			catalog := keyCatalog(t, "pipedrive", "https://api.pipedrive.com/v1", "pipedrive", tt.auth)
			env := map[string]string{"COCKPIT_KEY_PIPEDRIVE_URL": relay.URL + "/pipedrive", "COCKPIT_KEY_TOKEN": "relay-token"}
			// The vault is out of reach in a call: api must not need it.
			result := runKeyCLI(t, env, filepath.Join(t.TempDir(), "denied"), nil,
				"--profiles", catalog, "request", "pipedrive", "GET", tt.path, "--query", "limit=1")
			if result.code != 0 {
				t.Fatalf("exit=%d stdout=%s", result.code, result.stdout)
			}
			body := bodyOf(t, result.stdout)
			if body["path"] != tt.wantPath || body["query"] != "limit=1" {
				t.Fatalf("relay got %v, want path %s", body, tt.wantPath)
			}
			if body["auth"] != "[REDACTED]" && !strings.HasPrefix(body["auth"].(string), "Bearer [REDACTED]") {
				t.Fatalf("token not redacted in %s", result.stdout)
			}
			assertNoLeak(t, result.stdout, "relay-token")
		})
	}
}

func TestKeyProfileOutsideACallReadsTheVaultAndSendsToTheKeysUpstream(t *testing.T) {
	upstream := httptest.NewTLSServer(echo(t, "Authorization"))
	t.Cleanup(upstream.Close)
	vault := writeVault(t, []vaultKey{{Name: "atlassian-sp", Upstream: upstream.URL, Header: "Authorization", Format: "Basic {}", Class: "ordinary", SetAt: "2026-11-29T01:00:00+01:00"}},
		map[string]string{"atlassian-sp": "ZW1haWw6dG9rZW4="})
	catalog := keyCatalog(t, "stationpaye", upstream.URL, "atlassian-sp", `{"scheme": "basic"}`)

	result := runKeyCLI(t, map[string]string{}, vault, upstream.Client(),
		"--profiles", catalog, "request", "stationpaye", "GET", "/rest/api/3/myself")
	if result.code != 0 {
		t.Fatalf("exit=%d stdout=%s", result.code, result.stdout)
	}
	body := bodyOf(t, result.stdout)
	if body["path"] != "/rest/api/3/myself" || body["auth"] != "Basic [REDACTED]" {
		t.Fatalf("upstream got %v", body)
	}
	assertNoLeak(t, result.stdout, "ZW1haWw6dG9rZW4=")
}

func TestKeyValueNeverGoesToAnotherHostThanTheKeys(t *testing.T) {
	hits := 0
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	t.Cleanup(elsewhere.Close)
	vault := writeVault(t, []vaultKey{{Name: "pipedrive", Upstream: "https://api.pipedrive.com", Header: "x-api-token", Format: "{}", Class: "ordinary", SetAt: "2026-11-29T01:00:00+01:00"}},
		map[string]string{"pipedrive": "real-value"})
	catalog := keyCatalog(t, "pipedrive", elsewhere.URL, "pipedrive", `{"scheme": "header", "header": "x-api-token"}`)

	result := runKeyCLI(t, map[string]string{}, vault, elsewhere.Client(),
		"--profiles", catalog, "request", "pipedrive", "GET", "/users/me")
	assertJSONError(t, result.stdout, CodeProfileCatalogInvalid)
	if hits != 0 {
		t.Fatalf("the request reached %s", elsewhere.URL)
	}
	assertNoLeak(t, result.stdout, "real-value")
}

func TestKeyProfileRefusals(t *testing.T) {
	vault := writeVault(t, []vaultKey{
		{Name: "prod", Upstream: "https://prod.example.com", Class: "confidential", SetAt: "2026-11-29T01:00:00+01:00"},
		{Name: "empty", Upstream: "https://empty.example.com", Class: "ordinary"},
	}, map[string]string{"prod": "prod-value"})
	tests := []struct {
		name, key, baseURL string
		vault              string
	}{
		{"confidential outside a call", "prod", "https://prod.example.com", vault},
		{"no value", "empty", "https://empty.example.com", vault},
		{"no such key", "absent", "https://absent.example.com", vault},
		{"no route and no vault", "prod", "https://prod.example.com", filepath.Join(t.TempDir(), "none")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			catalog := keyCatalog(t, "p", tt.baseURL, tt.key, `{"scheme": "bearer"}`)
			result := runKeyCLI(t, map[string]string{}, tt.vault, nil, "--profiles", catalog, "request", "p", "GET", "/x")
			assertJSONError(t, result.stdout, CodeCredentialMissing)
			assertNoLeak(t, result.stdout, "prod-value")
		})
	}
}

func TestKeyProfileCatalogAndSecretCommands(t *testing.T) {
	for _, auth := range []string{
		`{"scheme": "bearer", "credential": "api-token"}`,
		`{"scheme": "query", "param": "api_token"}`,
	} {
		path := keyCatalog(t, "p", "https://x.example.com", "x-key", auth)
		if _, err := LoadCatalog(path); codeOf(err) != CodeProfileCatalogInvalid {
			t.Fatalf("auth %s: err = %v", auth, err)
		}
	}
	path := keyCatalog(t, "p", "https://x.example.com", "x-key", `{"scheme": "bearer"}`)
	result := runCLI(t, testCLIOptions{profilesPath: path, stdin: "value"}, "secret", "set", "p", "api-token", "--json")
	assertJSONError(t, result.stdout, CodeInvalidArgs)
	if !strings.Contains(result.stdout, "Secret Manager") {
		t.Fatalf("refusal does not point to the Secret Manager: %s", result.stdout)
	}
}

// The Secret Manager's read contract: a reader refuses its files when they
// are links or wider than the plugin keeps them, and sends nothing.
func TestKeyVaultFilesMustBePrivate(t *testing.T) {
	keys := []vaultKey{{Name: "svc", Upstream: "https://svc.example.com", Class: "ordinary", SetAt: "2026-11-29T01:00:00+01:00"}}
	tests := []struct {
		name  string
		spoil func(t *testing.T, dir string)
	}{
		{"keys.json readable by others", func(t *testing.T, dir string) { chmod(t, filepath.Join(dir, "keys.json"), 0o644) }},
		{"vault folder open to others", func(t *testing.T, dir string) { chmod(t, filepath.Join(dir, "vault"), 0o755) }},
		{"value readable by others", func(t *testing.T, dir string) { chmod(t, filepath.Join(dir, "vault", "svc.key"), 0o644) }},
		{"keys.json a link", func(t *testing.T, dir string) { link(t, filepath.Join(dir, "keys.json")) }},
		{"value a link", func(t *testing.T, dir string) { link(t, filepath.Join(dir, "vault", "svc.key")) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vault := writeVault(t, keys, map[string]string{"svc": "svc-value"})
			tt.spoil(t, vault)
			sent := false
			client := doerFunc(func(*http.Request) (*http.Response, error) { sent = true; return nil, errors.New("must not send") })
			catalog := keyCatalog(t, "p", "https://svc.example.com", "svc", `{"scheme": "bearer"}`)
			result := runKeyCLI(t, map[string]string{}, vault, client, "--profiles", catalog, "request", "p", "GET", "/x")
			assertJSONError(t, result.stdout, CodeCredentialMissing)
			assertNoLeak(t, result.stdout+result.stderr, "svc-value")
			if sent {
				t.Fatal("a request was sent with an untrusted vault")
			}
		})
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// link replaces path by a link to a copy of it kept 0600 elsewhere.
func link(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), filepath.Base(path))
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// Without API_VAULT, the Secret Manager's folder is the one the plugin runs
// in, under Cockpit's engine data folder, not its program's.
func TestTheVaultIsThePluginsDataFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got, want := ResolveVaultDir(map[string]string{}), filepath.Join(home, "cockpit-data", "plugins", "secret-manager"); got != want {
		t.Errorf("the vault without API_VAULT: %s, want %s", got, want)
	}
	if got := ResolveVaultDir(map[string]string{"API_VAULT": "/elsewhere"}); got != "/elsewhere" {
		t.Errorf("the vault with API_VAULT: %s, want /elsewhere", got)
	}
}
