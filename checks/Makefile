IMAGE_LITE      ?= oui-check-generic:local
IMAGE_FULL      ?= oui-check-generic:full
IMAGE_GO        ?= oui-check-go:local
IMAGE_NODE      ?= oui-check-node:local
IMAGE_PYTHON_UV ?= oui-check-python-uv:local
RUNTIME         ?= docker

.PHONY: build test image-lite image-full image-go image-node image-python-uv images doctor clean

build:
	go build -trimpath -o bin/oui-check ./cmd/oui-check

test:
	go test -race -v ./...

image-lite:
	$(RUNTIME) build -f images/generic/Dockerfile --target lite -t $(IMAGE_LITE) .

image-full:
	$(RUNTIME) build -f images/generic/Dockerfile --target generic -t $(IMAGE_FULL) .

image-go:
	$(RUNTIME) build -f images/go/Dockerfile -t $(IMAGE_GO) .

image-node:
	$(RUNTIME) build -f images/node/Dockerfile -t $(IMAGE_NODE) .

image-python-uv:
	$(RUNTIME) build -f images/python-uv/Dockerfile -t $(IMAGE_PYTHON_UV) .

images: image-lite image-go image-node image-python-uv

doctor: build
	./bin/oui-check doctor

clean:
	rm -rf bin
