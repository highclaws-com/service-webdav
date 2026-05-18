FROM golang:1.22-alpine AS build

WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /webdav .

FROM alpine:3.20
RUN apk add --no-cache su-exec shadow \
    && addgroup -g 1000 agent \
    && adduser -D -u 1000 -G agent agent
COPY --from=build /webdav /usr/local/bin/webdav
EXPOSE 8079
CMD ["webdav"]
