FROM node:22-bookworm AS plugin
WORKDIR /p
COPY headlamp/package.json headlamp/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY headlamp/ ./
RUN npm run build && mkdir /out && cp dist/main.js package.json /out/

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/node-man .

# static binary: it also runs inside the node images (copied by `node-man install`);
# /headlamp-plugin goes into Headlamp (`node-man plugin`)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/node-man /node-man
COPY --from=plugin /out /headlamp-plugin
ENTRYPOINT ["/node-man"]
