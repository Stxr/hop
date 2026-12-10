APP := hop
BIN_DIR := $(HOME)/.local/bin
DIST_DIR := $(HOME)/.hop/dist

.PHONY: build install dist test clean

build:
	go build -trimpath -ldflags="-s -w" -o $(APP) ./cmd/hop

install: build
	mkdir -p $(BIN_DIR)
	cp $(APP) $(BIN_DIR)/$(APP)
	chmod +x $(BIN_DIR)/$(APP)
	@echo "Installed $(BIN_DIR)/$(APP)"

# Cross-compile binaries for LAN self-hosting (/join.sh and /join.ps1 serve directly from ~/.hop/dist)
dist: install
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-linux-amd64 ./cmd/hop
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-linux-arm64 ./cmd/hop
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-darwin-arm64 ./cmd/hop
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-darwin-amd64 ./cmd/hop
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-windows-amd64.exe ./cmd/hop
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $(DIST_DIR)/hop-windows-arm64.exe ./cmd/hop
	@echo "Staged multi-platform binaries in $(DIST_DIR)"

test:
	go test -v ./...

clean:
	rm -f $(APP)
