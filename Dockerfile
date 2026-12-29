# Multi-stage, cross-compiled: the build stage runs on the runner's native arch and Go
# emits the target arch, so linux/arm64 builds need no QEMU.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/news \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/bcatserve ./cmd/bcatserve \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/newscdn ./cmd/newscdn \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/s2gift ./cmd/s2gift

RUN mkdir -p /out/data

# Keep the APK inventory and only the libraries required at runtime.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
RUN apk --root /runtime --initdb --no-cache --keys-dir /etc/apk/keys \
    --repositories-file /etc/apk/repositories add --no-scripts alpine-release ca-certificates-bundle tzdata libjpeg-turbo-utils \
 && mkdir -p /runtime/tmp && chmod 1777 /runtime/tmp

FROM scratch
COPY --from=runtime /runtime/ /
WORKDIR /app
COPY --from=build /out/app /app/app
COPY --from=build /out/bcatserve /bcatserve
COPY --from=build /out/newscdn /newscdn
COPY --from=build /out/s2gift /s2gift
COPY internal/newsadmin/openpak-bcat-public.pem /bcat-public.pem

COPY --from=build --chown=65532:65532 /out/data /app/data/
# Runs unprivileged: rootless podman maps this uid into the host's subuid range, and every
# listener is >=20000 so no capability is needed to bind.
USER 65532:65532
ENTRYPOINT ["/app/app"]
