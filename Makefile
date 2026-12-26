CONTROLLER_GEN = go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.20.1

.PHONY: generate test
generate:
	$(CONTROLLER_GEN) object paths=./api/...
	$(CONTROLLER_GEN) crd paths=./api/... output:crd:dir=config/crd/bases
	mkdir -p charts/restora/crds
	cp config/crd/bases/*.yaml charts/restora/crds/

test:
	go test ./...

.PHONY: integration
integration: generate
	KUBEBUILDER_ASSETS="$$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3 use -p path 1.35.0)" go test -count=1 -tags=integration ./api/...

ARCH ?= $(shell go env GOARCH)
PG ?= 17
TAG ?= dev
VERSION ?= 0.3.0
.PHONY: build images linux-binaries
build:
	go build -o bin/restora ./cmd/restora
	go build -o bin/operator ./cmd/operator
	go build -o bin/runner ./cmd/runner

linux-binaries:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -ldflags "-X github.com/madonnaz/restora/internal/version.Version=$(VERSION)" -o bin/linux/$(ARCH)/ ./cmd/operator ./cmd/runner

images: linux-binaries
	docker build --platform linux/$(ARCH) -f images/operator.Dockerfile -t restora-operator:$(TAG) bin/linux
	docker build --platform linux/$(ARCH) -f images/runner.Dockerfile --build-arg PG=$(PG) -t restora-runner:$(PG)-$(TAG) bin/linux

.PHONY: check e2e-kind e2e-standalone
check: integration
	go test ./...
	go vet -tags=integration ./...
	sh charts/restora/template_test.sh
	bash images/publish_test.sh
	bash release/test.sh

e2e-kind:
	bash test/kind/run.sh

e2e-standalone: images
	RESTORA_TEST_PG=$(PG) RESTORA_TEST_RUNNER=restora-runner:$(PG)-$(TAG) bash test/standalone/run.sh

.PHONY: percona-image e2e-percona
percona-image: linux-binaries
	docker build --platform linux/$(ARCH) -f images/percona.Dockerfile -t restora-percona:dev bin/linux

e2e-percona: percona-image
	bash test/percona/run.sh

.PHONY: test-monitoring
test-monitoring:
	bash test/monitoring/run.sh

.PHONY: test-upgrade
test-upgrade: generate
	@set -eu; fixtures=$$(mktemp -d); trap 'rm -rf "$$fixtures"' EXIT; \
	git archive -o "$$fixtures/v02.tar" refs/tags/v0.2.0 config/crd/bases examples/existing-postgres.yaml; \
	tar -xf "$$fixtures/v02.tar" -C "$$fixtures"; \
	export RESTORA_V02_FIXTURES="$$(cd "$$fixtures" && pwd)"; \
	KUBEBUILDER_ASSETS="$$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3 use -p path 1.35.0)" \
	go test -count=1 -tags=integration -run '^TestUpgradeFromV02$$' -v ./api/v1alpha1

.PHONY: test-failures
test-failures:
	mkdir -p bin/failure-lab
	RESTORA_LAB_PARENT="$(CURDIR)/bin/failure-lab" $(MAKE) e2e-standalone PG=17
	$(MAKE) e2e-kind
