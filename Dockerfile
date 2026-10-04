# ---- Development stage: hot reload with air. --------------------------------
FROM golang:1.27 AS dev
RUN go install github.com/air-verse/air@latest \
    && mkdir -p /tmp/go/pkg/mod /tmp/go-build-cache \
    && chmod -R 0777 /tmp/go /tmp/go-build-cache
WORKDIR /app
EXPOSE 8080
CMD ["air", "-c", ".air.toml"]

# ---- Build stage -------------------------------------------------------------
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- Runtime stage -----------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot AS runtime
COPY --from=build /out/server /server
EXPOSE 8080
ENTRYPOINT ["/server"]