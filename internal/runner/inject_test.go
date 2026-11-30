package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// injectCatalog is a catalog of one profile that names the variables of an
// injected credential, its keyring auth kept as the fallback.
func injectCatalog(t *testing.T, baseURL, auth string) string {
	t.Helper()
	return writeCatalog(t, fmt.Sprintf(`{"schemaVersion": 1, "profiles": {"crm": {
		"service": "crm", "baseURL": %q, "readOnly": false, "auth": %s,
		"inject": {"urlEnv": "CRM_BASE_URL", "tokenEnv": "CRM_TOKEN"}}}}`, baseURL, auth))
}

// refusingStore fails the test when the keyring is read.
type refusingStore struct{ t *testing.T }

func (s refusingStore) Get(key string) (string, error) {
	s.t.Errorf("the keyring was read for %s", key)
	return "", codedError(CodeCredentialMissing, "credential %s is missing", key)
}
func (s refusingStore) Set(string, string) error { return nil }
func (s refusingStore) Delete(string) error      { return nil }

func runInjectCLI(t *testing.T, env map[string]string, store CredentialStore, args ...string) cliResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cli := &CLI{
		In: strings.NewReader(""), Out: &stdout, Err: &stderr,
		Env: env, HomeDir: t.TempDir(),
		CredentialStore: store, HTTPClient: defaultHTTPClient(),
	}
	code := cli.Run(context.Background(), args)
	return cliResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// echoServer answers the path, the query and the header named header of
// the request it got, with status.
func echoServer(t *testing.T, header string, status int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(echoHandler(header, status))
	t.Cleanup(server.Close)
	return server
}

func echoHandler(header string, status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "query": r.URL.RawQuery, "auth": r.Header.Get(header)})
	})
}

func TestInjectedCredentialGoesToTheInjectedURL(t *testing.T) {
	tests := []struct {
		name, auth, header, path, wantPath, wantAuth string
	}{
		{"bearer", `{"scheme": "bearer", "credential": "api-token"}`, "Authorization", "/users/me", "/crm/v1/users/me", "Bearer [REDACTED]"},
		{"basic", `{"scheme": "basic", "usernameCredential": "id", "passwordCredential": "key"}`, "Authorization", "/users/me", "/crm/v1/users/me", "Bearer [REDACTED]"},
		{"header", `{"scheme": "header", "header": "x-api-token", "credential": "api-token"}`, "X-Api-Token", "/users/me", "/crm/v1/users/me", "[REDACTED]"},
		{"path above the base", `{"scheme": "header", "header": "x-api-token", "credential": "api-token"}`, "X-Api-Token", "/../api/v2/deals", "/crm/api/v2/deals", "[REDACTED]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy := echoServer(t, tt.header, http.StatusOK)
			catalog := injectCatalog(t, "https://crm.example.com/v1", tt.auth)
			env := map[string]string{"CRM_BASE_URL": proxy.URL + "/crm", "CRM_TOKEN": "session-token"}

			result := runInjectCLI(t, env, refusingStore{t},
				"--profiles", catalog, "request", "crm", "GET", tt.path, "--query", "limit=1")
			if result.code != 0 {
				t.Fatalf("exit=%d stdout=%s", result.code, result.stdout)
			}
			body := bodyOf(t, result.stdout)
			if body["path"] != tt.wantPath || body["query"] != "limit=1" || body["auth"] != tt.wantAuth {
				t.Fatalf("proxy got %v, want path %s and auth %s", body, tt.wantPath, tt.wantAuth)
			}
			assertNoLeak(t, result.stdout, "session-token")
		})
	}
}

func TestInjectedTokenWithoutURLStopsWithoutTheKeyring(t *testing.T) {
	catalog := injectCatalog(t, "https://crm.example.com/v1", `{"scheme": "bearer", "credential": "api-token"}`)
	result := runInjectCLI(t, map[string]string{"CRM_TOKEN": "session-token"}, refusingStore{t},
		"--profiles", catalog, "request", "crm", "GET", "/users/me")
	assertJSONError(t, result.stdout, CodeCredentialMissing)
	if !strings.Contains(result.stdout, "CRM_BASE_URL") || !strings.Contains(result.stdout, "CRM_TOKEN") {
		t.Fatalf("the error does not name both variables: %s", result.stdout)
	}
	assertNoLeak(t, result.stdout, "session-token")
}

// A refusal of the proxy is the answer: api never retries with the
// keyring's credential.
func TestInjectedRefusalIsNotRetriedWithTheKeyring(t *testing.T) {
	proxy := echoServer(t, "Authorization", http.StatusForbidden)
	catalog := injectCatalog(t, "https://crm.example.com/v1", `{"scheme": "bearer", "credential": "api-token"}`)
	env := map[string]string{"CRM_BASE_URL": proxy.URL, "CRM_TOKEN": "session-token"}

	result := runInjectCLI(t, env, refusingStore{t}, "--profiles", catalog, "request", "crm", "GET", "/users/me")
	envelope := decodeEnvelope(t, result.stdout)
	if result.code != 1 || envelope["status"] != float64(http.StatusForbidden) {
		t.Fatalf("exit=%d stdout=%s", result.code, result.stdout)
	}
	injected, _ := envelope["injected"].(map[string]any)
	if injected["urlEnv"] != "CRM_BASE_URL" || injected["tokenEnv"] != "CRM_TOKEN" {
		t.Fatalf("the envelope does not say the credential was injected: %s", result.stdout)
	}
}

