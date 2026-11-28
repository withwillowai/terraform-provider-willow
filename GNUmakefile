default: build

build:
	go build ./...

install:
	go install .

test:
	go test ./... -count=1

lint:
	go vet ./...
	test -z "$$(gofmt -l .)"

docs:
	go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs generate --provider-name willow

.PHONY: default build install test lint docs
