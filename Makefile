BINARY  ?= cove
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS  = -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: build sign ui install agent test clean lint proto proto-go proto-swift release-tools release-check release-local

build:
	go build -buildvcs=true -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/cove

agent:
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o cmd/vz-agent/vz-agent ./cmd/vz-agent

sign:
	codesign -s - -f --entitlements cmd/cove/vz.entitlements ./$(BINARY)

ui:
	@mkdir -p "$(HOME)/Applications/Cove.app/Contents/MacOS" "$(HOME)/Applications/Cove.app/Contents/Resources" "$(HOME)/go/bin"
	CGO_ENABLED=0 go build -buildvcs=true -ldflags "$(LDFLAGS)" -o "$(HOME)/Applications/Cove.app/Contents/MacOS/Cove" ./cmd/cove-ui
	cp internal/assets/vz.icns "$(HOME)/Applications/Cove.app/Contents/Resources/AppIcon.icns"
	@printf '%s\n' \
		'<?xml version="1.0" encoding="UTF-8"?>' \
		'<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
		'<plist version="1.0"><dict>' \
		'<key>CFBundleExecutable</key><string>Cove</string>' \
		'<key>CFBundleIdentifier</key><string>com.tmc.cove.ui</string>' \
		'<key>CFBundleName</key><string>Cove</string>' \
		'<key>CFBundleDisplayName</key><string>Cove</string>' \
		'<key>CFBundlePackageType</key><string>APPL</string>' \
		'<key>CFBundleShortVersionString</key><string>$(VERSION)</string>' \
		'<key>CFBundleIconFile</key><string>AppIcon</string>' \
		'<key>LSMinimumSystemVersion</key><string>15.0</string>' \
		'<key>NSHighResolutionCapable</key><true/>' \
		'</dict></plist>' > "$(HOME)/Applications/Cove.app/Contents/Info.plist"
	codesign -s - -f "$(HOME)/Applications/Cove.app"
	cp "$(HOME)/Applications/Cove.app/Contents/MacOS/Cove" "$(HOME)/go/bin/cove-ui"
	codesign -s - -f "$(HOME)/go/bin/cove-ui"

install: build sign ui
	mkdir -p "$(HOME)/go/bin"
	cp ./$(BINARY) "$(HOME)/go/bin/$(BINARY)"
	codesign -s - -f --entitlements cmd/cove/vz.entitlements "$(HOME)/go/bin/$(BINARY)"
	rm -f ./$(BINARY)

test:
	go test -v ./...

lint:
	golangci-lint run ./...

release-tools:
	@command -v goreleaser >/dev/null 2>&1 || { \
		echo "goreleaser not found; install with: brew install goreleaser"; \
		exit 127; \
	}

release-check: release-tools
	GOWORK=off go test -short ./...
	GOWORK=off go vet ./...
	GOWORK=off goreleaser release --snapshot --clean --skip=publish

# Local signed + notarized release. Requires DEVELOPER_ID and a notarytool
# keychain profile named "cove-notarytool". See docs/release-pipeline.md.
release-local: release-tools
	./scripts/release-local.sh

clean:
	rm -f cove vz-macos cmd/vz-agent/vz-agent

# Proto generation targets.
# Requires: protoc (v6+), protoc-gen-go, protoc-gen-connect-go
# Optional: protoc-gen-swift (for Swift package)

proto: proto-go proto-swift

proto-go:
	cd proto && protoc --go_out=. --go_opt=paths=source_relative control.proto
	mv proto/control.pb.go proto/controlpb/control.pb.go
	cd proto && protoc --go_out=. --go_opt=paths=source_relative \
		--connect-go_out=. --connect-go_opt=paths=source_relative agent.proto
	mv proto/agent.pb.go proto/agentpb/agent.pb.go

proto-swift:
	@if command -v protoc-gen-swift >/dev/null 2>&1; then \
		mkdir -p swift/VZControl/Sources/VZControl/Generated; \
		cd proto && protoc --swift_out=../swift/VZControl/Sources/VZControl/Generated \
			--swift_opt=Visibility=Public control.proto agent.proto; \
		echo "Swift proto generated."; \
	else \
		echo "protoc-gen-swift not found. Install: brew install swift-protobuf"; \
	fi
