BRANCH := $(shell git rev-parse --abbrev-ref HEAD)
COMMIT := $(shell git log -1 --format='%H')
DOCKER := $(shell which docker)
PACKAGES=$(shell go list ./...)
MOCKS_DIR = $(CURDIR)/tests/mocks

# don't override user values
ifeq (,$(VERSION))
  VERSION := $(shell git describe --tags 2>/dev/null)
  # if VERSION is empty, then populate it with branch's name and raw commit hash
  ifeq (,$(VERSION))
    VERSION := $(BRANCH)-$(COMMIT)
  endif
endif

# Update the ldflags with the app, client & server names
ldflags = -X github.com/cosmos/cosmos-sdk/version.Name=axmd \
	-X github.com/cosmos/cosmos-sdk/version.AppName=axmd \
	-X github.com/cosmos/cosmos-sdk/version.Version=$(VERSION) \
	-X github.com/cosmos/cosmos-sdk/version.Commit=$(COMMIT)

BUILD_FLAGS := -trimpath -ldflags '$(ldflags)'

###########
# Install #
###########
all: install

install:
	@echo "--> ensure dependencies have not been modified"
	@go mod verify
	@echo "--> installing axmd"
	@go install $(BUILD_FLAGS) -mod=readonly ./cmd/axmd

init:
	./scripts/init-testchain.sh

##################
###  Building  ###
##################
# The Go of release builds; its sha256 is that of go$(GO_RELEASE).linux-amd64.tar.gz on go.dev.
GO_RELEASE        ?= 1.26.11
GO_RELEASE_SHA256 ?= 9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec

# builds/linux_amd64/axmd, built on Debian bookworm
build-all: proto
		"$(DOCKER)" run --rm -v "$(CURDIR):/axm-node" -w /axm-node golang:$(GO_RELEASE)-bookworm \
			sh ./scripts/build-all.sh linux_amd64

# builds/linux_amd64-glibc2.31/axmd, built on Ubuntu 20.04 for it: no golang image of Go 1.26 has glibc 2.31
build-all-ff: proto
		"$(DOCKER)" run --rm -v "$(CURDIR):/axm-node" -w /axm-node \
			-e GO_VERSION=$(GO_RELEASE) -e GO_SHA256=$(GO_RELEASE_SHA256) ubuntu:20.04 \
			sh ./scripts/build-all.sh linux_amd64-glibc2.31

build: go.sum
		go build $(BUILD_FLAGS) ./cmd/axmd

go.sum: go.mod
		@echo "--> Ensure dependencies have not been modified"
		go mod verify
		go mod tidy

##################
###  Testing   ###
##################

$(MOCKS_DIR):
	mkdir -p $(MOCKS_DIR)

mocks: $(MOCKS_DIR)
	@go install go.uber.org/mock/mockgen@v0.6.0
	sh ./scripts/mockgen.sh

test:
	@go test -v -mod=readonly -tags=testing $(PACKAGES)

##################
###  Protobuf  ###
##################

protoVer=0.14.0
protoImageName=ghcr.io/cosmos/proto-builder:$(protoVer)
protoImage=$(DOCKER) run --network=host --rm -v $(CURDIR):/workspace --workdir /workspace $(protoImageName)

proto-all: proto-clean proto-format proto-gen

proto-clean:
	find x -type f -iname *.pb.go -delete
	find x -type f -iname *.pb.gw.go -delete
	find util -type f -iname *.pb.go -delete

proto-gen:
	@echo "Generating protobuf files..."
	@$(protoImage) sh ./scripts/protocgen.sh
	@go mod tidy

proto-swagger-gen:
	@echo "Generating Protobuf Swagger"
	@$(protoImage) sh ./scripts/protoc-swagger-gen.sh

proto-format:
	@$(protoImage) find ./ -name "*.proto" -exec clang-format -i {} \;

proto-lint:
	@$(protoImage) buf lint proto/ --error-format=json
