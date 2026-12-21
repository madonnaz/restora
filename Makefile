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

PG ?= 17
TAG ?= dev
.PHONY: build images
build:
	go build -o bin/restora ./cmd/restora
	go build -o bin/operator ./cmd/operator
	go build -o bin/runner ./cmd/runner

images:
	CGO_ENABLED=0 GOOS=linux go build -o bin/linux/operator ./cmd/operator
	CGO_ENABLED=0 GOOS=linux go build -o bin/linux/runner ./cmd/runner
	docker build -f images/operator.Dockerfile -t restora-operator:$(TAG) bin/linux
	docker build -f images/runner.Dockerfile --build-arg PG=$(PG) -t restora-runner:$(PG)-$(TAG) bin/linux

.PHONY: check e2e-kind e2e-standalone
check: integration
	go test ./...
	go vet -tags=integration ./...
	sh charts/restora/template_test.sh

e2e-kind:
	bash test/kind/run.sh

e2e-standalone: images
	RESTORA_TEST_PG=$(PG) RESTORA_TEST_RUNNER=restora-runner:$(PG)-$(TAG) bash test/standalone/run.sh
