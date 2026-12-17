# The homelab plugin: Docker, Proxmox and TrueNAS for the homelab bot. Build from this folder:
#   docker build -t thicket-homelab plugins/homelab
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/homelab .

FROM alpine:3.20
# apk upgrade: take Alpine's security fixes now, not when the base image is
# next republished. The token file Thicket writes is readable by its group
# (gid 65532) only.
RUN addgroup -g 65532 thicket && adduser -D -u 1000 plugin && addgroup plugin thicket \
 && apk upgrade --no-cache && apk add --no-cache curl
COPY --from=build /out/homelab /usr/local/bin/thicket-homelab
USER plugin
ENV HOMELAB_ADDR=:7075 HOMELAB_TOKEN_FILE=/plugin-auth/token
EXPOSE 7075
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD addr="${HOMELAB_ADDR:-:7075}"; curl -fs "http://127.0.0.1:${addr##*:}/health" || exit 1
ENTRYPOINT ["/usr/local/bin/thicket-homelab"]