func TestWithoutTheTokenTheProfileReadsTheKeyring(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"no token":    {"CRM_BASE_URL": "http://127.0.0.1:1/unused"},
		"empty token": {"CRM_BASE_URL": "http://127.0.0.1:1/unused", "CRM_TOKEN": ""},
	} {
		t.Run(name, func(t *testing.T) {
			service := echoServer(t, "Authorization", http.StatusOK)
			catalog := injectCatalog(t, service.URL+"/v1", `{"scheme": "bearer", "credential": "api-token"}`)
			store := NewMemoryCredentialStore()
			if err := store.Set("crm/api-token", "keyring-value"); err != nil {
				t.Fatal(err)
			}
			result := runInjectCLI(t, env, store, "--profiles", catalog, "request", "crm", "GET", "/users/me")
			if result.code != 0 {
				t.Fatalf("exit=%d stdout=%s", result.code, result.stdout)
			}
			body := bodyOf(t, result.stdout)
			if body["path"] != "/v1/users/me" || body["auth"] != "Bearer [REDACTED]" {
				t.Fatalf("service got %v", body)
			}
			if _, injected := decodeEnvelope(t, result.stdout)["injected"]; injected {
				t.Fatalf("the envelope says injected without the token: %s", result.stdout)
			}
			assertNoLeak(t, result.stdout, "keyring-value")
		})
	}
}

func TestCatalogRefusesInjectionItCannotServe(t *testing.T) {
	for name, profile := range map[string]string{
		"query scheme": `"auth": {"scheme": "query", "param": "api_token", "credential": "api-token"},
			"inject": {"urlEnv": "CRM_BASE_URL", "tokenEnv": "CRM_TOKEN"}`,
		"no token variable": `"auth": {"scheme": "bearer", "credential": "api-token"},
			"inject": {"urlEnv": "CRM_BASE_URL"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeCatalog(t, `{"schemaVersion": 1, "profiles": {"crm": {
				"service": "crm", "baseURL": "https://crm.example.com/v1", `+profile+`}}}`)
			if _, err := LoadCatalog(path); codeOf(err) != CodeProfileCatalogInvalid {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestProfileUpdateKeepsTheInjection(t *testing.T) {
	catalogPath := injectCatalog(t, "https://crm.example.com/v1", `{"scheme": "bearer", "credential": "api-token"}`)
	stdin := strings.Repeat("\n", 5)
	result := runCLI(t, testCLIOptions{profilesPath: catalogPath, stdin: stdin}, "profile", "update", "crm", "--json")
	if result.code != 0 {
		t.Fatalf("exit=%d stdout=%s stderr=%s", result.code, result.stdout, result.stderr)
	}
	catalog, err := LoadCatalog(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	if inject := catalog.Profiles["crm"].Inject; inject == nil || inject.URLEnv != "CRM_BASE_URL" || inject.TokenEnv != "CRM_TOKEN" {
		t.Fatalf("injection after update = %+v", inject)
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

// unixEchoServer is echoServer on a Unix socket, whose path it gives.
func unixEchoServer(t *testing.T, header string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "api") // short: a socket's path fits in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "keys.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(echoHandler(header, http.StatusOK))
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return socket
}

// With its socket variable set, a profile's request goes on that socket,
// whatever the URL's host, with no credential, the token's variable even
// set: the socket's server adds it. Without it, the token serves.
func TestTheInjectedSocketCarriesTheRequestWithoutACredential(t *testing.T) {
	for _, inject := range []string{
		`{"urlEnv": "CRM_BASE_URL", "socketEnv": "CRM_KEYS"}`,
		`{"urlEnv": "CRM_BASE_URL", "tokenEnv": "CRM_TOKEN", "socketEnv": "CRM_KEYS"}`,
	} {
		socket := unixEchoServer(t, "X-Api-Token")
		catalog := writeCatalog(t, `{"schemaVersion": 1, "profiles": {"crm": {
			"service": "crm", "baseURL": "https://crm.example.com/v1", "readOnly": false,
			"auth": {"scheme": "header", "header": "x-api-token", "credential": "api-token"},
			"inject": `+inject+`}}}`)
		env := map[string]string{"CRM_BASE_URL": "http://127.0.0.1:1/crm", "CRM_KEYS": socket, "CRM_TOKEN": "session-token"}

		result := runInjectCLI(t, env, refusingStore{t}, "--profiles", catalog, "request", "crm", "GET", "/users/me")
		if result.code != 0 {
			t.Fatalf("%s: exit=%d stdout=%s", inject, result.code, result.stdout)
		}
		if body := bodyOf(t, result.stdout); body["path"] != "/crm/v1/users/me" || body["auth"] != "" {
			t.Fatalf("%s: the socket got %v, want the path under the URL's and no credential", inject, body)
		}
	}

	proxy := echoServer(t, "Authorization", http.StatusOK)
	catalog := writeCatalog(t, `{"schemaVersion": 1, "profiles": {"crm": {
		"service": "crm", "baseURL": "https://crm.example.com/v1", "readOnly": false,
		"auth": {"scheme": "bearer", "credential": "api-token"},
		"inject": {"urlEnv": "CRM_BASE_URL", "tokenEnv": "CRM_TOKEN", "socketEnv": "CRM_KEYS"}}}}`)
	env := map[string]string{"CRM_BASE_URL": proxy.URL, "CRM_KEYS": "", "CRM_TOKEN": "session-token"}
	result := runInjectCLI(t, env, refusingStore{t}, "--profiles", catalog, "request", "crm", "GET", "/users/me")
	if body := bodyOf(t, result.stdout); result.code != 0 || body["auth"] != "Bearer [REDACTED]" {
		t.Fatalf("without the socket: exit=%d stdout=%s, want the token", result.code, result.stdout)
	}
}
