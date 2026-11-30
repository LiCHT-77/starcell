FROM golang:1.23-bookworm AS toolchain

FROM node:24-bookworm
COPY --from=toolchain /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-build
RUN apt-get update \
    && apt-get install -y --no-install-recommends crun busybox-static iproute2 iptables \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
