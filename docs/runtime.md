# Runtime and authentication

M2 provides an HTTP service with a React interface compiled into the Go binary and
stateless Streamable HTTP MCP at `/mcp`. It has not been deployed. HTTPS termination,
private ingress, OIDC client/resource provisioning, secret mounts and resource
budgets belong to deployment configuration, outside this public repository.

Run `underwraps -database <private-file> -timezone <IANA-zone> -listen :8080`.
Configure the environment privately:

| Variable | Meaning |
| --- | --- |
| `UW_ORIGIN` | Exact HTTPS browser origin without a trailing slash |
| `UW_ISSUER` | Exact HTTPS OIDC issuer; discovery must match it |
| `UW_CLIENT_ID`, `UW_CLIENT_SECRET` | Browser authorization-code client credentials |
| `UW_MCP_AUDIENCE` | Dedicated MCP resource audience, distinct from browser client |
| `UW_MCP_USERINFO_URL` | Optional exact issuer UserInfo URL; unset uses the signed MCP token's groups |
| `UW_GROUPS_CLAIM` | Verified claim containing an array of group strings |
| `UW_DISPLAY_NAME_CLAIM` | Browser ID token name claim: `display_name` (preferred with fallback to `name`) or `name` (default) |
| `UW_SCOPES` | JSON array of additional scopes needed for name/group claims |
| `UW_REQUIRED_GROUP` | Required verified group claim value for sign-in (one string, mandatory) |
| `UW_ADMINS` | JSON array of exact `{Issuer, Subject}` administrator identities |
| `UW_ADMIN_GROUPS` | JSON array of verified claim values granting metadata administration |
| `UW_PREVIEW_URL` | Optional fixed `http://<service>.<namespace>.svc.<cluster-domain>/preview` endpoint, port 80 |
| `UW_PREVIEW_CALLER_TOKEN` | Optional dedicated 32-byte caller credential in unpadded base64url; identical at the app and fetcher |

The callback is the configured origin plus `/auth/callback`. Configure code flow,
S256 PKCE, and the needed group scope on the provider. Only asymmetric RS256,
ES256 and EdDSA tokens are accepted. Issuer/subject are used unchanged by both
transports, never email, display names or identity headers. First verified sign-in
creates only the caller's account. `UW_REQUIRED_GROUP` must be present in the
verified groups claim on browser sign-in, browser API requests and every MCP
request. An empty setting fails closed. This replaces `UW_GROUPS`, which is no
longer read. `UW_GROUPS_CLAIM` still identifies the claim containing group strings;
`UW_ADMIN_GROUPS` and `UW_ADMINS` still grant metadata administration only.

Provider-managed names refresh on fresh browser sign-in, not on session API
requests or MCP calls. Blank, malformed or oversized name claims are ignored;
if neither name is usable, a new account starts as `Member` and an existing
name is retained. An admin rename pins the name. Existing names are also
pinned on upgrade because earlier versions did not track who set them. To let
an account follow its provider again, leave the display name unchanged and
select **Use provider name from the next sign-in** in Administration. This
does not change the name until the account signs in again.
Existing browser sessions retain their verified claims until expiry; group changes
require a new login or MCP bearer. Explicitly disabled accounts stay disabled.

List visibility is independent of group claims. Owners always see their own
requests; active per-list viewers and managers see the gift coordination view.
Administrators have no content bypass. Users start with `CanShareOwn=false`.
Admin settings select default managers for new lists. Saving defaults also
assigns them to existing unarchived lists with neither an enabled manager nor
an enabled owner allowed to share. Other existing lists are left alone. The
admin making the change and the list owner cannot be selected. Every selected
person must first sign in. The people picker
returns only IDs and display names, including disabled signed-in accounts;
disabled people cannot be added to sharing or defaults.

Login state, nonce and PKCE verifier remain server-side for five minutes; the
opaque login cookie binds the callback to that browser. Flows are single-use.
Sessions contain identity and verified claims server-side, expire at the earlier
of one hour and the ID token expiry, and disappear on restart. Cookies use Secure,
HttpOnly, SameSite=Lax and the `__Host-` prefix. Successful login rotates the
session; logout invalidates it. There are bounded session/flow maps and expired
entries are pruned on login. Use a single replica. Group changes are seen on a
new login or a new MCP bearer; existing browser sessions retain verified claims
until expiry. Local disabled markers apply on every operation.

Every browser API operation uses `POST /api/<operation>` with JSON and the exact
configured `Origin`. `me` bootstraps the session's CSRF token; all other operations
require `X-CSRF-Token`. A cross-origin request is rejected even before routing.
No permissive CORS, forwarded-identity trust, guest flow or local password exists.
Responses use no-store, no-referrer and a restrictive CSP. The embedded UI
never fetches retailer pages or remote images. Manual image URLs remain links
only. Links allow only HTTP(S), omit credentials, and open with noopener
and noreferrer. The UI uses React text escaping, never HTML from item fields.

