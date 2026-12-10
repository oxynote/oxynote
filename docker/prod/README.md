# Oxynote production image

One container running the whole product: Caddy (front door), the web app
(Nuxt SSR), the core API server, the auth/realtime service and a PostgreSQL
database, supervised by a small launcher. Nothing outside the image is
required: an external PostgreSQL can take the embedded one's place, and
Valkey, an S3-compatible object store, an SMTP relay and changedetection.io
are optional and external. Full-text search is built in: core keeps its
index on the data volume and rebuilds it from PostgreSQL when it is missing,
so the image runs as a single instance.

## Quick start

```sh
cp docker/prod/docker-compose.example.yaml my-deployment.yaml
# replace every change-me value; for a real domain set OXYNOTE_PUBLIC_URL
docker compose -f my-deployment.yaml up -d
```

From a repository checkout, `make prod-run` builds the image locally
(goreleaser builds the core binary first — a bare `docker build` is not
supported) and runs this example on `http://localhost:8080`, with
`docker-compose.local.yaml` layered on top to add an email sender: a mailpit
that shows the delivered mail at `http://localhost:8025`. `make
prod-run-no-email` runs the example without that override, as a deployment
without an email sender. `make prod-stop` stops either.

The image serves plain HTTP on port **8080** and assumes it is reached at
`http://localhost:8080` unless told otherwise, so publish the container as
`8080:8080` for a local run. For a real domain, put a TLS-terminating proxy
in front and set `OXYNOTE_PUBLIC_URL` to the public `https://` origin.

On Kubernetes, install the official Helm chart instead,
`oci://ghcr.io/oxynote/helm/oxynote`. Its
[README](../../helm/README.md) covers the values, secrets and
exposing it through an Ingress or a Gateway.

## Deploying on Floo

