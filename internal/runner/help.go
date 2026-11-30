package runner

func HelpText(topic string) string {
	switch topic {
	case "request":
		return requestHelp
	case "profile":
		return profileHelp
	case "secret":
		return secretHelp
	default:
		return globalHelp
	}
}

const globalHelp = `Usage:
  api [--profiles <path>] <command> [args]
  api help [command]

Commands:
  api request <profile> <METHOD> <path> [--query "..."] [--body file|-] [--header "Name=Value"]
  api profile path [--json]
  api profile list [--json]
  api profile show <profile> [--json]
  api profile create <profile> [--service name] [--base-url url] [--auth scheme] [auth flags] [--default-header Name=Value] [--read-only] [--json]
  api profile update <profile> [--default-header Name=Value] [--json]
  api secret set <profile> <credential> [--json]
  api secret list [<profile>] [--check] [--json]
  api secret delete <profile> <credential> [--json]

Profile catalog:
  Default path: ~/.api/profiles.json
  Override priority: --profiles, API_PROFILES, default path

Response envelope:
  api request always writes JSON to stdout with ok, status, contentType, headers, body/bodyText/bodyBase64, or error.code.

Forbidden headers:
  Authorization, Cookie, Set-Cookie, User-Agent, and any auth header managed by the selected profile.

Auth schemes:
  bearer, header, query, basic.

Injected credentials:
  A profile with "inject": {"urlEnv": "...", "socketEnv": "...", "tokenEnv": "..."} takes its credential
  from a sandbox's proxy: when socketEnv is set, the request goes to urlEnv on that Unix socket, with no
  credential; else, when tokenEnv is set, to urlEnv with the token in the profile's auth header. The
  keyring is not read then. Without either, the profile reads the keyring. See api request --help.

Examples:
  api request billing GET /invoices --query "limit=10"
  api profile list --json
  api profile create billing --service billing --base-url "https://api.example.test/v1" --auth bearer --credential api-token
  api secret set billing api-token
`

const requestHelp = `Usage:
  api request <profile> <METHOD> <path> [--query "..."] [--body file|-] [--header "Name=Value"] [--timeout 30s] [--max-body-bytes 5242880]

Methods:
  GET POST PUT PATCH DELETE HEAD OPTIONS

Request policy:
  The path must start with /, must not contain ?, and absolute URLs are rejected.
  --query is a raw query string without a leading ?.
  --body reads a file or stdin when the value is -.
  JSON bodies infer Content-Type: application/json when no Content-Type is provided.

Response envelope:
  JSON body uses body, UTF-8 text uses bodyText, binary uses bodyBase64.
  injected names the profile's variables when the credential was injected.

Injected credential:
  When the profile's inject.socketEnv is set and not empty, the request goes on that Unix socket to the URL
  in inject.urlEnv, the profile's base path then the path appended, with no credential: the socket's
  server adds it. Otherwise, when inject.tokenEnv is set and not empty, it goes to that URL with
  Authorization: Bearer <token> (schemes bearer and basic) or <auth.header>: <token> (scheme header). The
  keyring is never read then, even after a 401 or 403: the answer is the proxy's. socketEnv or tokenEnv
  set without urlEnv stops with credential_missing.

Forbidden headers:
  Authorization, Cookie, Set-Cookie, User-Agent, and profile-managed auth headers.
`

const profileHelp = `Usage:
  api profile path [--json]
  api profile list [--json]
  api profile show <profile> [--json]
  api profile create <profile> [--service name] [--base-url url] [--auth bearer|header|query|basic] [--default-header Name=Value] [--read-only] [--json]
  api profile update <profile> [--default-header Name=Value] [--json]

Profile catalog:
  Default path: ~/.api/profiles.json
  Override priority: --profiles, API_PROFILES, default path
  profile create writes non-secret profile data only. It does not store credentials.
  profile update modifies non-secret profile data only. It does not store credentials.

Auth flags:
  bearer: --credential name
  header: --header name --credential name
  query: --param name --credential name
  basic: --username-credential name --password-credential name

Default headers:
  --default-header Name=Value (repeatable) stores a fixed non-secret header sent on every request.
  An empty value (Name=) removes it. A request --header with the same name replaces it.
  Forbidden headers are the same as for api request --header.

Interactive mode:
  Missing non-secret fields are prompted. The service name defaults to the profile name.
  profile update shows current values in brackets. Press Enter to keep them.

Examples:
  api profile create billing --service billing --base-url "https://api.example.test/v1" --auth header --header X-API-Key --credential api-key
  api profile update billing
  api profile create support --service support --base-url "https://support.example.test/v1" --auth basic --username-credential identifier --password-credential key
`

const secretHelp = `Usage:
  api secret set <profile> <credential> [--json]
  api secret list [<profile>] [--check] [--json]
  api secret delete <profile> <credential> [--json]

Credential storage:
  Credentials are stored in the OS keyring service api-cli with keys <service>/<credential>.
  Profiles of the same service share one entry per credential; set or delete it through any of them.
  There is no secret get command.
  secret set reads from a masked prompt when attached to a terminal or from stdin when piped.
`
