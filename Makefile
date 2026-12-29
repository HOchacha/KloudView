.PHONY: env build agent-binaries verify-agent-binaries openapi openapi-check test test-race test-tools test-web test-e2e run-server

VERSION ?= dev
AGENT_ARCHES ?= amd64 arm64
# The agent build image, pinned by digest. A customer verifying a signed
# release offline may rebuild the binary from the tag and compare its sha256
# with the signed one; a floating tag moves to a new Go patch release and the
# hashes stop matching for a reason nobody can see. This digest is the
# multi-arch index of golang:1.24-alpine, so it resolves on any runner.
# To move it: docker buildx imagetools inspect golang:1.24-alpine
AGENT_BUILD_IMAGE ?= golang:1.24-alpine@sha256:8bee1901f1e530bfb4a7850aa7a479d17ae3a18beb6e09064ed54cfd245b7191
# Where agent builds are published. A test run points this somewhere of its own:
# writing into a directory a server is serving replaces the build it published
# under a version stamp that no longer describes it.
AGENT_DIST ?= dist

env:
	tools/gen-env.sh

build:
	KLOUDVIEW_VERSION=$(VERSION) docker compose build

agent-binaries:
	mkdir -p $(AGENT_DIST)
	@# The stamp goes next to the binaries it describes. A build that leaves an
	@# older VERSION in place makes the server publish one version and hand out
	@# another, and an agent that updates and still does not match the target
	@# updates again, every beat.
	printf '%s\n' '$(VERSION)' > $(AGENT_DIST)/VERSION
	docker run --rm --user $$(id -u):$$(id -g) -e GOCACHE=/tmp/go-cache -v $(CURDIR):/src -w /src/apps/agent $(AGENT_BUILD_IMAGE) sh -ec 'for arch in $(AGENT_ARCHES); do CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -buildvcs=false -trimpath -tags netgo,osusergo -ldflags "-s -w -buildid= -X main.version=$(VERSION)" -o /src/$(AGENT_DIST)/kloudview-agent-linux-$$arch ./cmd/kloudview-agent; done'

verify-agent-binaries: agent-binaries
	@for arch in $(AGENT_ARCHES); do file $(AGENT_DIST)/kloudview-agent-linux-$$arch | grep -q 'statically linked' || { echo "$(AGENT_DIST)/kloudview-agent-linux-$$arch is not static"; exit 1; }; done
	sha256sum $$(for arch in $(AGENT_ARCHES); do printf '$(AGENT_DIST)/kloudview-agent-linux-%s ' $$arch; done) > $(AGENT_DIST)/SHA256SUMS
	@# The version these binaries report. The server refuses to offer them when
	@# it disagrees with KLOUDVIEW_AGENT_TARGET_VERSION, because an agent that
	@# updates and still does not match the target updates again, every beat.
	printf '%s\n' '$(VERSION)' > $(AGENT_DIST)/VERSION

# The repository tools, which are standard library only and sit outside both
# modules. release-sign holds the private half of the release-signing scheme,
# so its round trip and its agreement with docs/contracts/agent-server.json are
# the only things standing between a signed release and one no agent accepts.
test-tools:
	GO111MODULE=off go test ./tools/release-sign/
	GO111MODULE=off go vet ./tools/release-sign/

openapi:
	docker run --rm --user $$(id -u):$$(id -g) -e GOCACHE=/tmp/go-cache -v $(CURDIR):/src -w /src golang:1.24-alpine sh -ec 'GO111MODULE=off go run ./tools/openapi/main.go -output docs/openapi.json'

openapi-check:
	docker run --rm -e GOCACHE=/tmp/go-cache -v $(CURDIR):/src -w /src golang:1.24-alpine sh -ec 'GO111MODULE=off go run ./tools/openapi/main.go -check -output docs/openapi.json'

# The store's postgres tests skip themselves unless a database is named, and a
# suite that skips the only tests covering the SQL reports success while the
# queries are broken. This starts one, points them at it, and takes it down.
PGTEST_IMAGE ?= postgres:17-alpine
PGTEST_NET ?= kloudview-pgtest
PGTEST_DB ?= kloudview-pgtest-db

