# syntax=docker/dockerfile:1
# Multi-stage build: compile the React dashboard, embed it in the Go binary, ship a
# small runtime image. Produces the same single-process app as `make build`.

# 1) Build the React dashboard. Vite writes to internal/web/dist (embedded by Go).
FROM node:20-alpine AS frontend
WORKDIR /app
COPY web/package.json web/package-lock.json ./web/
RUN cd web && npm ci
COPY . .
RUN cd web && npm run build

# 2) Build the Go binary with the UI embedded.
FROM golang:1.26-alpine AS backend
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Bring in the freshly built dist so //go:embed all:dist has content.
COPY --from=frontend /app/internal/web/dist ./internal/web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /dcts ./cmd/dcts

# 3) Minimal runtime image. ca-certificates is needed for outbound HTTPS (Mistral API).
FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=backend /dcts /usr/local/bin/dcts
ENV HTTP_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["dcts"]
