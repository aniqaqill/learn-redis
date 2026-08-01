# syntax=docker/dockerfile:1
FROM golang:1.26.4-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/booking-server ./cmd/server

FROM alpine:3.23
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /out/booking-server /usr/local/bin/booking-server
USER app
EXPOSE 8080 9090
ENTRYPOINT ["booking-server"]
