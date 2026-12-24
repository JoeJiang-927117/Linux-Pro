GO ?= go
GOARCH ?= arm64
GO_LDFLAGS ?= -s -w
DESTDIR ?=
BIN := build/$(GOARCH)/felix-networkd

BRIDGE := build/$(GOARCH)/felix-bridge
MINGW32 ?= i686-w64-mingw32-gcc
MINGW64 ?= x86_64-w64-mingw32-gcc

.PHONY: build test install probes
build:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) $(GO) build -trimpath -ldflags="$(GO_LDFLAGS)" -o $(BIN) ./cmd/felix-networkd
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) $(GO) build -trimpath -ldflags="$(GO_LDFLAGS)" -o $(BRIDGE) ./cmd/felix-bridge

probes:
	mkdir -p build/probes
	$(MINGW32) -Os -s $(PROBE32_LDFLAGS) tools/bridge-probe/main.c -o build/probes/x86.exe
	$(MINGW64) -Os -s tools/bridge-probe/main.c -o build/probes/x64.exe
	$(MINGW64) -Os -s tools/bridge-probe/d3d11.c -ld3d11 -o build/probes/d3d11.exe
	$(MINGW64) -Os -s tools/bridge-probe/tablet.c -lgdi32 -o build/probes/tablet.exe

test:
	dbus-run-session -- env FELIX_TEST_BUS=1 $(GO) test -count=1 ./...

# Stage files for a Debian image. Never enable or start a service on the build host.
install: build
	test -n "$(DESTDIR)"
	install -Dm755 $(BRIDGE) $(DESTDIR)/usr/local/bin/felix-bridge
	install -Dm755 $(BIN) $(DESTDIR)/usr/local/libexec/felix-networkd
	install -Dm644 -t $(DESTDIR)/usr/lib/systemd/system packaging/felix-*.service
	install -Dm644 packaging/felix-network.sysusers $(DESTDIR)/usr/lib/sysusers.d/felix-network.conf
	install -Dm644 -t $(DESTDIR)/usr/share/dbus-1/system.d packaging/org.felixbridge.Network1.conf
	install -Dm644 -t $(DESTDIR)/usr/share/dbus-1/system-services packaging/org.felixbridge.Network1.service
	install -Dm644 -t $(DESTDIR)/usr/share/polkit-1/rules.d packaging/50-felix-network.rules
