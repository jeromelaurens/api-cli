# Credentials injected by a sandbox's proxy, else the keyring

Accepted, 29/11/2026. Amends [ADR-0001](0001-local-cli-with-os-keyring.md).

Agents run `api` inside sandboxes that may open them the keyring: an agent
that can run `api` can then read every credential of the profiles. Some
sandboxes keep credentials out of the agent's process with a proxy (nono's
`--credential`, Cockpit's relay): the process gets the URL of a route and a
session token, and the proxy puts the real credential in place of the token
on the way to the service, on its own rules. A profile may therefore name two
environment variables in `inject`: when the token variable is set and not
empty, `api` sends the request to the injected URL, the profile's path kept,
with the token in the profile's auth header, and never reads the keyring,
even after a 401 or a 403, so a refusal of the proxy is not worked around.
Otherwise the profile reads the keyring as before.

`api` stays a standalone tool: it knows no sandbox, no proxy and no other
store of secrets, only the two variable names a profile gives; it works the
same with or without one. Rejected: reading a secret manager's files, which
ties `api` to one product's file format and puts the real credential back in
the process.

Consequences: a `query` profile cannot take an injected credential, since a
proxy injects headers; `bearer` and `basic` profiles send
`Authorization: Bearer <token>`, the proxy putting the service's format in
its place; the injected URL decides where the request goes, so it is trusted
as the environment is. A token variable set without its URL stops the
request instead of falling back.
