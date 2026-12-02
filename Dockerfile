# syntax=docker/dockerfile:1
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The build stamp: version.txt ships as written; the commit, its date and
# the build time are link-time facts (rule 19). Empty args are a no-op.
ARG COMMIT=""
ARG BUILT_AT=""
ARG COMMITTED_AT=""
RUN BUILT="${BUILT_AT:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}" && \
    CGO_ENABLED=0 GOWORK=off go build -trimpath \
    -ldflags="-s -X main.commit=${COMMIT} -X main.builtAt=$BUILT -X main.committedAt=${COMMITTED_AT}" \
    -o /out/server ./cmd/server

# Distroless, static, nonroot (rule 3). Templates, static files and the
# time zone database are inside the binary.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
ENV PORT=8080
ENTRYPOINT ["/server"]
