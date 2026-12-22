# syntax=docker/dockerfile:1
# Stage 1: build the static binary
FROM golang:1.27.5-alpine3.21 AS builder
WORKDIR /src
RUN apk add --no-cache git ca-certificates tzdata
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags '-s -w' -o /bin/solerad ./cmd/solerad

# Stage 2: distroless runtime image
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=builder /bin/solerad /bin/solerad
USER nonroot:nonroot
EXPOSE 2112
ENTRYPOINT ["/bin/solerad"]
