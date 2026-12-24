# Copyright 2026 Alexandre Mahdhaoui
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# ------------------------------------------------------- ENVS ------------------------------------------------------- #

PROJECT := ebpfstruct

COMMIT_SHA := $(shell git rev-parse --short HEAD)
TIMESTAMP  := $(shell date --utc --iso-8601=seconds)
VERSION    ?= $(shell git describe --tags --always --dirty)
ROOT       := $(shell git rev-parse --show-toplevel)

# ------------------------------------------------------- GENERATE --------------------------------------------------- #

MOCKERY_VERSION := v3
MOCKERY := go run github.com/vektra/mockery/v3@$(MOCKERY_VERSION)

.PHONY: generate
generate:
	rm -rf pkg/mockebpfstruct
	$(MOCKERY)

# ------------------------------------------------------- FMT -------------------------------------------------------- #

GOFUMPT_VERSION := v0.8.0
GOFUMPT := go run mvdan.cc/gofumpt@$(GOFUMPT_VERSION)

.PHONY: fmt
fmt:
	$(GOFUMPT) -w .

# ------------------------------------------------------- LINT ------------------------------------------------------- #

GOLANGCI_LINT_VERSION := v2.0.2
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
LINT_LICENSES := ./hack/find-files-without-licenses.sh

.PHONY: lint
lint:
	$(LINT_LICENSES)
	$(GOLANGCI_LINT) run --fix

# ------------------------------------------------------- PRE-PUSH --------------------------------------------------- #

.PHONY: pre-push
pre-push: generate fmt lint
	git status --porcelain
