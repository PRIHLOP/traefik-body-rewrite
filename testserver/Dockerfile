FROM golang:1.23 AS builder
WORKDIR /app
COPY main.go .
RUN go build -o server main.go

FROM debian:bookworm-slim
WORKDIR /app
COPY --from=builder /app/server .
EXPOSE 8080
CMD ["./server"]
