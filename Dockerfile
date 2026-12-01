# Multi-stage build: compile in a full Go image, ship only the static binary
# on distroless (~10 MB, no shell, runs as non-root -> small attack surface).
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGET=gateway
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/${TARGET}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
COPY config /config
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app"]
