# SlskSource image: a static binary in a minimal image, running as a non-root user.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/slsksource ./cmd/slsksource

FROM alpine:3.21
RUN adduser -D -H -u 10001 slsksource \
 && mkdir -p /var/lib/slsksource \
 && chown slsksource /var/lib/slsksource
COPY --from=build /out/slsksource /usr/local/bin/slsksource
USER slsksource
ENV SLSKSOURCE_LISTEN=0.0.0.0:7010 \
    SLSKSOURCE_STATE_DIR=/var/lib/slsksource
EXPOSE 7010
VOLUME ["/var/lib/slsksource"]
ENTRYPOINT ["/usr/local/bin/slsksource"]
