FROM golang:1.27.3-alpine3.24 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /webdav .

FROM alpine:3.24.3
RUN apk add --no-cache su-exec shadow \
    && addgroup -g 1000 agent \
    && adduser -D -u 1000 -G agent agent
COPY --from=build /webdav /usr/local/bin/webdav
EXPOSE 8090
CMD ["webdav"]
