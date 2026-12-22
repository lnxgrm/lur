.PHONY: tidy test e2e build-bin package-release clean

PODMAN ?= podman

tidy:
	$(PODMAN) run --rm -v "$(CURDIR):/src:Z" -w /src registry.fedoraproject.org/fedora:latest \
		sh -c "dnf5 install -y -q golang && go mod tidy"

test:
	$(PODMAN) build --target test -t lur-test .
	$(PODMAN) run --rm lur-test

e2e:
	$(PODMAN) build --target e2e-fedora -t lur-e2e .
	$(PODMAN) run --rm lur-e2e

build-bin:
	$(PODMAN) build --target builder -t lur-builder .
	mkdir -p "$(CURDIR)/bin"
	cid=$$($(PODMAN) create lur-builder) && \
		$(PODMAN) cp "$$cid:/out/lur" "$(CURDIR)/bin/lur" && \
		$(PODMAN) rm "$$cid"
	chmod 0755 "$(CURDIR)/bin/lur"

package-release:
	@test -n "$(VERSION)" || (echo "Usage: make package-release VERSION=0.2.0" >&2 && exit 1)
	$(PODMAN) run --rm -v "$(CURDIR):/src:Z" -w /src registry.fedoraproject.org/fedora:latest \
		sh -c "dnf5 install -y -q golang python3 && ./scripts/package-release.sh --version $(VERSION) --out-dir dist --arches 'amd64 arm64' && ./scripts/verify-release.sh --version $(VERSION) --dir dist --arches 'amd64 arm64'"

clean:
	rm -rf "$(CURDIR)/bin" "$(CURDIR)/dist" coverage.out
