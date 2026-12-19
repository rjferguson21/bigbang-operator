# Development

How to build, run, and test the operator locally, and how these docs are
built. Run `make help` for the full target list.

## Tooling

Use **Helm 4.3.1**, the version pinned in the test and release workflows. Helm 4
is the supported baseline for local development and release publishing.
The `azure/setup-helm@v4` action version identifies the action, not the Helm CLI.
Keep its `version` inputs aligned in `helm.yml` and `image.yml`.

## Repository layout

| Path | What lives there |
|---|---|
| `api/v1alpha1/` | The `Package` API types. `zz_generated.types.go` is generated from bb-common's `values.schema.json` |
| `pkg/generator/` | Pure function from a Package spec to the desired objects, with golden-file tests |
| `internal/controller/` | The reconciler: apply, prune, status, events, metrics |
| `chart/` | The Helm chart; its CRD is mirrored from `config/crd/bases` |
| `config/` | Kustomize bases and sample Packages |
| `test/e2e/` | Kind-based e2e suite and the live-cluster smoke scripts |
| `test/integration/` | The Helm 4 chart validation harness |
| `docs/`, `mkdocs.yml` | This site |
| `plan/` | Design history |

## Run the operator

=== "Out of cluster (fastest)"

    The manager runs on your machine against the current kubeconfig
    context. Best for iterating on reconcile logic.

    ```sh
    make install         # apply the Package CRD
    make run             # run the manager locally
    kubectl apply -f config/samples/
    ```

    !!! note
        Outside a pod `POD_NAMESPACE` is unset, so the
        [global configuration](global-config.md) watch is disabled. Export
        `POD_NAMESPACE` before `make run` to exercise shared definitions.

=== "In a Big Bang k3d cluster"

    Builds the image, imports it into k3d, and installs the chart — the
    closest thing to a real deployment.

    ```sh
    make dev-bbcluster   # k3d + Big Bang (Istio + Kyverno, core apps disabled)
    make dev-deploy      # build, import, sync CRD, helm upgrade
    make dev-logs        # tail the operator
    make dev-undeploy    # tear it down
    ```

    `dev-bbcluster` depends on a local Big Bang checkout and taskfile;
    override `BB_DIR` and `BB_TASKFILE` to match your machine.
    `make dev-deploy` explicitly waits for the operator rollout.

## Test

| Command | What it runs | Needs a cluster |
|---|---|---|
| `make test` | Generator golden tests and the envtest reconciler suite | No |
| `make lint` | golangci-lint | No |
| `make test-e2e` | The e2e suite in a throwaway Kind cluster | Kind |
| `make test-helm` | Chart lint, OCI publish round-trip, and install/upgrade/rollback/uninstall in a disposable k3d cluster — see [Chart validation](#chart-validation) | Creates its own |
| `make bb-smoke` | Reconciler scenarios against a live cluster (after `make dev-deploy`) | Yes |
| `make podinfo-smoke` | Deploys upstream podinfo with a Package shaped after Big Bang's podinfo values; uses Helm's readiness wait, then checks Package readiness separately | Yes |

### Golden files

Generator tests render each spec in `pkg/generator/testdata/inputs/` and
compare the result to the matching file in `testdata/golden/`. After an
intentional change to generated output, rewrite the goldens and review the
diff:

```sh
UPDATE_GOLDEN=1 go test ./pkg/generator/
git diff pkg/generator/testdata/golden
```

To cover a new behavior, add an input file and generate its golden the same
way.

## Chart validation

The Helm 4 workflow runs the same `make test-helm` target used locally. It
requires Docker, k3d 5.8.3, kubectl, curl, and Helm 4.3.1; allow enough memory
for a two-node k3d cluster, Istio CRDs, and a Docker image build. It:

- Lints the chart and renders the operator chart.
- Packages the chart, pushes it to a temporary OCI registry, pulls it back,
  and checks archive bytes and operator rendering.
- Installs the packaged operator, upgrades to two replicas, rolls back to one,
  and uninstalls it using `--wait=watcher`.
- Verifies persistent Package policies reconcile, survive operator upgrades and
  rollback, and are garbage-collected when the operator chart's CRD is uninstalled.

The harness creates its own kubeconfig and removes its cluster, registry, and
image on exit. It does not deploy to the current cluster. Test registry publishing
uses the same `<owner>/charts/<chart-name>:<version>` layout as release publishing;
HTTP is enabled only for that loopback registry. Production releases still use
GHCR authentication and TLS at:

- `oci://ghcr.io/rjferguson21/charts/bigbang-operator`

The test does not publish production versions or require registry credentials.
The release workflow packages the operator chart with the release version and publishes
only on version tags. See [installation](installation.md#moving-from-helm-3) for
CLI migration considerations. Hook networking is managed outside the operator.

## Changing the API

After editing the types in `api/v1alpha1/`:

```sh
make manifests generate   # CRD, RBAC, deepcopy
make chart-sync           # mirror the CRD into chart/templates/crds
```

CI fails if the generated files are out of date. `make schema-to-go`
regenerates `zz_generated.types.go` from bb-common's schema.

## Docs

The site is built with [MkDocs](https://www.mkdocs.org/) and the
[Material](https://squidfunk.github.io/mkdocs-material/) theme. Pages are
Markdown files in `docs/`; the navigation is defined in `mkdocs.yml`.

```sh
make docs-serve   # live-reloading preview at http://127.0.0.1:8000
make docs-build   # the strict build CI runs
```

Both targets create a Python virtualenv under `bin/` from
`docs/requirements.txt`, so only `python3` is required.

When adding a page, add it to `nav` in `mkdocs.yml` — the strict build fails
on pages missing from the navigation, broken links, and bad anchors.

## Continuous integration

| Workflow | Runs on | Does |
|---|---|---|
| Tests | Code changes | `make test`, generated-file check, build |
| Lint | Code changes | golangci-lint |
| E2E Tests | Code changes | `make test-e2e` |
| Helm 4 | Code changes | `make test-helm` |
| Release | Code changes on `main`, and version tags | Builds and pushes the image; publishes the chart on tags |
| Docs | Docs changes | Strict site build; deploys to GitHub Pages from `main` |
| Auto Tag | `chart/Chart.yaml` changes on `main` | Tags `v<version>` and triggers Release |

A change that only touches `docs/`, `plan/`, `mkdocs.yml`, or Markdown files
skips the code workflows and runs Docs alone.

## Releasing

Bump `version` in `chart/Chart.yaml` and add a `CHANGELOG.md` entry. When
that lands on `main`, Auto Tag creates the matching `v<version>` tag and
Release publishes the image and chart for it.
