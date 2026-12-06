FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/node-man .

# static binary: it also runs inside the node images (copied by `node-man install`)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/node-man /node-man
ENTRYPOINT ["/node-man"]
