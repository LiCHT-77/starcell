FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod ./
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -ldflags "-s -w" -o /out/starcelld ./cmd/starcelld

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends crun iproute2 iptables ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/starcelld /usr/local/bin/starcelld
VOLUME /var/lib/starcell
ENTRYPOINT ["starcelld"]
