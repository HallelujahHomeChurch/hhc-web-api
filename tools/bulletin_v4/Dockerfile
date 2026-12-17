ARG BASE_IMAGE
FROM golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o /postgres.test ./internal/postgres \
 && test -s /postgres.test

# Inherit the exact production helper, model, Python and Poppler environment.
FROM ${BASE_IMAGE}
COPY --from=build --chmod=0555 /postgres.test /v4/postgres.test
COPY internal/onlinebulletins/testdata/1739-sanitized.pdf /v4/1739-sanitized.pdf
ENTRYPOINT ["/v4/postgres.test","-test.run=^TestBulletinV4DistributedLab$","-test.v","-test.timeout=5m"]