test:
	-docker network create $(PGTEST_NET) >/dev/null 2>&1
	-docker rm -f $(PGTEST_DB) >/dev/null 2>&1
	docker run -d --name $(PGTEST_DB) --network $(PGTEST_NET) -e POSTGRES_DB=kvtest -e POSTGRES_USER=kvtest -e POSTGRES_PASSWORD=kvtest $(PGTEST_IMAGE) >/dev/null
	@# pg_isready answers during initialisation too, so wait for a real connection.
	@for i in $$(seq 1 60); do docker exec $(PGTEST_DB) psql -U kvtest -d kvtest -c 'select 1' >/dev/null 2>&1 && break; sleep 1; done
	docker run --rm --network $(PGTEST_NET) -e KLOUDVIEW_TEST_DATABASE_URL='postgres://kvtest:kvtest@$(PGTEST_DB):5432/kvtest?sslmode=disable' -v $(CURDIR):/src -w /src/apps/server golang:1.24-alpine go test ./... ; status=$$? ; \
		docker rm -f $(PGTEST_DB) >/dev/null 2>&1 ; docker network rm $(PGTEST_NET) >/dev/null 2>&1 ; exit $$status
	docker run --rm -v $(CURDIR):/src -w /src/apps/agent golang:1.24-alpine go test ./...

test-race:
	docker run --rm -v $(CURDIR):/src -w /src/apps/server golang:1.24 go test -race ./...
	docker run --rm -v $(CURDIR):/src -w /src/apps/agent golang:1.24 go test -race ./...

test-web:
	docker run --rm -v $(CURDIR):/src -w /src/apps/web node:22-alpine npm test

# Drives the console in a browser against a stack of its own. Needs the agent
# binaries, because the alert it waits for is raised by a real reading from a
# real agent rather than a fixture.
PLAYWRIGHT_IMAGE ?= mcr.microsoft.com/playwright:v1.55.0-jammy
E2E_PORT ?= 8099
E2E_PROJECT ?= kloudview-e2e
E2E_COMPOSE = -p $(E2E_PROJECT) --project-directory $(CURDIR) -f $(CURDIR)/docker-compose.yml -f $(CURDIR)/apps/web/e2e/compose.e2e.yml

test-e2e: AGENT_DIST = dist-e2e
test-e2e: VERSION = e2e
test-e2e: agent-binaries
	@# Build the server too. The agent binary is rebuilt every run, so a stale
	@# image would put a new agent against an old server: the enrolment fields
	@# would not match and the run would be measuring the wrong pair.
	KLOUDVIEW_E2E_PORT=$(E2E_PORT) docker compose $(E2E_COMPOSE) up -d --build
	@for i in $$(seq 1 60); do curl -sf http://127.0.0.1:$(E2E_PORT)/healthz >/dev/null 2>&1 && break; sleep 1; done
	@# Two agents, each with a name of its own: one node is not a fleet, and
	@# every question about grouping, rollout and scope needs more than one.
	-docker rm -f $(E2E_PROJECT)-agent-a $(E2E_PROJECT)-agent-b >/dev/null 2>&1
	for name in a b; do \
		docker run -d --name $(E2E_PROJECT)-agent-$$name --hostname e2e-node-$$name \
			-v $(CURDIR)/dist-e2e/kloudview-agent-linux-amd64:/agent:ro \
			-e KLOUDVIEW_SERVER_URL=http://172.17.0.1:$(E2E_PORT) \
			-e KLOUDVIEW_ALLOW_INSECURE_HTTP=true \
			-e KLOUDVIEW_ENROLLMENT_TOKEN=e2e-enrollment-token \
			-e KLOUDVIEW_STATE_PATH=/tmp/agent.json -e KLOUDVIEW_INTERVAL=5s \
			-e KLOUDVIEW_TERMINAL_ENABLED=true \
			alpine:3.20 /agent >/dev/null ; \
	done
	@# Let them enrol and report before the run asks the console about them.
	@sleep 20
	docker run --rm --network host --user $$(id -u):$$(id -g) -e HOME=/tmp \
		-e KLOUDVIEW_E2E_BASE=http://127.0.0.1:$(E2E_PORT) \
		-v $(CURDIR)/apps/web:/web:ro -v $(CURDIR)/apps/web/e2e/walkthrough.mjs:/walkthrough.mjs:ro \
		$(PLAYWRIGHT_IMAGE) node /walkthrough.mjs ; status=$$? ; \
		docker rm -f $(E2E_PROJECT)-agent-a $(E2E_PROJECT)-agent-b >/dev/null 2>&1 ; \
		KLOUDVIEW_E2E_PORT=$(E2E_PORT) docker compose $(E2E_COMPOSE) down -v >/dev/null 2>&1 ; \
		exit $$status

run-server:
	docker compose up server

