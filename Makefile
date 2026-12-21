VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/VaultForge-home/vaultforge/internal/api.Version=$(VERSION)

.PHONY: all test agent agents desktop desktop-dev clean

all: test agents

test:
	go vet ./...
	go test ./...

# Agent for the machine you're on
agent:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/vaultforge-agent ./cmd/vaultforge-agent

# Agent for every supported platform
agents:
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/vaultforge-agent-linux-amd64 ./cmd/vaultforge-agent
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o bin/vaultforge-agent-linux-arm64 ./cmd/vaultforge-agent
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/vaultforge-agent-windows-amd64.exe ./cmd/vaultforge-agent

# Windows desktop app (needs the Wails CLI: go install github.com/wailsapp/wails/v2/cmd/wails@latest)
desktop:
	cd desktop && wails build -platform windows/amd64 -clean -ldflags "-X main.Version=$(VERSION)"

desktop-dev:
	cd desktop && wails dev

clean:
	rm -rf bin desktop/build/bin
