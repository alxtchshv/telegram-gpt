.PHONY: check build linux
check:
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	go test ./...
	go test -race ./...
	$(MAKE) linux
build:
	go build -o bin/pin ./cmd/pin
	go build -o bin/probe ./cmd/probe
	go build -o bin/bot ./cmd/bot
linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bin/bot-linux-arm64 ./cmd/bot
