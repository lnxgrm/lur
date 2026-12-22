FROM registry.fedoraproject.org/fedora:latest AS base-go
RUN dnf5 install -y -q golang git && dnf5 clean all
WORKDIR /src

FROM base-go AS builder
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/lnxgrm/lur/internal/cli.Version=0.1.0" \
    -o /out/lur ./cmd/lur

FROM base-go AS test
RUN dnf5 install -y -q gcc restic rclone && dnf5 clean all
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
CMD ["sh", "-c", "go vet ./... && go test -race -v ./..."]

FROM registry.fedoraproject.org/fedora:latest AS e2e-fedora
RUN dnf5 install -y -q restic rclone python3 && dnf5 clean all \
    && useradd -m -u 1000 tester
COPY --from=builder /out/lur /usr/local/bin/lur
COPY test/e2e/run_e2e.sh /usr/local/bin/run_e2e.sh
COPY scripts/package-release.sh /usr/local/bin/package-release.sh
COPY scripts/bootstrap.sh /usr/local/bin/bootstrap.sh
RUN chmod 0755 /usr/local/bin/lur /usr/local/bin/run_e2e.sh /usr/local/bin/package-release.sh /usr/local/bin/bootstrap.sh
USER tester
WORKDIR /home/tester
CMD ["/usr/local/bin/run_e2e.sh"]

FROM scratch AS runtime
COPY --from=builder /out/lur /lur
ENTRYPOINT ["/lur"]