Link-first **Add item** is off unless both preview settings are present. Owners
can add a public link to prefill the editable form or select **Add manually**
without making a preview request. Neither action saves the item. The
browser-only JSON POST requires a valid session, CSRF and
ownership of an active list. Viewers, managers and administrators have no
bypass. Each account can use up to ten previews in a burst, regaining one
per minute. Failed and empty results do not spend allowance. At most two
calls can run simultaneously per app process. The app sends only the product URL (without
query or fragment) and the dedicated bearer to the fixed service; no proxy,
redirect, browser cookies, list identifiers or user details are sent. The app
validates dimensions (at most 512 by 512), decodes and re-encodes returned JPEGs
within a 128 KiB per-image limit. It holds at most 16 pending images in memory;
a one-use token expires after ten minutes or restart and binds the owner, list
and normalized link. A separate draft image key lets the active list owner see
the pending image same-origin without putting the save token in the image URL.
An image is attached on explicit save unless the owner removes it or changes
the product link. At capacity (256 stored images), save without an image still
works. With previews enabled, browser adds remove common advertising identifiers
from the saved product link, preserving other query parameters (such as variant
selection) and the fragment. Existing links are not rewritten. Authenticated
same-origin image requests recheck list access and serve
only non-deleted requested items with an unchanged product link and no manual
image override. Images never enter MCP responses or surprise records. Keep
deployment activation separate from this code.

The fetcher prefers structured product and social metadata. On final US Amazon
product URLs it can fill missing fields from the product title, main price and
main image on ordinary pages. Only these product URLs get a 2 MiB HTML cap
(both transferred and decoded); other HTML stays capped at 1 MiB. Image
handling is unchanged. A page with no usable product details still falls back
to manual entry; the fetcher does not get around robot checks.

In the owner’s new-item form, an upload can replace the product preview or
supply an image on a manual add. The app accepts up to 1 MiB of JPEG or PNG
bytes, verifies the actual image type and dimensions (at most 4096 per axis
and 4 million pixels), and serves only a newly encoded JPEG (at most 512 per
axis and 128 KiB). It stores no original bytes, filename or metadata. Uploads
share the preview's two processing slots and per-owner budget; even rejected
admitted uploads count. The pending copy is owner/list scoped and is attached
only on Save. Uploads use no network fetch. **Use image URL** sends only the
normalized public image URL to the same isolated fetcher on `/preview/image`.
It accepts actual JPEG or PNG responses up to 2 MiB, applies the same DNS,
redirect, timeout and re-encoding rules as embedded preview images, and never
returns the source URL to the browser or stores it on the item. Each admitted
copy attempt spends the shared allowance. A failed copy leaves the old draft
image in place. A successful copy, like an upload, survives product link edits.

The separately packaged `cmd/product-preview` fetcher binds to loopback by
default and accepts `POST /preview` with a JSON `url` field. The fetcher uses
a single eight-second budget and two slots, returns plain-text fields and
an optional re-encoded JPEG, and counts admitted attempts and fields found
without storing URLs or payloads. For each admitted fetch it logs only the
validated original hostname and (for product pages) last attempted hostname and admitted redirect count,
HTTP status codes, wire-body byte counts, fixed outcomes and failure reasons,
and whether each preview field was found. Recognized Amazon challenge forms
are labeled `robot_check` and produce no details or image fetch. The logs do
not include derived image destinations, paths, queries, fragments, upstream
error text, field values, or caller details. A redirect count does not prove
the final connection succeeded.
Non-loopback serving requires separate caller authentication, owner authorization
and quotas, independent network-level destination restrictions, and private
configuration for deployment-specific blocked prefixes and denied host suffixes.
Requests strip query strings and fragments; signed URLs,
JavaScript-only pages, unsupported images, and sites requiring compression or
cookies may produce a partial preview or none.

## MCP and the data boundary

The gateway must enforce its own authentication/policy and pass the original
signed person bearer through `Authorization`. This follows the existing people's
backend passthrough contract: the backend independently checks the token's
signature, exact issuer, MCP audience, expiry and nonempty subject. Identity
headers, cookies, browser ID tokens and tool-supplied viewer IDs grant no MCP
identity. Every request, including initialization and discovery, must authenticate.
Stateless per-request MCP servers bind all handlers to that request's verified
principal. There is no session identifier that can reuse another caller's view.
No workload/service-account token mapping is provided.

Set `UW_MCP_USERINFO_URL` only when the provider supplies MCP groups via
UserInfo. It must exactly match `userinfo_endpoint` in discovery for the configured
issuer and use the same HTTPS host and port, with no credentials, query or fragment.
MCP then requires a signed `at+jwt` access token for the exact configured resource
audience and with the exact issuer as a co-audience. Request the provider's OIDC
identity and groups scopes (for example `openid groups`), and verify that the
original resource token can be used at UserInfo before enabling the setting.
The server sends only that verified bearer, without redirects, and accepts a
bounded JSON response only if its `sub` matches exactly and `UW_GROUPS_CLAIM`
is a valid array. There is no fallback to JWT groups if UserInfo fails. Existing
group authorization still applies, and browser sign-in is unaffected.

