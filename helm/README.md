# oxynote

The official chart for [Oxynote](https://github.com/oxynote/oxynote). It
runs the all-in-one image `ghcr.io/oxynote/oxynote` as one pod with a
persistent volume. The image's
[README](https://github.com/oxynote/oxynote/blob/main/docker/prod/README.md)
documents every `OXYNOTE_*` variable.

## Prerequisites

- Kubernetes 1.29 or later, and Helm 3.22 or 4
- a default StorageClass, or an existing PVC
- an Ingress controller or a Gateway, to serve a real domain

## Install

```sh
helm install oxynote oci://ghcr.io/oxynote/helm/oxynote \
  --namespace oxynote --create-namespace \
  --set publicUrl=https://docs.example.com
```

The commands in this README assume the release `oxynote` in the namespace
`oxynote`. `publicUrl` is required. It is the address users open, and the
app builds its links and cookies from it. To try the chart without a
domain, set it to `http://localhost:8080` and run the `port-forward`
command the install prints.

## Verifying the chart

Each release is signed in its release workflow. Check it before you install:

```sh
cosign verify ghcr.io/oxynote/helm/oxynote:1.2.3 \
  --certificate-identity-regexp '^https://github.com/oxynote/oxynote/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Configuration

Non-secret settings go in `env`, and secret ones in a Secret named by
`envFromSecret`. Create the Secret before you install.

```yaml
publicUrl: https://docs.example.com
env:
  OXYNOTE_EMAIL_FROM_ADDRESS: docs@example.com
envFromSecret: oxynote-secrets
```

```sh
kubectl --namespace oxynote create secret generic oxynote-secrets \
  --from-literal=OXYNOTE_SMTP_DSN='smtp://user:password@mail.example.com:587'
```

When a Secret's key names are not yours to choose, such as a database
operator's, map one key with `extraEnv`:

```yaml
extraEnv:
  - name: OXYNOTE_DB_DSN
    valueFrom:
      secretKeyRef: {name: oxynote-db-app, key: uri}
```

A change to a Secret reaches the pod after
`kubectl --namespace oxynote rollout restart statefulset/oxynote`.

The GitHub App's private key is a file. Put it in a Secret under the key
`private-key.pem` and name that Secret in `githubAppSecret`. Mount any
other file, such as a private CA for `OXYNOTE_SOCIAL_LOGIN_OIDC_CA_CERTS`,
with `extraVolumes` and `extraVolumeMounts`.

While `OXYNOTE_MAX_ORGANIZATIONS` is `1`, the default, the first boot
creates the admin `admin@example.com` with the password
`oxynote-admin-1234`. Change it right away.

## Exposing it

Turn on `ingress` or `httpRoute`. Both send every path to the one Service.

```yaml
httpRoute:
  enabled: true
  parentRefs:
    - name: public
      namespace: gateways
  hostnames:
    - docs.example.com
```

Realtime editing uses a websocket on `/auth-realtime/hocuspocus`, so the
controller must pass websocket upgrades on. Files up to 25 MB can be
uploaded, and a Markdown import up to 100 MB, so allow request bodies of
at least 101 MB. Some controllers default to 1 MB.

Oxynote does not rate-limit requests. Limit sign-in attempts at the
controller, on `/api/auth/sign-in/`, `/api/auth/sign-up/`,
`/auth-realtime/api/auth/sign-in/` and `/auth-realtime/api/auth/sign-up/`.

## OpenShift and OKD

The chart runs under the default `restricted-v2` SCC of OpenShift and OKD.
There the pod sets no uid, gid or fsGroup, and the SCC assigns the uid and
fsGroup from the namespace's range. The chart finds either platform through
the `security.openshift.io/v1` API. A render without a cluster, such as
`helm template`, needs `--api-versions security.openshift.io/v1`.

Both turn an Ingress into a Route. For TLS at the router, add the
annotation `route.openshift.io/termination: edge` to the Ingress.

## Upgrading

The chart version is the image version, so chart 1.2.3 runs image 1.2.3.
The pod keeps its state on one volume, so the chart runs one pod and an
upgrade has a short outage. If an upgrade never becomes ready,
`helm rollback` alone does not replace the broken pod. Delete it with
`kubectl --namespace oxynote delete pod oxynote-0`.

## Backups

`backup` writes the whole instance to one file: the database, the secrets
and the uploaded files.

```sh
kubectl --namespace oxynote exec statefulset/oxynote -- backup > oxynote-backup.tar
```

The file holds the instance's keys, so keep it private and store a copy
away from the cluster.

To restore, send the backup to the running pod. This replaces everything
the instance holds now. On a new cluster, install the chart first, then
restore into it.

```sh
kubectl --namespace oxynote exec -i statefulset/oxynote -- restore < oxynote-backup.tar
```

- `restore` checks the whole backup and builds the new instance beside the
  running one. Then the container restarts, and its boot swaps the new
  instance in.
- A backup that fails a check changes nothing. A backup from a newer image
  is refused, and an older one is migrated at the next boot.
- A restore needs a running pod. If the pod no longer starts, uninstall
  the release, delete its PVC, install it again, and restore into the new
  pod.
- With `OXYNOTE_DB_DSN` set, both commands use that database. The restore
  loads it in one transaction at the next boot. The role must own the
  database, because `restore` replaces its `public` and `dbos` schemas. If
  the load fails, the old instance keeps serving. If the boot cannot reach
  the database, the pod does not start until it can, so it never serves
  the old data while the restore waits.
- With `OXYNOTE_OBJECT_STORAGE_DSN` set, both commands skip the uploaded
  files. Back up the bucket with the store's own tools.
- The backup does not hold the Secrets the chart only reads, such as
  `envFromSecret` and `githubAppSecret`. Back them up separately, and give
  them to the restored release.

## Uninstalling

`helm uninstall` keeps the PVC. Delete it by hand to remove the data.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| image.repository | string | `"ghcr.io/oxynote/oxynote"` |  |
| image.tag | string | `""` | Empty means the chart's appVersion. |
| image.digest | string | `""` | Image digest (`sha256:...`). When set, it is used instead of the tag. |
| image.pullPolicy | string | `"IfNotPresent"` |  |
| imagePullSecrets | list | `[]` | Secrets for pulling the image from a private registry or mirror, such as `[{name: regcred}]`. |
| publicUrl | string | required | The origin users open Oxynote at, with no path, such as `https://docs.example.com`. It becomes `OXYNOTE_PUBLIC_URL`. For a port-forward, use `http://localhost:8080`. |
| env | object | `{}` | Non-secret `OXYNOTE_*` variables, as the image's README lists them. A name the image does not know fails the install. Values are strings, so quote numbers and booleans. Secret ones go in `envFromSecret`. |
| envFromSecret | string | `""` | Name of an existing Secret with the secret `OXYNOTE_*` variables, such as `OXYNOTE_SMTP_DSN`. Each key becomes a variable. |
| extraEnv | list | `[]` | `OXYNOTE_*` variables read with `valueFrom`, for a Secret whose key names you do not choose, such as a database operator's `uri`. |
| githubAppSecret | string | `""` | Name of a Secret that holds the GitHub App's private key under the key `private-key.pem`. |
| persistence.existingClaim | string | `""` | Name of an existing PVC to use. The chart then creates none. |
| persistence.size | string | `"10Gi"` | Size of the PVC the chart creates. |
| persistence.storageClass | string | `""` | Storage class of the PVC. Empty means the cluster default. |
| persistence.annotations | object | `{}` | Extra annotations on the PVC the chart creates. |
| service.type | string | `"ClusterIP"` |  |
| service.port | int | `8080` |  |
| service.annotations | object | `{}` |  |
| ingress.enabled | bool | `false` |  |
| ingress.className | string | `""` |  |
| ingress.annotations | object | `{}` |  |
| ingress.hosts | list | `[]` | Hosts the Ingress serves. Each one routes every path to Oxynote. |
| ingress.tls | list | `[]` | TLS entries as in the Ingress spec: `secretName` and `hosts`. |
| httpRoute.enabled | bool | `false` |  |
| httpRoute.parentRefs | list | `[]` | Gateways to attach to. Required when enabled. |
| httpRoute.hostnames | list | `[]` |  |
| httpRoute.annotations | object | `{}` |  |
| resources | object | `{}` | Set at least `requests.memory`, since the pod runs Postgres. |
| serviceAccount.create | bool | `true` |  |
| serviceAccount.name | string | `""` | Empty means the release's full name when created, and `default` otherwise. |
| serviceAccount.annotations | object | `{}` |  |
| extraVolumes | list | `[]` | Extra volumes for the pod, such as a ConfigMap with a CA file. |
| extraVolumeMounts | list | `[]` |  |
| nodeSelector | object | `{}` |  |
| tolerations | list | `[]` |  |
| affinity | object | `{}` |  |
| dnsPolicy | string | `""` | DNS policy for the pod. Empty leaves the Kubernetes default, `ClusterFirst`. |
| dnsConfig | object | `{}` | Pod DNS config. `options` is a list of `name`/`value` entries, such as `name: ndots` with `value: "2"`. |
| podAnnotations | object | `{}` |  |
| podLabels | object | `{}` |  |
