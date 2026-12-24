FROM golang:1.27-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY test/cluster/helper ./test/cluster/helper
RUN CGO_ENABLED=0 go build -o /helper ./test/cluster/helper

FROM scratch
COPY --from=builder /helper /helper
USER 10001
ENTRYPOINT ["/helper"]