HTTP and MCP share `operate` and the same `internal/data.Store`. Transport code
cannot query SQLite. `SignIn` is a new viewer-scoped data operation that projects
verified claims into the caller's account metadata; all content reads
and mutations use the same caller-scoped operations. Owner DTOs remain unchanged.
All wire IDs are decimal strings, including `DefaultManagers` and access `UserID`.

Operations: `lists`, `detail`, `deleted`, `create_list`, `update_list`,
`add_request`, `update_request`, `delete_request`, `restore_request`, `move_request`,
`add_surprise`, `claim`, `release_claim`, `delete_surprise`, `users`, `set_user`,
`people`, `sharing`, `set_sharing`. MCP and HTTP use these same names.
Group operations and group arguments have been removed. Unknown fields,
including identity arguments, are rejected. Pagination defaults to 100; the UI
uses 20 and provides previous/next controls. Content mutations return scoped
owner or viewer results; `set_*` operations return an empty object.

- `create_list`: `name`, `date` (YYYY-MM-DD); seeds active managers from the
  owner's default settings, excluding disabled managers.
- `update_list`: `list`, `name`, `date`; changes only owner list metadata.
- `move_request`: `list`, `item`, `target` (decimal string IDs), and optional
  `after` (default `false`). An active-list owner moves a request before or
  after another active request in that list. Missing, deleted, surprise and
  foreign request IDs are not found. Success is `{}`; read `detail` to see the
  new order. The move never returns coordination data or changes timestamps
  or revisions.
- `people`: no arguments; display-name picker for signed-in people.
- `sharing`: `list`; returns `Access: [{UserID, Role}]`, `CanEdit`, and `HasEnabledManager`.
- `set_sharing`: `list`, `access: [{user: "ID", role: "viewer"|"manager"}]`;
  atomically replaces active grants. Owner cannot be included. Only a manager
  or an owner with `can_share_own` can edit; archived sharing is frozen. When
  the owner cannot share, at least one enabled manager must remain. An editor
  may remove their own access. Sharing never changes content timestamps/revisions.
- `set_user`: admin only; `user`, `name`, `disabled`, `can_share_own`,
  `default_managers: ["ID"]`. This replaces all settings; omitted booleans are
  false and omitted defaults are empty. Admins cannot name themselves or the
  target user as a default manager. Any orphaned-list grants are saved in the
  same transaction, without changing content timestamps or revisions. `users`
  returns the settings and `OrphanedListCount`, with no list IDs or content.

Other arguments: `list`, `item`, `user` IDs; `request` with
`Name/Link/Price/Note/Image/Quantity/Priority`; `archived`, `offset`, `limit`.
`Priority` is kept on the wire for compatibility. On owner reads it is the
one-based stored request position (smaller means earlier; removed requests can
occupy slots). For members it is the one-based position among visible requests
across all pages, including visible owner-removed requests, or zero for a
surprise added by a member. Omit it on writes; values sent by older clients are
accepted but ignored. Adding a request appends it and editing it keeps its place.
There is no operation exposing purchase history to list owners or admins.

Archives are calculated in M1 from the configured timezone on each operation.
There is no archive job or extra database path. Archived owner responses still
exclude all purchase/surprise fields, and archived content writes are rejected.

## Verification

`go run ./cmd/check-boundary`, `go vet ./...`, `go test -race -count=1 ./...`,
and the repeated M1 differential/race tests remain required. The guard's import
allowlist now includes the authentication/transport libraries and embedded
assets; only the fixed asset module can anonymously import `embed`. It still
rejects filesystem access, SQL and unreviewed data exports/signatures elsewhere.
Picker/sharing DTOs and the exact updated operations are listed in the boundary allowlist.

Build the UI with `npm ci --prefix web && npm run build --prefix web`. Generated
assets are committed for ordinary `go build` and the existing image pipelines;
CI rebuilds them and rejects a stale bundle. Run browser tests with
`npx --prefix web playwright install --with-deps chromium` followed by
`npm run test:e2e --prefix web`. An optional
`PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` and JSON `PLAYWRIGHT_CHROMIUM_ARGS` allow a
locally installed browser. CI uses Playwright's default browser.

Tests use disposable SQLite files, a synthetic RSA OIDC provider, synthetic
subjects and groups, isolated browser contexts and a fixture-only clock switch.
The fixture route exists only in Go test code when explicitly enabled by the
browser runner. Tests cover invalid state/nonce/PKCE/tokens, sessions/CSRF,
forged callers, complete HTTP/MCP owner responses before/after hidden activity,
and mobile create/prioritize/claim/surprise/delete/restore/archive behavior.
No real identity, household fixture or live provider is needed.
