.PHONY: all build spotify deezer test vet clean docker-spotify docker-deezer

GO ?= go
BIN := bin

# Homebrew/Linuxbrew installs the cgo audio libs (ogg, vorbis, flac, mpg123, alsa)
# outside the default pkg-config search path.
BREW_PREFIX ?= $(or $(HOMEBREW_PREFIX),$(shell brew --prefix 2>/dev/null))
ifneq ($(BREW_PREFIX),)
export PKG_CONFIG_PATH := $(BREW_PREFIX)/lib/pkgconfig:$(BREW_PREFIX)/share/pkgconfig$(if $(PKG_CONFIG_PATH),:$(PKG_CONFIG_PATH))
endif

all: build

build: spotify deezer

spotify:
	$(GO) build -o $(BIN)/laya-spotify ./cmd/laya-spotify

deezer:
	$(GO) build -o $(BIN)/laya-deezer ./cmd/laya-deezer

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

clean:
	rm -rf $(BIN)

docker-spotify:
	docker build -t laya-spotify -f Dockerfile.spotify .

docker-deezer:
	docker build -t laya-deezer -f Dockerfile.deezer .
