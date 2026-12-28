# make          build for this computer, into bin/
# make test     check and test
# make release  build for every supported system, into bin/release/
# make clean    delete bin/

PLATFORMS := linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64
RELEASES := $(PLATFORMS:%=bin/release/cef135-alpaca-%)

.PHONY: build test release clean $(RELEASES)

build:
	go build -o bin/ .

test:
	go vet ./...
	go test ./...

release: $(RELEASES)

# $* is a platform, e.g. windows-amd64
$(RELEASES): bin/release/cef135-alpaca-%:
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$*)) GOARCH=$(word 2,$(subst -, ,$*)) \
		go build -trimpath -o $@$(if $(findstring windows,$*),.exe) .

clean:
	rm -rf bin
