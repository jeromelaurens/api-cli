package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A profile with a key takes its value from Cockpit's Secret Manager, never
// from the keyring. In a Cockpit call whose bot has the key, the call's
// relay serves it: COCKPIT_KEY_<NAME>_URL is the key's route and
// COCKPIT_KEY_TOKEN the token the relay swaps for the value, so api sends
// the request to the route with the token in the key's header and never
// holds the value. Elsewhere (the person's Terminal, a plugin), api reads
// the Secret Manager's folder: keys.json says where the value goes and in
// which header, vault/<name>.key holds it. Either way the value reaches the
// key's upstream alone: the profile's baseURL only gives the request's path
// prefix, its host has to be the key's.

const (
	envVault      = "API_VAULT"
	envKeyToken   = "COCKPIT_KEY_TOKEN"
	authorization = "Authorization"
)

var keyNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,38}[a-z0-9]$`)

// vaultKey is a key as the Secret Manager's keys.json describes it.
type vaultKey struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream"`
	Header   string `json:"header"`
	Format   string `json:"format"`
	Class    string `json:"class"`
	SetAt    string `json:"set_at"`
}

// keyAuth is where a key profile's request goes and the header it carries:
// base replaces the scheme and host of the profile's target and prefixes
// its path, as the relay prefixes it with the key's upstream.
type keyAuth struct {
	base   *url.URL
	header string
	value  string
}

// ResolveVaultDir is the Secret Manager's folder: API_VAULT, else the one
// the plugin runs in, plugins/secret-manager of Cockpit's engine data folder
// (~/cockpit-data); not the folder of its program, under the user config
// dir.
func ResolveVaultDir(env map[string]string) string {
	if value := env[envVault]; value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "cockpit-data", "plugins", "secret-manager")
}

// keyURLEnv is the variable that gives a call the route of the key name.
func keyURLEnv(name string) string {
	return "COCKPIT_KEY_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_URL"
}

// keyHeaderOf is the header a key profile's value goes in.
func keyHeaderOf(auth AuthConfig) string {
	if auth.Scheme == "header" {
		return auth.Header
	}
	return authorization
}

func validateKeyAuth(profileName string, profile Profile) error {
	if !keyNamePattern.MatchString(profile.Key) {
		return codedError(CodeProfileCatalogInvalid, "profile %s key %q must match [a-z][a-z0-9-]{0,38}[a-z0-9]", profileName, profile.Key)
	}
	auth := profile.Auth
	if auth.Credential != "" || auth.UsernameCredential != "" || auth.PasswordCredential != "" || auth.Param != "" {
		return codedError(CodeProfileCatalogInvalid, "profile %s takes its value from key %s and names no credential nor parameter", profileName, profile.Key)
	}
	switch auth.Scheme {
	case "bearer", "basic":
		return nil
	case "header":
		if !validHeaderName(auth.Header) {
			return codedError(CodeProfileCatalogInvalid, "profile %s auth.header is invalid", profileName)
		}
		return nil
	default:
		return codedError(CodeProfileCatalogInvalid, "profile %s key goes in a header: auth.scheme must be bearer, basic or header, not %q", profileName, auth.Scheme)
	}
}

