# Multi-stage build: compile in the full Go image, ship a tiny Alpine
# runtime image with just the static binary (~15MB instead of ~1GB).
FROM golang:1.24-alpine AS build

WORKDIR /src

# Copy the module files first so `go mod download` caches as its own layer —
# dependency downloads only re-run when go.mod/go.sum change, not on every
# source edit.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO_ENABLED=0 makes a fully static binary that runs on bare Alpine
# without needing glibc.
RUN CGO_ENABLED=0 go build -o /out/server ./cmd/server

FROM alpine:3.20

# Run as a non-root user; standard container hygiene.
RUN adduser -D -u 10001 app
USER app

COPY --from=build /out/server /usr/local/bin/server

EXPOSE 8080
ENTRYPOINT ["server"]
