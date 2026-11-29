package runner

import (
	"net/url"
	"regexp"
	"strings"
)

// A sandbox's proxy can serve a profile's credential instead of the
// keyring: it gives the process the URL of its route and a token, and puts
// the real credential in place of the token on the way to the service
// (nono's --credential, for one). A profile names the two variables in
// inject. When the token variable is set and not empty, api sends the
// request to the URL, the profile's path kept, with the token where the
// profile's scheme puts its credential, and never reads the keyring,
// whatever the proxy answers. Otherwise the profile reads the keyring.

// Injection names the environment variables through which a sandbox's
// proxy serves a profile's credential.
type Injection struct {
	URLEnv   string `json:"urlEnv"`
	TokenEnv string `json:"tokenEnv"`
}

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validateInjection(profileName string, profile Profile) error {
	inject := profile.Inject
	if inject == nil {
		return nil
	}
	if !envNamePattern.MatchString(inject.URLEnv) || !envNamePattern.MatchString(inject.TokenEnv) {
		return codedError(CodeProfileCatalogInvalid, "profile %s inject.urlEnv and inject.tokenEnv must be environment variable names", profileName)
	}
	if profile.Auth.Scheme == "query" {
		return codedError(CodeProfileCatalogInvalid, "profile %s cannot take an injected credential: a proxy injects headers, not the query parameter of auth.scheme query", profileName)
	}
	return nil
}

// injectedAuth is where an injected request goes and the header it
// carries.
type injectedAuth struct {
	base   *url.URL
	header string
	value  string
}

// injectedCredential is the injected credential of profile, nil when its
// token variable is unset or empty.
func (c *CLI) injectedCredential(profileName string, profile Profile, redactor *OutputRedactor) (*injectedAuth, error) {
	inject := profile.Inject
	if inject == nil {
		return nil, nil
	}
	token := c.Env[inject.TokenEnv]
	if token == "" {
		return nil, nil
	}
	redactor.Register(token)
	raw := c.Env[inject.URLEnv]
	if raw == "" {
		return nil, codedError(CodeCredentialMissing, "profile %s: %s is set but %s is not; set both for an injected credential, or unset %s to use the keyring", profileName, inject.TokenEnv, inject.URLEnv, inject.TokenEnv)
	}
	base, err := url.Parse(raw)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, codedError(CodeCredentialMissing, "profile %s: %s must be an absolute http or https URL", profileName, inject.URLEnv)
	}
	header, value := "Authorization", "Bearer "+token
	if profile.Auth.Scheme == "header" {
		header, value = profile.Auth.Header, token
	}
	redactor.Register(value)
	return &injectedAuth{base: base, header: header, value: value}, nil
}

// rebase moves target under base, as a proxy forwards its route's request
// to the service: base's scheme and host, base's path then target's.
// target's path is already clean (apicall.BuildTarget), so it cannot leave
// base's path.
func rebase(target *url.URL, base *url.URL) {
	target.Scheme = base.Scheme
	target.Host = base.Host
	target.User = nil
	target.Path = strings.TrimRight(base.Path, "/") + target.Path
	target.RawPath = ""
}
