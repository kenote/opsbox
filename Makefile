GO ?= go
# 优先使用仓库外的 Go 1.23+ 工具链（本机自带的 go1.17 无法编译 modernc.org/sqlite）。
ifneq (,$(wildcard ../.tools/go1.27.4/bin/go))
GO := ../.tools/go1.27.4/bin/go
export GOPATH := $(abspath ../.tools/gopath)
export GOCACHE := $(abspath ../.tools/gocache)
export GOTOOLCHAIN := local
export GOSUMDB := off
endif

.PHONY: build run vet test clean

build:
	$(GO) build -trimpath -o bin/opsbox ./cmd/opsbox
	$(GO) build -trimpath -o bin/opsboxctl ./cmd/opsboxctl

run: build
	./bin/opsbox

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

clean:
	rm -rf bin
