.PHONY: build test fe-build fe-test run dev tidy

tidy:
	cd backend && go mod tidy

test:
	cd backend && go test -race ./...

fe-test:
	cd ui && npm run test

# vite no longer empties its outDir (emptyOutDir: false): the old hashed bundles would be embedded too.
fe-build:
	find backend/web/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
	cd ui && npm ci && npm run build

build: fe-build
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/trick77/ship/kit/version.Version=$$(git rev-parse --short HEAD 2>/dev/null || echo dev)" -o ../bin/peeq ./cmd/peeq

run:
	cd backend && go run ./cmd/peeq

dev:
	./scripts/dev.sh

# ship:begin (owned by ship init)
# The gate: everything CI checks, configured in ship.yaml. ship's branch stable (the newest master its CI passed), as
# the pre-push hook and the workflows run it: its sha asked of GitHub (a proxy lags on @stable). A local ship:
# SHIP_CMD=<go-installed binary>, one name for here and the hook, so make check and the push gate never run different
# ships.
# Exactly refs/heads/stable (ls-remote matches by suffix), a 40-hex sha or nothing runs, as in the workflows.
SHIP_CMD ?= sha=$$(git ls-remote https://github.com/trick77/ship refs/heads/stable | \
		awk '$$2 == "refs/heads/stable" { print $$1 }'); \
	echo "$$sha" | grep -Eqx '[0-9a-f]{40}' || \
		{ echo "cannot resolve ship's stable on GitHub: '$$sha' (git ls-remote, error above)"; exit 1; }; \
	go run github.com/trick77/ship@$$sha

.PHONY: check hooks lint

check:
	$(SHIP_CMD) check

hooks:
	$(SHIP_CMD) hooks

# Quick lint while editing, at the version check runs.
lint:
	$(SHIP_CMD) lint
# ship:end
