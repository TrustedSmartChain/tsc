#!/usr/bin/make -f

PACKAGES_SIMTEST=$(shell go list ./... | grep '/simulation')
VERSION := $(shell echo $(shell git describe --tags) | sed 's/^v//')
COMMIT := $(shell git log -1 --format='%H')
LEDGER_ENABLED ?= true
SDK_PACK := $(shell go list -m github.com/cosmos/cosmos-sdk | sed  's/ /\@/g')
BINDIR ?= $(GOPATH)/bin
SIMAPP = ./app

# for dockerized protobuf tools
DOCKER := $(shell which docker)
HTTPS_GIT := github.com/TrustedSmartChain/tsc/v4.git

export GO111MODULE = on

# don't override user values
ifeq (,$(VERSION))
  VERSION := $(shell git describe --tags --always)
  # if VERSION is empty, then populate it with branch's name and raw commit hash
  ifeq (,$(VERSION))
    VERSION := $(BRANCH)-$(COMMIT)
  endif
endif

# process build tags

build_tags = netgo
ifeq ($(LEDGER_ENABLED),true)
  ifeq ($(OS),Windows_NT)
    GCCEXE = $(shell where gcc.exe 2> NUL)
    ifeq ($(GCCEXE),)
      $(error gcc.exe not installed for ledger support, please install or set LEDGER_ENABLED=false)
    else
      build_tags += ledger
    endif
  else
    UNAME_S = $(shell uname -s)
    ifeq ($(UNAME_S),OpenBSD)
      $(warning OpenBSD detected, disabling ledger support (https://github.com/cosmos/cosmos-sdk/issues/1988))
    else
      GCC = $(shell command -v gcc 2> /dev/null)
      ifeq ($(GCC),)
        $(error gcc not installed for ledger support, please install or set LEDGER_ENABLED=false)
      else
        build_tags += ledger
      endif
    endif
  endif
endif

ifeq ($(WITH_CLEVELDB),yes)
  build_tags += gcc
endif
build_tags += $(BUILD_TAGS)
build_tags := $(strip $(build_tags))

whitespace :=
empty = $(whitespace) $(whitespace)
comma := ,
build_tags_comma_sep := $(subst $(empty),$(comma),$(build_tags))

# process linker flags

# flags '-s -w' resolves an issue with xcode 16 and signing of go binaries
# ref: https://github.com/golang/go/issues/63997
# flag '-checklinkname=0' resolves sonic issue with Go 1.24.0
# ref: https://github.com/golang/go/issues/71672
ldflags = -X github.com/cosmos/cosmos-sdk/version.Name=trustedsmartchain \
		  -X github.com/cosmos/cosmos-sdk/version.AppName=tscd \
		  -X github.com/cosmos/cosmos-sdk/version.Version=$(VERSION) \
		  -X github.com/cosmos/cosmos-sdk/version.Commit=$(COMMIT) \
		  -X "github.com/cosmos/cosmos-sdk/version.BuildTags=$(build_tags_comma_sep)" \
		  -s -w -checklinkname=0

ifeq ($(WITH_CLEVELDB),yes)
  ldflags += -X github.com/cosmos/cosmos-sdk/types.DBBackend=cleveldb
endif
ifeq ($(LINK_STATICALLY),true)
	ldflags += -linkmode=external -extldflags "-Wl,-z,muldefs -static"
endif
# The distro values of a chain not in the first-date table
# (app/distro_first_dates.go), compiled in by build and install. None of them
# applies to mainnet or testnet.
#   DISTRO_LOCAL_FIRST_DATE (YYYY-MM-DD, UTC): the distro first date
#     (app.DistroLocalFirstDate). Unset, such a chain starts on its genesis
#     day. For the v4.3 upgrade it is the upgrade day or a later day, or an
#     earlier day with DISTRO_LOCAL_SNAPSHOT_HEIGHTS, and never before
#     2026-07-04, when algorithm version 2 takes effect. The upgrade mints
#     TSC's schedule through the day before it.
#   DISTRO_LOCAL_SNAPSHOT_HEIGHTS (comma-separated block heights): one
#     snapshot height for each date from the first date through the day
#     before the v4.3 upgrade day, in date order
#     (app.DistroLocalSnapshotHeights); the upgrade block opens those dates
#     for voting.
#   DISTRO_LOCAL_PARAMS (comma-separated key=duration): timing params the
#     v4.3 upgrade writes in place of the launch values, from
#     approval.voting_period, approval.min_interval, approval.tally_interval,
#     finalization.challenge_period and finalization.min_interval
#     (app.DistroLocalParams), e.g. approval.voting_period=1h.
#   DISTRO_LOCAL_SUPPLY (comma-separated key=value): the distro supply check
#     (app.DistroLocalSupply), off when unset. check=true,base=N turns it on
#     with base N, the aTSC supply the schedule does not count, a plain
#     whole number (e.g. check=true,base=0); check=false is the same as
#     unset. Mainnet's check is on with base 0 and testnet's off, in the
#     table. The node refuses to start on a value it cannot read.
# The v4.3 upgrade refuses values it cannot use, before it changes any state.
# (DISTRO_LOCAL_SUPPLY is read when the node starts, and a bad one stops it.)
ifneq ($(strip $(DISTRO_LOCAL_FIRST_DATE)),)
  ldflags += -X github.com/TrustedSmartChain/tsc/v4/app.DistroLocalFirstDate=$(DISTRO_LOCAL_FIRST_DATE)
endif
ifneq ($(strip $(DISTRO_LOCAL_SNAPSHOT_HEIGHTS)),)
  ldflags += -X github.com/TrustedSmartChain/tsc/v4/app.DistroLocalSnapshotHeights=$(DISTRO_LOCAL_SNAPSHOT_HEIGHTS)
endif
ifneq ($(strip $(DISTRO_LOCAL_PARAMS)),)
  ldflags += -X github.com/TrustedSmartChain/tsc/v4/app.DistroLocalParams=$(DISTRO_LOCAL_PARAMS)
endif
ifneq ($(strip $(DISTRO_LOCAL_SUPPLY)),)
  ldflags += -X github.com/TrustedSmartChain/tsc/v4/app.DistroLocalSupply=$(DISTRO_LOCAL_SUPPLY)
endif
ldflags += $(LDFLAGS)
ldflags := $(strip $(ldflags))

BUILD_FLAGS := -tags "$(build_tags_comma_sep)" -ldflags '$(ldflags)' -trimpath

# The below include contains the tools and runsim targets.
include contrib/devtools/Makefile

all: install lint test

build: go.sum
ifeq ($(OS),Windows_NT)
	$(error tscd server not supported on Windows. Use "make build-windows-client" for client)
	exit 1
else
	go build -mod=readonly $(BUILD_FLAGS) -o build/tscd ./cmd/tscd
endif

# Builds the release linux binary through the Dockerfile. A host cross-compile
# cannot work here: GOOS=linux disables cgo, and libsecp256k1 (cosmos/evm) is
# cgo-only.
#
# Pinned to amd64 to match the release artifact regardless of host; on an arm64
# host that build runs emulated and is slow. Override for a native local build:
#   make build-linux TARGET_PLATFORM=linux/arm64
build-linux: TARGET_PLATFORM ?= linux/amd64
build-linux:
	@test -n "$(DOCKER)" || { echo "docker not found, required to build the static linux binary"; exit 1; }
	$(DOCKER) build --platform $(TARGET_PLATFORM) --build-arg VERSION="$(VERSION)" -t tscd-build .
	@mkdir -p build
	cid=$$($(DOCKER) create --platform $(TARGET_PLATFORM) tscd-build); \
	  $(DOCKER) cp "$$cid":/usr/bin/tscd build/tscd-linux; \
	  $(DOCKER) rm "$$cid"
	@file build/tscd-linux | grep -q "statically linked"
	@echo "✅ build/tscd-linux (static)"

build-windows-client: go.sum
	GOOS=windows GOARCH=amd64 go build -mod=readonly $(BUILD_FLAGS) -o build/tscd.exe ./cmd/tscd

build-contract-tests-hooks:
ifeq ($(OS),Windows_NT)
	go build -mod=readonly $(BUILD_FLAGS) -o build/contract_tests.exe ./cmd/contract_tests
else
	go build -mod=readonly $(BUILD_FLAGS) -o build/contract_tests ./cmd/contract_tests
endif

install: go.sum
	go install -mod=readonly $(BUILD_FLAGS) ./cmd/tscd

########################################
### Tools & dependencies

go-mod-cache: go.sum
	@echo "--> Download go modules to local cache"
	@go mod download

go.sum: go.mod
	@echo "--> Ensure dependencies have not been modified"
	@go mod verify

draw-deps:
	@# requires brew install graphviz or apt-get install graphviz
	go install github.com/RobotsAndPencils/goviz@latest
	@goviz -i ./cmd/tscd -d 2 | dot -Tpng -o dependency-graph.png

clean:
	rm -rf snapcraft-local.yaml build/

distclean: clean
	rm -rf vendor/

########################################
### Testing

test: test-unit
test-all: test-race test-cover test-system

test-unit:
	@VERSION=$(VERSION) go test -mod=readonly -tags='ledger test_ledger_mock test' ./...

test-race:
	@VERSION=$(VERSION) go test -mod=readonly -race -tags='ledger test_ledger_mock test' ./...

test-cover:
	@go test -mod=readonly -timeout 30m -race -coverprofile=coverage.txt -covermode=atomic -tags='ledger test_ledger_mock test' ./...

benchmark:
	@go test -mod=readonly -bench=. ./...

test-sim-import-export: runsim
	@echo "Running application import/export simulation. This may take several minutes..."
	@$(BINDIR)/runsim -Jobs=4 -SimAppPkg=$(SIMAPP) -ExitOnFail 50 5 TestAppImportExport

test-sim-multi-seed-short: runsim
	@echo "Running short multi-seed application simulation. This may take awhile!"
	@$(BINDIR)/runsim -Jobs=4 -SimAppPkg=$(SIMAPP) -ExitOnFail 50 5 TestFullAppSimulation

test-sim-deterministic: runsim
	@echo "Running application deterministic simulation. This may take awhile!"
	@$(BINDIR)/runsim -Jobs=4 -SimAppPkg=$(SIMAPP) -ExitOnFail 1 1 TestAppStateDeterminism

test-system: install
	$(MAKE) -C tests/system/ test

###############################################################################
###                                Linting                                  ###
###############################################################################

format-tools:
	go install mvdan.cc/gofumpt@v0.4.0
	go install github.com/client9/misspell/cmd/misspell@v0.3.4
	go install github.com/daixiang0/gci@v0.11.2

lint: format-tools
	golangci-lint run --tests=false
	find . -name '*.go' -type f -not -path "./vendor*" -not -path "./tests/system/vendor*" -not -path "*.git*" -not -path "*_test.go" | xargs gofumpt -d

format: format-tools
	find . -name '*.go' -type f -not -path "./vendor*" -not -path "./tests/system/vendor*" -not -path "*.git*" -not -path "./client/lcd/statik/statik.go" | xargs gofumpt -w
	find . -name '*.go' -type f -not -path "./vendor*" -not -path "./tests/system/vendor*" -not -path "*.git*" -not -path "./client/lcd/statik/statik.go" | xargs misspell -w
	find . -name '*.go' -type f -not -path "./vendor*" -not -path "./tests/system/vendor*" -not -path "*.git*" -not -path "./client/lcd/statik/statik.go" | xargs gci write --skip-generated -s standard -s default -s "prefix(cosmossdk.io)" -s "prefix(github.com/cosmos/cosmos-sdk)" --custom-order

mod-tidy:
	go mod tidy

.PHONY: format-tools lint format mod-tidy


###############################################################################
###                                Protobuf                                 ###
###############################################################################
CURRENT_UID := $(shell id -u)
CURRENT_GID := $(shell id -g)

protoVer=0.13.2
protoImageName=ghcr.io/cosmos/proto-builder:$(protoVer)
protoImage="$(DOCKER)" run -e BUF_CACHE_DIR=/tmp/buf --rm -v "$(CURDIR)":/workspace:rw --user ${CURRENT_UID}:${CURRENT_GID} --workdir /workspace $(protoImageName)

proto-all: proto-format proto-lint proto-gen format

proto-gen:
	@echo "Generating Protobuf files"
	@$(protoImage) sh ./scripts/protocgen.sh
# generate the stubs for the proto files from the proto directory
	@spawn stub-gen
	@go mod tidy

proto-format:
	@echo "Formatting Protobuf files"
	@$(protoImage) find ./ -name "*.proto" -exec clang-format -i {} \;

proto-swagger-gen:
	@./scripts/protoc-swagger-gen.sh

proto-lint:
	@$(protoImage) buf lint --error-format=json

proto-check-breaking:
	@$(protoImage) buf breaking --against $(HTTPS_GIT)#branch=main

.PHONY: all install install-debug \
	go-mod-cache draw-deps clean build format \
	test test-all test-build test-cover test-unit test-race \
	test-sim-import-export build-linux build-windows-client \
	test-system

## --- Testnet Utilities ---
get-localic:
	@echo "Installing local-interchain"
	git clone --depth 1 --branch v8.7.0 https://github.com/strangelove-ventures/interchaintest.git interchaintest-downloader
	cd interchaintest-downloader/local-interchain && make install
	@sleep 0.1
	@echo ✅ local-interchain installed $(shell which local-ic)

is-localic-installed:
ifeq (,$(shell which local-ic))
	make get-localic
endif

get-heighliner:
	@echo ⏳ Installing heighliner...
	git clone --depth 1 https://github.com/strangelove-ventures/heighliner.git
	cd heighliner && go install
	@sleep 0.1
	@echo ✅ heighliner installed to $(shell which heighliner)

local-image:
ifeq (,$(shell which heighliner))
	echo 'heighliner' binary not found. Consider running `make get-heighliner`
else
	heighliner build -c trustedsmartchain --local -f chains.yaml
endif

.PHONY: get-heighliner local-image is-localic-installed

###############################################################################
###                                     e2e                                 ###
###############################################################################

ictest-basic:
	@echo "Running basic e2e test"
	@cd interchaintest && go test -race -v -run TestBasicChain .

ictest-ibc:
	@echo "Running IBC e2e test"
	@cd interchaintest && go test -race -v -run TestIBCBasic .

ictest-packetforward:
	@echo "Running packet forward middleware e2e test"
	@cd interchaintest && go test -race -v -run TestPacketForwardMiddleware .

ictest-poa:
	@echo "Running proof of authority e2e test"
	@cd interchaintest && go test -race -v -run TestPOA .

ictest-tokenfactory:
	@echo "Running token factory e2e test"
	@cd interchaintest && go test -race -v -run TestTokenFactory .

ictest-ratelimit:
	@echo "Running rate limit e2e test"
	@cd interchaintest && go test -race -v -run TestIBCRateLimit .

###############################################################################
###                                    testnet                              ###
###############################################################################

setup-testnet: mod-tidy is-localic-installed install local-image set-testnet-configs setup-testnet-keys

# Run this before testnet keys are added
# This chain id is used in the testnet.json as well
set-testnet-configs:
	tscd config set client chain-id tsc_8878788-1
	tscd config set client keyring-backend test
	tscd config set client output text

# import keys from testnet.json into test keyring
setup-testnet-keys:
	-`echo "decorate bright ozone fork gallery riot bus exhaust worth way bone indoor calm squirrel merry zero scheme cotton until shop any excess stage laundry" | tscd keys add acc0 --recover`
	-`echo "wealth flavor believe regret funny network recall kiss grape useless pepper cram hint member few certain unveil rather brick bargain curious require crowd raise" | tscd keys add acc1 --recover`

testnet: setup-testnet
	spawn local-ic start testnet

sh-testnet: mod-tidy
	CHAIN_ID="tsc_8878788-1" BLOCK_TIME="1000ms" CLEAN=true sh scripts/test_node.sh

sh-testnet-multi-node: mod-tidy
	CHAIN_ID="tsc_8878788-1" BLOCK_TIME="1000ms" CLEAN=true sh scripts/test_2node.sh

.PHONY: setup-testnet set-testnet-configs testnet testnet-basic sh-testnet sh-testnet-multi-node

###############################################################################
###                                     help                                ###
###############################################################################

.PHONY: explorer
explorer:
	docker compose up

.PHONY: generate-webapp
generate-webapp:
	sudo npm install --global create-cosmos-app
	cca --name web -e spawn

help:
	@echo "Usage: make <target>"
	@echo ""
	@echo "Available targets:"
	@echo "  install             : Install the binary"
	@echo "  local-image         : Install the docker image"
	@echo "  proto-gen           : Generate code from proto files"
	@echo "  testnet             : Local devnet with IBC"
	@echo "  sh-testnet          : Shell local devnet (1 validator)"
	@echo "  sh-testnet-multi-node     : Shell local devnet (2 validators)"
	@echo "  ictest-basic        : Basic end-to-end test"
	@echo "  ictest-ibc          : IBC end-to-end test"
	@echo "  generate-webapp     : Create a new webapp template"

.PHONY: help
