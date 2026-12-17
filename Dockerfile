# Compila para qualquer plataforma, inclusive linux/arm/v5 (E50UG).
FROM --platform=$BUILDPLATFORM golang:1.22 AS build
ARG TARGETARCH
ARG TARGETVARIANT
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w" -o /out/ernestonet .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/ernestonet /ernestonet
ENV DATA_DIR=/data
ENTRYPOINT ["/ernestonet"]