[Floo](https://getfloo.com) runs web apps in production with managed
Postgres, sign-in, scheduled jobs, file storage and secrets, managed
through its API and its MCP server at `https://api.getfloo.com/mcp`
([docs](https://getfloo.com/docs/guides/mcp)). So an agent can create the
app and its database, set the variables below as secrets and deploy the
image, with no server to run Docker or Kubernetes on.

Deploy the published image, `ghcr.io/oxynote/oxynote`, as the app's
container and expose port **8080**. The image serves plain HTTP there, so
let Floo terminate TLS in front of it. Pin an image tag instead of
`latest`, and check the signature first, as
[Verifying the image](#verifying-the-image) describes. Run one instance
only. The search index lives on the data volume, so the image runs as a
single instance.

Set these variables. Everything else stays as
[Configuration](#configuration) describes, so the optional groups (email,
object storage, single sign-on, the AI assistant) work the same way.

| Variable | Value on Floo |
| --- | --- |
| `OXYNOTE_DB_DSN` | the Floo managed Postgres, e.g. `postgresql://user:pass@host/db?sslmode=require`. The embedded PostgreSQL then never starts. The role needs `CREATE` on the database, since core keeps its job queue in a `dbos` schema. Migrations run automatically at boot. |
| `OXYNOTE_PUBLIC_URL` | the app's public `https://` origin on Floo, or your own domain pointed at it. Scheme and host only. The `https://` origin also turns the MCP server on. |

Mount persistent storage at `/oxynote/data` and keep it. The generated
secrets live there, and so do the uploaded images and the search index.
Losing it signs everyone out and permanently orphans every stored
data-source credential, as
[Secrets and the data volume](#secrets-and-the-data-volume) explains. If
the app's filesystem does not persist across deploys, set
`OXYNOTE_AUTH_SECRET` and `OXYNOTE_DATA_SOURCE_ENCRYPTION_KEYS` as Floo
secrets instead, and point `OXYNOTE_OBJECT_STORAGE_DSN` at an
S3-compatible store for the uploads. The search index then rebuilds from
PostgreSQL at the next start.

Two last steps:

- Give the container a 60 second shutdown grace period if the platform
  lets you set one. The image shuts its services down in order, flushing
  open documents last.
- Sign in as `admin@example.com` with the password `oxynote-admin-1234`
  and change the password at once. The login page shows both until you
  do, so change it before anyone else can reach the instance.

## Verifying the image

Each release is signed in its release workflow. Check it before you run it:

```sh
cosign verify ghcr.io/oxynote/oxynote:1.2.3 \
  --certificate-identity-regexp '^https://github.com/oxynote/oxynote/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Configuration

Everything is configured through flat `OXYNOTE_*` variables. Setting any
other `OXYNOTE_`-prefixed variable (a typo, or a component-internal name)
fails the boot with an error naming it.

### Database

| Variable | Meaning |
| --- | --- |
| `OXYNOTE_DB_DSN` | an external PostgreSQL, e.g. `postgresql://user:pass@host/db?sslmode=require`. Unset, the image runs its own PostgreSQL 18 with its data under `/oxynote/data/postgres`; set, the embedded one never starts. One database serves the whole product; migrations run automatically at boot. The role needs `CREATE` on the database, since core keeps its job queue in a `dbos` schema. |

### Public address

| Variable | Meaning |
| --- | --- |
| `OXYNOTE_PUBLIC_URL` | the origin users open in the browser, e.g. `https://notes.example.com`. Scheme + host only — every public URL, the cookie domain, and the CORS rules derive from it. Defaults to `http://localhost:8080`, which is right only while the container's port 8080 is published as host port 8080; set it for a domain or any other host port. The MCP server needs an `https://` origin or a loopback host; on any other `http://` origin it is off and the boot logs a warning. |

### Optional features

Each feature is keyed on one variable; leaving it unset disables the feature
cleanly. An incomplete group fails the boot with the missing name.

| Group | Variables |
| --- | --- |
| Valkey/Redis | `OXYNOTE_VALKEY_DSN` (`redis[s]://[user:pass@]host:port[/db]`, credentials supported). Without it the assistant keeps its conversations in the core process and sessions are not cached outside Postgres. |
| Object storage | `OXYNOTE_OBJECT_STORAGE_DSN` — an S3-compatible store as one URL: `http(s)://ACCESS_KEY:SECRET_KEY@host:port/bucket[?region=...]` (the bucket defaults to `oxynote` and is created if missing). Without it uploaded images are kept on the data volume, which is the right choice for a single-node deployment. |
| Email | `OXYNOTE_SMTP_DSN` (`smtp[s]://[user:pass@]host:port[?tls=none\|starttls\|tls]`), `OXYNOTE_EMAIL_FROM_ADDRESS`. Without it the product runs without email, as described below. |
| GitHub App | `OXYNOTE_GITHUB_APP_ID`, `OXYNOTE_GITHUB_APP_SLUG`, `OXYNOTE_GITHUB_APP_SIGNATURE_SECRET`; mount the app's private key at `/oxynote/github/private-key.pem` |
| Slack app | `OXYNOTE_SLACK_APP_CLIENT_ID`, `OXYNOTE_SLACK_APP_CLIENT_SECRET`, `OXYNOTE_SLACK_APP_SIGNATURE_SECRET` |
| Social login | `OXYNOTE_SOCIAL_LOGIN_{GITHUB,GOOGLE,SLACK}_CLIENT_ID` + `_CLIENT_SECRET` (both halves per provider) |
| Single sign-on (OIDC) | `OXYNOTE_SOCIAL_LOGIN_OIDC_ISSUER_URL`, `_CLIENT_ID`, `_CLIENT_SECRET`, optional `_DISPLAY_NAME`, `_SCOPES` and `_CA_CERTS`. See [Single sign-on](#single-sign-on-oidc) below. |
| AI assistant | `OXYNOTE_AI_ASSISTANT_PROVIDER` (`anthropic`, `openai`, `google`, `ollama`, `openrouter`) plus the vendor's credentials, detailed in [docs/ai.md](../../docs/ai.md): `OXYNOTE_AI_ASSISTANT_API_KEY`, `_MODEL`, `_BASE_URL`, `_MAX_TOKENS`, `_REQUEST_TIMEOUT`, `_SUMMARY_MODEL`, `_AZURE_API_VERSION`, `_BEDROCK_{REGION,ACCESS_KEY,SECRET_ACCESS_KEY,SESSION_TOKEN}`, `_VERTEX_{PROJECT_ID,REGION,SERVICE_ACCOUNT_JSON}` |
| URL watching | `OXYNOTE_CHANGE_DETECTION_URL`, `OXYNOTE_CHANGE_DETECTION_API_KEY` (a changedetection.io instance) |

### Without an email sender

Without `OXYNOTE_SMTP_DSN` nothing is emailed, and the flows that would wait
for a link work without one:

- Signup skips email verification and goes straight to workspace creation.
- Invitations are still created, but their links have to be passed on by
  hand. Workspace settings offer **Copy invitation link** on each pending
  invitation, and show a notice about it.
- Changing the email address or deleting the account asks for the current
  password. Accounts that sign in only through a social login have no
  password, so they can do neither.
- Password reset is switched off, and there is no other way to recover a
  forgotten password. The login page tells users to contact their
  administrator.

Setting `OXYNOTE_SMTP_DSN` later brings the email flows back after a
restart. Accounts created in the meantime have unverified addresses, so
their next login sends a verification link first.

### Workspaces

`OXYNOTE_MAX_ORGANIZATIONS` caps the number of workspaces and
`OXYNOTE_MAX_ORGANIZATION_MEMBERS` the members of each. `-1` removes a
limit. Members are unlimited by default.

The workspace limit defaults to `1`, which runs the image as a single
workspace:

- The first boot creates a workspace and its admin. The workspace gets the
  name of a place in space, such as Sea of Clouds, picked at random. Sign in
  as `admin@example.com` with the password `oxynote-admin-1234`, then change
  the email address, the password and the workspace name in the settings.
  The admin's address receives no email, so a new address is confirmed by a
  link sent to the new address only.
  With password login disabled the first user becomes the admin instead,
  as [Single sign-on](#single-sign-on-oidc) describes.
- Nobody can sign up without an invitation. The signup page sends other
  visitors to the login page, and an invited address can create its account
  from the invitation link.
- The last member cannot delete their account.

The login page shows the default email and password until the admin
changes the password. Anyone who can reach the instance can sign in with
them until then, so change the password before exposing the instance.

Any other value lets people sign up and create their own workspace until
the limit is reached. After that they can still sign up, but only to join a
workspace through an invitation.

### Single sign-on (OIDC)

Any OpenID Connect identity provider can sign users in: Keycloak,
Authentik, Authelia, Zitadel, Okta, Entra ID, Dex and others.

1. Register a confidential client at the provider. Its redirect URI is
   `<OXYNOTE_PUBLIC_URL>/auth-realtime/api/auth/callback/oidc`, and its
   post-logout redirect URI is `<OXYNOTE_PUBLIC_URL>/login`.
2. Set `OXYNOTE_SOCIAL_LOGIN_OIDC_ISSUER_URL` to the issuer, for example
   `https://keycloak.example.com/realms/engineering`. The endpoints are
   read from `<issuer>/.well-known/openid-configuration` at boot, and the
   boot fails if that document cannot be fetched.
3. Set `OXYNOTE_SOCIAL_LOGIN_OIDC_CLIENT_ID` and `_CLIENT_SECRET`.

`OXYNOTE_SOCIAL_LOGIN_OIDC_DISPLAY_NAME` names the provider on the login and
signup buttons ("Log in with SSO" by default).
`OXYNOTE_SOCIAL_LOGIN_OIDC_SCOPES` is space-separated and defaults to
`openid email profile`. `openid` and `email` are required, and without an
email the sign-in is refused. `profile` gives the user's name, which stays
empty without it.

If the provider's certificate comes from a private CA, mount that CA's
certificates as one PEM file and set `OXYNOTE_SOCIAL_LOGIN_OIDC_CA_CERTS`
to its path, for example `-v ./company-ca.pem:/oxynote/oidc-ca.pem:ro` with
`/oxynote/oidc-ca.pem`.

A user who already has an account with the same email lands in that
account when both Oxynote and the provider have verified the email.
Otherwise the sign-in is refused. Without an email sender Oxynote verifies
no address, so an existing password account cannot join this way.

With an email sender, a new user whose email the provider has not verified
gets a verification link from Oxynote first, as a password sign-up does.

A refused sign-in offers **Use a different account**, which ends the
provider's session so someone else can sign in. That needs a provider with
an end-session endpoint, as Keycloak has. Authelia has none, so there the
user logs out at Authelia itself.

#### Sign-in only through the provider

`OXYNOTE_EMAIL_PASSWORD_LOGIN_DISABLED=true` removes email and password sign-in,
sign-up and password reset. It needs OIDC or a social login provider.

On a single workspace this also changes the first boot. No default admin is
created. Instead, the first user to sign in creates the workspace and
becomes its admin, and everyone after that needs an invitation. So sign in
right after the first boot.

On an existing deployment, the admin should first sign in once through the
provider with the same verified email. Then disable password login, or
nobody may be left who can manage the workspace.

### Tuning

`OXYNOTE_MAX_DOCUMENT_HISTORY_ENTRIES`,
`OXYNOTE_DOCUMENT_HISTORY_RETENTION` (Go duration, e.g. `2160h`),
`OXYNOTE_LOG_LEVEL` (`DEBUG`/`INFO`/`WARN`/`ERROR`; the floor for both core
and auth-realtime, `WARN` by default, so the container logs carry the
exceptions rather than the traffic),
`OXYNOTE_TERMS_OF_SERVICE_URL`, `OXYNOTE_PRIVACY_POLICY_URL`.

## Secrets and the data volume

Internal secrets (session signing, data-source credential encryption, the
GitHub/Slack install-state keys, the embedded database's password) are
generated on first boot and stored under `/oxynote/data/secrets/` with
owner-only permissions — keep that volume.

- Unless `OXYNOTE_DB_DSN` is set, the database lives there too, under
  `/oxynote/data/postgres`, and so does every document.
- Unless an object store is configured, every uploaded image lives there
  too, under `/oxynote/data/object-storage`.
- **Losing the volume signs everyone out, permanently orphans every stored
  data-source credential, and takes the uploaded images, and the embedded
  database, with it.**
- Two advanced overrides exist for migrating an existing deployment in:
  `OXYNOTE_AUTH_SECRET` (session/token signing) and
  `OXYNOTE_DATA_SOURCE_ENCRYPTION_KEYS` (comma-separated, newest first,
  each the standard base64 of exactly 32 bytes). An override always wins
  and is never written to disk.
- To rotate the data-source encryption key, read the current key from
  `secrets/data-source-encryption-key` on the volume (or from your
  existing override), set `OXYNOTE_DATA_SOURCE_ENCRYPTION_KEYS` to
  `<new key>,<current key>` and restart: core re-encrypts every stored
  credential under the new key at boot and logs how many it moved. On a
  later restart set the override to `<new key>` alone. The override is
  never written back, so from then on it stays set; to return to the
  generated file instead, write `<new key>` into
  `secrets/data-source-encryption-key` before dropping the override, or
  core boots with only the retired key and reads no credential.

## Backups

`backup` writes the whole instance to one file: the database, the secrets
and the uploaded files.

```sh
docker compose exec -T oxynote backup > oxynote-backup.tar
```

The file holds the instance's keys, so keep it private and store a copy
away from the server.

To restore, send the backup to the running instance. This replaces
everything the instance holds now. On a new host, start a fresh instance
first, then restore into it.

```sh
docker compose exec -T oxynote restore < oxynote-backup.tar
```

- `restore` checks the whole backup and builds the new instance beside the
  running one. Then the container restarts, and its boot swaps the new
  instance in. The example compose file restarts it by itself. With
  another runtime, start it again.
- A backup that fails a check changes nothing. A backup from a newer image
  is refused, and an older one is migrated at the next boot.
- An instance that no longer starts can be restored while stopped, in a
  one-off container:

  ```sh
  docker compose stop oxynote
  docker compose run --rm -T oxynote restore --replace < oxynote-backup.tar
  docker compose up -d
  ```

  `restore` refuses a database that did not stop cleanly, even with
  `--replace`. Start and stop the instance once to clear that. If its
  database cannot start at all, remove its stale lock file first:
  `docker compose run --rm --entrypoint rm oxynote /oxynote/data/postgres/postmaster.pid`.
- With `OXYNOTE_DB_DSN` set, both commands use that database. The restore
  loads it in one transaction, at the next boot or, on a stopped instance,
  at once. The role must own the database, because `restore` replaces its
  `public` and `dbos` schemas. If the load fails, the old instance keeps
  serving. If the boot cannot reach the database, the instance does not
  start until it can, so it never serves the old data while the restore
  waits.
- With `OXYNOTE_OBJECT_STORAGE_DSN` set, both commands skip the uploaded
  files. Back up the bucket with the store's own tools.
- `OXYNOTE_AUTH_SECRET` and `OXYNOTE_DATA_SOURCE_ENCRYPTION_KEYS` are never
  written to the volume, so a backup does not hold them. Set them on the
  restored instance too.

## Security model

- Only port **8080** (Caddy) is reachable. Core, auth-realtime, and the web
  server bind the container's loopback, so their unauthenticated internal
  surfaces cannot be reached from any network — the launcher verifies this
  at boot and refuses to serve otherwise. Caddy additionally blocks the
  internal paths (`/core/api/x/*`, `/auth-realtime/api/internal/*`) at the
  front door.
- The embedded PostgreSQL listens on a unix socket inside the container and
  on no TCP port. Every connection needs the app role's generated password,
  and that role owns the product's database and nothing else, so a data
  source pointed at the socket gets nowhere.
- Keep the backing services on a private network reachable only by this
  container, and where Valkey is used enable its authentication
  (`requirepass` + a credentialed `OXYNOTE_VALKEY_DSN`).
- The image runs as a non-root user and writes only to `/oxynote/data` and
  `/tmp`, so it supports a read-only root filesystem
  (`docker run --read-only --tmpfs /tmp`, Kubernetes
  `readOnlyRootFilesystem: true`).

## Error reporting

Official images carry Sentry DSNs baked in at build time, so crashes in
self-hosted deployments can reach the Oxynote team. A DSN is a write-only
ingest address: it lets the image send events, never read them, and nothing
can be queried through it.

What an event carries is the crash itself — the error, its stack trace, the
component and release, and the route that failed. Page addresses are cut to
the route, so no host, organization or document name is sent, and neither is
the container's hostname. Every component runs with personal-data collection off, so no
cookies, request bodies or client IPs are attached, and no document content
is sent. An error message can still quote what it was working on, so treat the
reports as diagnostic data leaving your deployment, and switch them off with
`OXYNOTE_CRASH_REPORTING_DISABLED=true` if that is not acceptable. Locally
built images carry no DSNs and report nothing.

## Bundled software

The image bundles [the Caddy web server](https://github.com/caddyserver/caddy)
unmodified (Apache-2.0) and [tini](https://github.com/krallin/tini) (MIT) as
the init process. Both are downloaded at pinned versions and
checksum-verified during the image build, and both licenses ship under
`/oxynote/licenses/`. Node.js comes from the pinned Alpine base (the v24 line, with full
ICU locale data), and so does PostgreSQL 18.

The image is published for `linux/amd64` and `linux/arm64`; a pull fetches
the variant for the machine's architecture.
