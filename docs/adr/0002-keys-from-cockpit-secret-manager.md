# Keys from Cockpit's Secret Manager

Accepted, 29/11/2026. Amends [ADR-0001](0001-local-cli-with-os-keyring.md).

`api` is run by agents inside Cockpit's sandbox (Nono), which opens them the
whole keychain folder: an agent that can run `api` can run `security` and read
every keyring credential of the profiles. A profile may therefore name a key
of Cockpit's Secret Manager instead. In a call, the relay of the call's
sandbox serves the key: `api` sends the route a session token, the relay puts
the value in, so the value never enters the agent's process, goes only to the
key's upstream and only on its rules. Outside a call, `api` reads the Secret
Manager's files (`keys.json`, `vault/<key>.key`), as any program of the person
may, under the plugin's read contract: only the plugin writes them; a reader
refuses a link, `keys.json` or a value not 0600 and `vault/` not 0700, a key
without `set_at`, a confidential key, and sends the value only to the key's
HTTPS upstream, in its header and format; it ignores fields it does not know.

Consequences: `api` depends on the Secret Manager's folder and file format,
outside a call, and on the variables `COCKPIT_KEY_<KEY>_URL` and
`COCKPIT_KEY_TOKEN`, in a call; a key profile sends its value in a header
only, so the query scheme cannot take a key; the request goes to the key's
upstream whatever the profile's host, which only has to match it. Profiles
without a key keep the keyring.