// resolveKey is how the request of a key profile reaches its service: the
// call's route when the call was given the key, else the vault.
func (c *CLI) resolveKey(profileName string, profile Profile, redactor *OutputRedactor) (keyAuth, error) {
	name := profile.Key
	header := keyHeaderOf(profile.Auth)
	if route := c.Env[keyURLEnv(name)]; route != "" {
		token := c.Env[envKeyToken]
		if token == "" {
			return keyAuth{}, codedError(CodeCredentialMissing, "%s is set but %s is missing", keyURLEnv(name), envKeyToken)
		}
		base, err := url.Parse(route)
		if err != nil || base.Scheme == "" || base.Host == "" {
			return keyAuth{}, codedError(CodeCredentialMissing, "%s is not an absolute URL", keyURLEnv(name))
		}
		redactor.Register(token)
		value := token
		if header == authorization {
			// The relay takes the token alone or after "Bearer ", and puts
			// the key's own format in its place.
			value = "Bearer " + token
		}
		return keyAuth{base: base, header: header, value: value}, nil
	}

	key, err := c.readVaultKey(name)
	if err != nil {
		return keyAuth{}, err
	}
	if key.Class == "confidential" {
		return keyAuth{}, codedError(CodeCredentialMissing, "key %s is confidential: it opens only to a Cockpit call, during the person's agreement", name)
	}
	upstream, err := url.Parse(key.Upstream)
	if err != nil || upstream.Scheme != "https" || upstream.Host == "" {
		return keyAuth{}, codedError(CodeCredentialMissing, "key %s has no https upstream in the Secret Manager", name)
	}
	profileURL, _ := url.Parse(profile.BaseURL)
	if !strings.EqualFold(profileURL.Host, upstream.Host) {
		return keyAuth{}, codedError(CodeProfileCatalogInvalid, "profile %s calls %s but key %s goes to %s", profileName, profileURL.Host, name, upstream.Host)
	}
	keyHeader := key.Header
	if keyHeader == "" {
		keyHeader = authorization
	}
	if !strings.EqualFold(keyHeader, header) {
		return keyAuth{}, codedError(CodeProfileCatalogInvalid, "profile %s sends its key in %s but key %s goes in %s", profileName, header, name, keyHeader)
	}
	if err := private(filepath.Join(c.VaultDir, "vault"), 0o700, true); err != nil {
		return keyAuth{}, codedError(CodeCredentialMissing, "the Secret Manager's vault cannot be trusted: %v", err)
	}
	data, err := readPrivate(filepath.Join(c.VaultDir, "vault", name+".key"))
	var untrusted *untrustedFile
	if errors.As(err, &untrusted) {
		return keyAuth{}, codedError(CodeCredentialMissing, "the value of key %s cannot be trusted: %v", name, err)
	}
	if err != nil || key.SetAt == "" {
		return keyAuth{}, codedError(CodeCredentialMissing, "key %s has no value in the Secret Manager: set it in Cockpit, Settings › Secret Manager", name)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return keyAuth{}, codedError(CodeCredentialMissing, "key %s has no value in the Secret Manager: set it in Cockpit, Settings › Secret Manager", name)
	}
	format := key.Format
	if format == "" {
		format = "Bearer {}"
	}
	formatted := strings.Replace(format, "{}", value, 1)
	redactor.Register(value)
	redactor.Register(formatted)
	return keyAuth{base: upstream, header: header, value: formatted}, nil
}

// readVaultKey is the key name of the Secret Manager's keys.json.
func (c *CLI) readVaultKey(name string) (vaultKey, error) {
	path := filepath.Join(c.VaultDir, "keys.json")
	data, err := readPrivate(path)
	if err != nil {
		var untrusted *untrustedFile
		if errors.As(err, &untrusted) {
			return vaultKey{}, codedError(CodeCredentialMissing, "the Secret Manager's keys.json cannot be trusted: %v", err)
		}
		if errors.Is(err, os.ErrNotExist) {
			return vaultKey{}, codedError(CodeCredentialMissing, "key %s is not given to this call (no %s) and Cockpit's Secret Manager has no keys at %s", name, keyURLEnv(name), c.VaultDir)
		}
		return vaultKey{}, codedError(CodeCredentialMissing, "key %s is not given to this call (no %s), and the Secret Manager cannot be read here: in Cockpit, give the key to the bot (Access › Services)", name, keyURLEnv(name))
	}
	var file struct {
		Keys []vaultKey `json:"keys"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return vaultKey{}, wrapError(CodeCredentialMissing, err, "the Secret Manager's keys.json is not valid JSON")
	}
	for _, key := range file.Keys {
		if key.Name == name {
			return key, nil
		}
	}
	return vaultKey{}, codedError(CodeCredentialMissing, "Cockpit's Secret Manager has no key %s", name)
}

// untrustedFile is a file of the Secret Manager's folder a reader refuses,
// as its read contract says: a link, or modes wider than its own.
type untrustedFile struct{ path, why string }

func (e *untrustedFile) Error() string { return e.path + " " + e.why }

// private checks path as the Secret Manager keeps it: not a link, a folder
// or a regular file as dir says, and exactly mode.
func private(path string, mode os.FileMode, dir bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return &untrustedFile{path, "is a link"}
	case dir && !info.IsDir(), !dir && !info.Mode().IsRegular():
		return &untrustedFile{path, "is not what the Secret Manager keeps there"}
	case info.Mode().Perm() != mode:
		return &untrustedFile{path, fmt.Sprintf("has mode %04o, not %04o", info.Mode().Perm(), mode)}
	}
	return nil
}

// readPrivate reads a file of the Secret Manager's folder kept 0600.
func readPrivate(path string) ([]byte, error) {
	if err := private(path, 0o600, false); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// rebase moves target under base, as the relay forwards a route's request
// to the key's upstream: base's scheme and host, base's path then target's.
func rebase(target *url.URL, base *url.URL) {
	target.Scheme = base.Scheme
	target.Host = base.Host
	target.User = nil
	target.Path = strings.TrimRight(base.Path, "/") + target.Path
	target.RawPath = ""
}
