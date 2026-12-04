# Migrations, recovery and releases

M2 runs the HTTP service described in [runtime setup](runtime.md), with no raw
database query endpoint. M1 was only a library and initialization smoke command.
The deployment milestone must mount the persistent directory only in the app,
with one replica, no query sidecar/service and no external DB MCP endpoint.
Secrets, issuer, subjects, groups, hostname, exposure, timezone and storage values
are private deployment configuration. There are no real values in this repo.

SQLite uses foreign keys, a 5-second busy timeout and one connection per Store.
The service is designed for one app process/replica, using a Store mutex around
permissions and operations; transactions cover multi-record changes and claims.
An atomic claim upsert also prevents two Store instances from winning one claim.
Mount local persistent storage with SQLite-compatible locking, not an arbitrary
shared network filesystem. Set restrictive directory/file ownership for the
nonroot image user; `Open` creates new directories 0700 and new files 0600, but
does not fix pre-existing directory/file permissions. Do not expose this directory
through HTTP static file serving. The timezone is mandatory; tests cover the
America/Chicago midnight boundary. The Go binary embeds the IANA timezone data.

## Schema and rollback

The current schema is version 4 (`PRAGMA user_version`). Initialization and
upgrades apply all missing versions in one transaction. Reopening v4 is a no-op;
newer schemas are refused. Version 2 adds fail-closed user settings, per-list
access and default managers, and drops group sharing tables.
Legacy group grants are **not** expanded into people grants: that would retain
unsafe sibling visibility. Owners retain access; lists, requested items, claims,
and coordination history remain intact. A real v1 fixture verifies this behavior.

Version 3 converts request priorities to one-based positions per list, using the
previous higher-priority-first, then ascending item-ID order. Removed requests
retain a place so restoring one preserves its relative position. Surprises and
claims never participate. The migration does not change list/item timestamps,
revisions, IDs, grants, or coordination. A synthetic copy of a v2 database with
tied priorities, claims, a removed request, and a surprise is upgraded, checked
for integrity, reopened, and exercised in the browser. The original stays v2.

Version 4 marks all existing names as pinned without changing them. Newly
created accounts follow the browser sign-in name by default.

With product preview enabled, the app creates an optional `product_images`
table in the same SQLite database and saves each selected JPEG in the same
transaction as its item. The table is included in existing database backups.
It does not change `user_version` or the existing tables; older v4 binaries
ignore it. Starting without preview configuration leaves it untouched and
disables image delivery. Disabling preview or soft-deleting an item retains
its image data; there is no automated eviction.

Before allowing a v4 image to deploy, stop the previous writer and preserve a private
pre-migration backup of the **whole database and any journal/WAL companions**.
Verify the backup on a separate recovery copy using a controlled tool inside the
data boundary. Record the prior image digest, configuration, backup identity and
schema version together. Do not use the live DB to rehearse migration or
recovery, and never upload backups or real content to this repository.

For binary-only rollback on compatible schema, stop the writer and restore the
previous image digest. For incompatible migration rollback, keep the current
database intact, restore the pre-migration backup into a separate directory,
and start the recorded previous binary against that copy. A v3 binary refuses v4;
do not change `user_version` to work around that check. Verify identity/per-list access,
owner secrecy, buyer coordination, read-only archives and persistence before
switching traffic. Restoring an older snapshot loses later writes; obtain the
owner's decision before any destructive recovery. There are no automatic down
migrations or automated data deletion commands.

## CI and publication

Use Conventional Commit subjects, e.g. `feat: add list priorities` or
`fix: preserve claims on restore`. Release-please tracks `version.txt`,
`.release-please-manifest.json` and `CHANGELOG.md` with simple releases. The first
release starts from 0.0.0. Workflow changes require owner review.

CI runs the source boundary check with negative fixtures, formatting, vet, the
real SQLite tests under the race detector, repeated claim/differential checks,
and a container build. It triggers for pull requests, merge groups, and queue
branch pushes, with valid `check-<full-SHA>` tags; those builds never publish.
Every main push independently publishes `sha-<full-SHA>` and
`main-<UTC-commit-time>-<12-char-SHA>`. No moving `main` or `latest` tag is used.
The deployment can select the sortable main tags and pin a digest for rollback.
Release-please runs separately from main image publishing; a missing release
credential cannot prevent the main image job. On a release, the same workflow
checks out the returned version tag and publishes `v<major>.<minor>.<patch>`.
It does not rely on a second release event from GITHUB_TOKEN.

The repository owner must provision `vars.RELEASE_APP_CLIENT_ID` and
`secrets.RELEASE_APP_PRIVATE_KEY` for an approved GitHub App installation scoped
to this repository with contents and pull-request write permission. The workflow
mints and later revokes a fresh installation token; no expiring token is stored
as a static secret. A plain GITHUB_TOKEN would create release PRs that do not
trigger CI. No credential or App is created by this milestone. Until those
prerequisites are seeded, release automation is not verified. GHCR publication
also needs repository package write permission.

M1 local test/build results are evidence only for source behavior. After merge,
verify actual main image publishing by commit and digest, then a release PR and
versioned image. First live acceptance, persistent storage, deployment rollback,
OIDC/HTTP/MCP caller identity and browser behavior belong to later milestones.
