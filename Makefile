# Image URL to use all building/pushing image targets
IMG ?= controller:latest

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: schema-to-go
schema-to-go: go-jsonschema ## Regenerate api/v1alpha1/zz_generated.types.go from bb-common's values.schema.json.
	./hack/schema-to-go.sh

.PHONY: chart-sync
chart-sync: manifests ## Mirror config/crd/bases into chart/templates/crds.
	./hack/chart-sync.sh

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt" paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile cover.out

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= bigbang-operator-test-e2e

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) ;; \
	esac

.PHONY: test-e2e
test-e2e: setup-test-e2e manifests generate fmt vet ## Run the e2e tests. Expected an isolated environment using Kind.
	KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e ./test/e2e/ -v -ginkgo.v
	$(MAKE) cleanup-test-e2e

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

.PHONY: test-helm
test-helm: ## Validate Helm 4 charts, OCI publishing, and lifecycles in a disposable k3d cluster.
	./test/integration/helm4.sh

.PHONY: bb-smoke
bb-smoke: ## Run the Big Bang reconciler smoke test against the current cluster (requires `make dev-deploy`).
	./test/e2e/bb_smoke.sh

.PHONY: podinfo-smoke
podinfo-smoke: ## Deploy the upstream podinfo chart + a Package CR shaped after BB's podinfo values, then assert.
	./test/e2e/podinfo_smoke.sh

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

##@ Docs

# LOCALBIN is defined under Dependencies below; targets expand immediately,
# so spell the path out here.
DOCS_VENV ?= $(shell pwd)/bin/docs-venv
MKDOCS    ?= $(DOCS_VENV)/bin/mkdocs

$(MKDOCS): docs/requirements.txt
	python3 -m venv "$(DOCS_VENV)"
	"$(DOCS_VENV)/bin/pip" install --quiet -r docs/requirements.txt
	@touch "$(MKDOCS)"

.PHONY: docs-serve
docs-serve: $(MKDOCS) ## Preview the docs site with live reload at http://127.0.0.1:8000.
	"$(MKDOCS)" serve

.PHONY: docs-build
docs-build: $(MKDOCS) ## Build the docs site into site/ (strict, same as CI).
	"$(MKDOCS)" build --strict

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager cmd/main.go

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/main.go

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	# The Dockerfile already pins its builder stage to $${BUILDPLATFORM}, so it
	# cross-compiles as-is.
	- $(CONTAINER_TOOL) buildx create --name bigbang-operator-builder
	$(CONTAINER_TOOL) buildx use bigbang-operator-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${IMG} .
	- $(CONTAINER_TOOL) buildx rm bigbang-operator-builder

.PHONY: build-installer
build-installer: manifests generate kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Local development (k3d + helm chart)

# Inner loop:
#   make install            # apply CRD to current-context cluster
#   make run                # run manager out-of-cluster (~2s reload)
#   kubectl apply -f config/samples/
#
# Full-cluster validation:
#   make dev-bbcluster      # bbtask default DISABLE_CORE=true (k3d + Big Bang)
#   make dev-deploy         # build image, import to k3d, install chart + polex
#   kubectl apply -f config/samples/
#   make dev-undeploy       # tear it all down

DEV_IMG          ?= bigbang-operator:dev
DEV_K3D_CLUSTER  ?= bb-helm
DEV_NAMESPACE    ?= bigbang-operator
DEV_RELEASE      ?= bigbang-operator
DEV_POLEX        ?= hack/local-dev/policy-exception.yaml
BB_TASKFILE      ?= /home/rob/bb/taskfiles/Taskfile.yml
BB_DIR           ?= /home/rob/bb/bigbang

.PHONY: dev-cluster
dev-cluster: ## Print the kubectl context we'd deploy into.
	@echo "kubectl context: $$($(KUBECTL) config current-context)"
	@echo "k3d cluster:     $(DEV_K3D_CLUSTER)"
	@echo "image:           $(DEV_IMG)"
	@echo "namespace:       $(DEV_NAMESPACE)"

.PHONY: dev-bbcluster
dev-bbcluster: ## Create a k3d cluster with Big Bang installed (Istio + Kyverno, core apps disabled).
	# Run from $(BB_DIR) so the taskfile's PACKAGE_PATH lookup (which matches
	# the cwd's git origin against bigbang/chart/values.yaml) resolves cleanly.
	cd $(BB_DIR) && task -t $(BB_TASKFILE) default DISABLE_CORE=true

.PHONY: dev-image
dev-image: ## Build the operator image and import it into the k3d cluster.
	IMG=$(DEV_IMG) $(MAKE) docker-build
	k3d image import $(DEV_IMG) -c $(DEV_K3D_CLUSTER)

.PHONY: dev-polex
dev-polex: ## Apply the Kyverno PolicyException so dev images can run.
	$(KUBECTL) apply -f $(DEV_POLEX)

.PHONY: dev-deploy
dev-deploy: dev-image chart-sync dev-polex ## Build, import, sync CRD, helm upgrade.
	$(KUBECTL) create namespace $(DEV_NAMESPACE) --dry-run=client -o yaml | $(KUBECTL) apply -f -
	helm upgrade --install $(DEV_RELEASE) ./chart \
		-n $(DEV_NAMESPACE) \
		--set image.repository=$(firstword $(subst :, ,$(DEV_IMG))) \
		--set image.tag=$(lastword $(subst :, ,$(DEV_IMG))) \
		--set image.pullPolicy=IfNotPresent \
		--set metrics.bindAddress=":8080" \
		--set metrics.secure=false
	# Rebuilt image has a new SHA but the same tag, so Helm sees no diff and
	# leaves the pod running the cached image. Force the rollout.
	$(KUBECTL) -n $(DEV_NAMESPACE) rollout restart deploy/$(DEV_RELEASE)-bigbang-operator
	$(KUBECTL) -n $(DEV_NAMESPACE) rollout status deploy/$(DEV_RELEASE)-bigbang-operator --timeout=120s

.PHONY: dev-logs
dev-logs: ## Tail operator logs.
	$(KUBECTL) -n $(DEV_NAMESPACE) logs -f deploy/$(DEV_RELEASE)-bigbang-operator

.PHONY: dev-undeploy
dev-undeploy: ## Uninstall the chart, remove the PolicyException, and delete the namespace.
	-helm uninstall $(DEV_RELEASE) -n $(DEV_NAMESPACE)
	-$(KUBECTL) delete -f $(DEV_POLEX) --ignore-not-found
	-$(KUBECTL) delete namespace $(DEV_NAMESPACE) --ignore-not-found

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint

## Tool Versions
KUSTOMIZE_VERSION ?= v5.7.1
CONTROLLER_TOOLS_VERSION ?= v0.19.0

#ENVTEST_VERSION is the version of controller-runtime release branch to fetch the envtest setup script (i.e. release-0.20)
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?([0-9]+)\.([0-9]+).*/release-\1.\2/')

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.5.0
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

GO_JSONSCHEMA ?= $(LOCALBIN)/go-jsonschema
GO_JSONSCHEMA_VERSION ?= v0.23.1
.PHONY: go-jsonschema
go-jsonschema: $(GO_JSONSCHEMA) ## Download go-jsonschema locally if necessary.
$(GO_JSONSCHEMA): $(LOCALBIN)
	$(call go-install-tool,$(GO_JSONSCHEMA),github.com/atombender/go-jsonschema,$(GO_JSONSCHEMA_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef
