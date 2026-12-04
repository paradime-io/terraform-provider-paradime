default: build

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	go generate ./...

fmt:
	gofmt -s -w -e .

# Runs every test against the in-process fake API.
test:
	go test -v -cover -timeout=120s -parallel=10 ./...

# Runs the acceptance tests against a real workspace: set PARADIME_API_ENDPOINT,
# PARADIME_API_SECRET (and PARADIME_WORKSPACE_UID for a company token).
testacc:
	TF_ACC=1 go test -v -cover -timeout 120m -run '^TestAcc' ./internal/provider/

.PHONY: build install lint generate fmt test testacc
