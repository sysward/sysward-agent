SHELL=/bin/bash
BUILD_NUMBER=${GITHUB_RUN_ID}
RELEASE_VERSION := $(shell date -u +%Y%m%d)$(BUILD_NUMBER)
OPENBSD_GO_TOOLCHAIN ?= go1.27.4
all: build

test:
	go test -v ./...

build: test build_agent

build_agent:
	GOTOOLCHAIN_COMPAT=$$(go env GOVERSION) python3 -I ci/release_bundle.py build $(RELEASE_VERSION)

.PHONY: build_openbsd build_macos
# Use a toolchain compatible with current OpenBSD libc. Other targets keep
# their existing toolchain and minimum supported operating system versions.
build_openbsd:
	GOTOOLCHAIN=$(OPENBSD_GO_TOOLCHAIN) GOOS=openbsd GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-s -X main.Version=$(RELEASE_VERSION)" -o sysward_openbsd_amd64
	GOTOOLCHAIN=$(OPENBSD_GO_TOOLCHAIN) GOOS=openbsd GOARCH=arm64 CGO_ENABLED=0 go build -ldflags "-s -X main.Version=$(RELEASE_VERSION)" -o sysward_openbsd_arm64

build_macos:
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -ldflags "-s -X main.Version=$(RELEASE_VERSION)" -o sysward_darwin_arm64
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-s -X main.Version=$(RELEASE_VERSION)" -o sysward_darwin_amd64

# .deb and .rpm packages and an apt and a yum repository, in dist/. Not part of
# the agent release: see packaging/README.md.
.PHONY: packages packages_test
packages:
	packaging/build.sh dist

packages_test:
	cd packaging && GOTOOLCHAIN=$(OPENBSD_GO_TOOLCHAIN) go vet ./... && GOTOOLCHAIN=$(OPENBSD_GO_TOOLCHAIN) go test -count=1 ./...

docker: docker_build docker_run

docker_build:
	docker build --tag="sysward/agent" .

docker_run:
	docker run -e BUILD_NUMBER=$$BUILD_NUMBER -v `pwd`:/go/src/bitbucket.org/sysward/sysward-agent sysward/agent

bump_version:
	ruby -e "f=File.read('version'); File.write('version', f.to_i+1); puts f.to_i+1"

bump_agent_version:
	ruby -e "f=File.read('sysward-agent.go'); v=File.read('version'); f.gsub!('return 38', 'return ' + v); File.write('sysward-agent.go', f);"

release: build_agent bump_version push

deploy:
	echo "Deploying..."
