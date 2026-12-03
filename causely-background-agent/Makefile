# The hermes variant's image (hermes/Dockerfile, built from this directory).
IMAGE ?= docker.io/causelyai/causely-hermes-harness
TAG ?= 0.1.0
# The opencode variant's image (opencode/Dockerfile, built from this directory).
OPENCODE_IMAGE ?= docker.io/causelyai/causely-opencode-harness
# The causely-investigation skill for the built-in harness variants
# (skills.Dockerfile). Pin its digest in deploy/kagent/{claude,codex,adk}/agent.yaml.
SKILLS_IMAGE ?= docker.io/causelyai/causely-investigator-skills
# Platforms published by `make push` (one multi-arch image index).
PLATFORMS ?= linux/amd64,linux/arm64

.PHONY: test
test:
	go test ./...
	go vet ./...

# Local image for this machine's platform, loaded into Docker.
.PHONY: build
build: test
	docker buildx build -f hermes/Dockerfile --load --build-arg VERSION=$(TAG) -t $(IMAGE):$(TAG) .

# Build every platform in PLATFORMS without loading or pushing (a CI check).
.PHONY: build-all
build-all: test
	docker buildx build -f hermes/Dockerfile --platform $(PLATFORMS) --build-arg VERSION=$(TAG) -t $(IMAGE):$(TAG) .

.PHONY: push
push: test
	docker buildx build -f hermes/Dockerfile --platform $(PLATFORMS) --push --build-arg VERSION=$(TAG) -t $(IMAGE):$(TAG) .

# The opencode variant: local image for this machine's platform, and a
# multi-arch push.
.PHONY: build-opencode
build-opencode: test
	docker buildx build -f opencode/Dockerfile --load --build-arg VERSION=$(TAG) -t $(OPENCODE_IMAGE):$(TAG) .

.PHONY: push-opencode
push-opencode: test
	docker buildx build -f opencode/Dockerfile --platform $(PLATFORMS) --push --build-arg VERSION=$(TAG) -t $(OPENCODE_IMAGE):$(TAG) .

.PHONY: push-skills
push-skills: test
	docker buildx build --platform $(PLATFORMS) --push -f skills.Dockerfile -t $(SKILLS_IMAGE):$(TAG) .

# Render every deploy/kagent variant with kustomize (kubectl kustomize).
.PHONY: manifests
manifests:
	@for v in hermes opencode claude codex adk; do kubectl kustomize deploy/kagent/$$v > /dev/null && echo "deploy/kagent/$$v ok" || exit 1; done
