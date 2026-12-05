# ADR-0019: OIDC with go-oidc, sealed-cookie sessions, and Secrets mounted as files

- **Status:** accepted
- **Date:** 2026-12-05

## Context
Spec 500 §4.4 `oidc` mode has two parts. Browsers sign in with Authorization
Code + PKCE and get a session cookie. `/api` and `/mcp` accept bearer tokens
from the same IdP. Several questions are open:

1. **Library.** ID token validation needs discovery, JWKS fetching and
   rotation, and signature, issuer, audience, expiry and nonce checks.
   Writing that ourselves is a classic source of vulnerabilities.
2. **Which bearer tokens.** Access tokens are opaque at many IdPs.
   Introspection needs a client secret and a round trip per call.
3. **Where the client secret and session key come from.** Spec 500 §5 grants
   `get` on two named Secrets. The product invariant is stricter in spirit:
   KAIO never reads Secret data through the API.
4. **Sessions across replicas.** There are two replicas and no shared session
   store; the Kubernetes store must not hold credentials.
5. **The redirect URL.** It must be the server's external URL.

## Decision
- **Libraries.**
  - `github.com/coreos/go-oidc/v3` (Apache-2.0) does discovery, JWKS caching
    and rotation, and ID token verification. It uses `go-jose/v4`
    (Apache-2.0).
  - `golang.org/x/oauth2` (BSD-3-Clause) does the code exchange with PKCE
    S256.
  - Both are widely used, have no CGO and add no other dependencies.
- **Bearer tokens.** A bearer token is accepted if it is a JWT that the
  issuer's JWKS verifies, with `iss` equal to `issuerURL`, an `aud` that
  contains `clientID`, and an `exp` in the future. This is the model of the
  Kubernetes API server's OIDC authenticator, so ID tokens and JWT access
  tokens minted for KAIO's client both work. Opaque tokens are rejected; the
  beta has no introspection.
  - Groups come from `groupsClaim` (default `groups`).
  - The identity is the `email` claim when `email_verified` is true, otherwise
    `sub`, prefixed with `oidc:`.
  - Verified identities are cached by token hash until the token's expiry, for
    at most a minute, as in `kubernetes` mode.
- **Login.**
  - `GET /login` puts `state`, `nonce` and the PKCE verifier into a sealed,
    10-minute `__Host-kaio-login` cookie and redirects to the IdP. Scopes are
    `openid` plus `scopes` (default `email`, `profile`).
  - `GET /oauth2/callback` compares `state` in constant time, exchanges the
    code, verifies the ID token including `nonce`, checks `allowedGroups`,
    sets the session cookie and audits the login.
  - `POST /logout` needs the CSRF double-submit token: a `__Host-kaio-csrf`
    cookie, echoed in the form field `csrf` or the header `X-CSRF-Token`. It
    clears the session and audits the logout.
  - UI paths without a session return 401 with a sign-in link, which meets
    spec 500 AC3 for both browsers and scripts.
- **Sessions.** Each session is a cookie sealed with AES-256-GCM (encrypted
  and authenticated): `__Host-kaio-session` holds the identity, the groups,
  the login time and the last-seen time.
  - The cookie is `HttpOnly`, `Secure`, `SameSite=Lax` and `Path=/`.
  - A session expires 8 h after login (absolute) and 1 h after the last
    request (idle). `lastSeen` is re-sealed at most once a minute.
  - The key comes from the `key` entry of the Secret named by
    `auth.oidc.sessionKeyRef` (at least 32 bytes; SHA-256 makes it the AES
    key). Rotating the Secret and restarting the pods ends every session.
  - Sessions live only on the UI paths. `/api` and `/mcp` take bearer tokens
    only, so a cookie cannot be replayed into the API by cross-site requests.
- **Secrets are mounted, never read.**
  - The chart mounts the `clientSecretRef` Secret (entry `client-secret`) and
    the `sessionKeyRef` Secret (entry `key`) as read-only files. The server
    reads only those files.
  - The ServiceAccount gets **no** `secrets` permission in any mode, which is
    narrower than spec 500 §5, which granted `get` on those two Secrets.
  - `clientSecretRef` is optional, for public clients that use PKCE only.
- **Redirect URL.** `auth.oidc.redirectURL` (https) defaults to
  `https://<ingress.host>/oauth2/callback`. If neither is set, validation
  fails with `E_SERVER_AUTH`.
- **Network.**
  - In `oidc` mode the chart allows egress on TCP 443 to
    `networkPolicy.idpCIDRs` (default `0.0.0.0/0`, documented to narrow).
  - The server honours `HTTPS_PROXY`.
  - `/readyz` fails until discovery succeeds, so a wrong issuer stops the
    rollout.

## Consequences
- Two direct dependencies, both maintained and Apache-2.0-compatible.
- No server-side session store: logout clears the browser's cookie, but a
  stolen cookie stays valid until it expires or the key rotates. The 1 h idle
  limit bounds that.
- IdPs that issue only opaque access tokens need an ID token or a JWT access
  token for API and MCP clients.
- Spec 100 gains `auth.oidc.sessionKeyRef` (required in `oidc` mode),
  `redirectURL`, `groupsClaim` and `scopes`. In spec 500, §4.4 and §5 point
  here, and AC2 and AC15 lose the Secret exception.
